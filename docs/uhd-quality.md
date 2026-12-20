# 4K 高刷新率验证

局域网直连且确认 NVENC 后，自动画质按两端刷新率和对端声明的上限选择帧率。4K 的 120、144、165、240 fps 起始目标分别为 50.4、60.48、69.3、100 Mbps。旧端最高请求 144 fps。公网直连和 MF 硬件路径的 4K 自动档最高 60 fps。这里的码率是初始预算，未测量可用带宽。手动设置优先。

在 Windows 项目根目录执行以下命令。第一项用明暗切换的 NV12 输入串行测试 MF 编码、解码和读回。第二项用带移动条纹的私有纹理测 NVENC 吞吐量。

```powershell
go run ./cmd/benchmark-encode -width 3840 -height 2160 -fps 144 -kbps 60480 -frames 1440 -prefer-hw-decode
g++ -DOGV_TEST_UHD -std=c++17 -O2 internal/media/frame_evidence_fixture.cc -o "$env:TEMP/ogv-uhd.exe" -ld3d11 -ldxgi -lmfplat -lmfuuid -lmfreadwrite -lole32 -loleaut32 -luuid -luser32 -lgdi32
& "$env:TEMP/ogv-uhd.exe" uhd
```

2026-12-13，RTX 5080 单机样本。第一项 10.93 秒解码 1439 帧，平均 131.67 fps，零解码错误。第二项在 144、165、240 档分别输出 288、330、480 帧，未限速时约 245 fps。两者负载不同。测试通过只说明码流可用，不能据此推断双机显示帧率或高速游戏图像质量。双机验收需使用持续运动的画面，同时记录采集、编码、传输、解码和实际呈现帧率与延迟。

### 在第二个 GPU 设备对象上验证共享纹理

```powershell
go run ./cmd/benchmark-encode -width 3840 -height 2160 -fps 144 -kbps 60480 -frames 1440 -shared-video
```

Windows 0.4.2 的 `-shared-video` 模式先用 NV12 验证首帧，再用另一个 D3D11 设备对象打开共享 BGRA 纹理并逐帧同步。明暗切换时只读中心一个像素，不能靠句柄非空通过测试。预热后如果改走内存回读，这项测试会明确失败，真实客户端仍保留回退。为避免每帧累计定时器误差，两条测试路径都按被控端的节奏推进，落后时重置截止时间；不要直接和旧版计时结果比较。

2026-12-16，RTX 5080 单机交替测试。每轮 4K144 送入 1440 帧。下表中的 P95 是有出图的批次从 Feed 到取完输出的本地墙钟时间（含跨设备同步），**不是逐帧端到端延迟**。

| 路径 | 两轮解码均速（fps） | 两轮批次 P95（ms） |
| --- | --- | --- |
| D3D11 NV12 读回 | 141.60 / 141.94 | 6.644 / 6.566 |
| D3D11 BGRA 共享 | 141.94 / 143.52 | 0.562 / 0.565 |

另用共享路径测试 4K165（69,300 kbps，990 帧），解码 989 帧，其中 988 张共享纹理，均速 163.99 fps。所有测试均使用简单的合成明暗图案，不含网络、窗口绘制或显示器刷新，不能据此宣称双机游戏稳定 4K144。

## Windows 低延迟显示与统计

Windows 主客户端和只读查看器都用 MyGo `v1.0.0-beta.14` 绘制 UI。每个视频窗口各有[独立的 D3D11 渲染线程](../internal/nativevideo/renderer_windows.go)和 DXGI 交换链。DirectComposition 将视频放在同一窗口的透明 UI 下方。普通构建和[脚本构建](../tools/build-video.ps1)都提供这些功能和 DXGI 呈现统计。

默认先验证 NV12 首图，随后尝试将硬解输出转成[共享 BGRA 纹理](../internal/media/shared_video.h)。目标槽忙时只试另外两个旧槽，既不等待，也不覆盖最近提交的槽。[渲染器](../internal/nativevideo/backend_windows.cpp)通过键控互斥锁同步共享纹理。在 GPU 上执行 `CopyResource`，保留可供重绘的副本。**共享帧无 CPU 回读，仍有 GPU 复制。** 这一结论不覆盖采集、起播首图或 NV12 回退。

转换或导入失败时可退回 NV12。以 `OGV_DISABLE_SHARED_VIDEO=1` 启动可强制禁用共享，D3D11 硬解仍可用，像素先读回系统内存再上传。设为 `0` 或不设置时优先共享，主客户端在满足[渲染停顿条件](#共享纹理何时切到-nv12)时也可自动切换。

被控端按秒报告采集和编码，主客户端按以下口径统计接收端各阶段。

| 指标 | 计数时机 |
| --- | --- |
| 接收 / 解码 | 收齐并组装一帧 / 解码器实际出图。解码耗时用采样期内的 Feed 总耗时除以输出帧数与已确认读回合并数之和。 |
| 提交 / 待提交帧替换 | [presenter](../cmd/opengv/session_presenter.go) 将新图提交给原生渲染器 / 等待提交的画面被新图替换。最小化时主动暂存的替换单独处理。 |
| 绘制 `drawn` | D3D11 后端完成新图的绘制调用。此时 DXGI 仍可能忙。 |
| 呈现 `presented` | DXGI 成功接受新图。重复重绘同一帧只计一次，显示器实际扫描次数需要另测。 |

队列丢弃独立统计。只有拥堵丢弃参与自动降档，关键帧替换旧链和迟到帧除外。

- 主客户端控制会话通常最多排队 3 帧。无论队列是否空闲，第一帧都立即可读。仅在协商 ≥90 fps 的局域网控制会话中，媒体注册通常最多等 120 ms 让解码器打开。首个数据报起 80 ms 内，队列可容纳约 60 ms 的帧数再加一帧，最多 16 帧，用于覆盖第一次 Feed 初始化硬解表面的开销，不等队满才解码。窗口结束后，新入队按 3 帧上限处理。0.4.6 对高刷 UHD 共享候选的起播和短暂驱动停顿有额外保护，见下节。单向账号观看仍使用自己的队列。
- 暂存一个比其未收齐的参考帧先到的依赖帧，计入队列容量。局域网控制端等待参考帧 3 ms 后可请求关键帧，不清空仍有可能补齐的参考链。正常关键帧请求间隔至少 500 ms。只有近期实测 RTT ≤35 ms、上次请求后已至少 4 次出图、又独立断链，才可在间隔至少 100 ms 后提前一次；每 2 秒至多一次额外请求。
- 窗口最小化时继续解码，不逐帧唤醒 UI，只保留最新待交付画面；还原后即使远端已经静止也能显示。切屏、首帧及状态变化继续正常处理。

「连接信息」的 P95 只描述一个环节，不能相加当作端到端延迟。统计不会增加角落浮层行数。

- **本机视频**：每秒至少 20 个有效样本。解码排队为按序入队至调用 Feed，不含补齐参考帧的等待；呈现间隔为相邻两张新画面成功 Present 的时间差，包含上游停顿，不是单次 Present 耗时。最小化还原、切屏或尺寸变化时清除旧呈现间隔。Windows 使用 QPC 计时，失败则回退普通时钟。低于阈值或没有呈现回调时不猜测。

以下两项使用近 3 秒的样本，同样至少需要 20 个：

- **本机输入**：取打开面板前最近最多 512 次写出，分开显示本地排队与控制消息写出时间。不记录按键或坐标。
- **被控端视频**：统计整帧分片成功写完的时间，包含发送节奏等待，不含网络传输或显示。仅当编码器返回可精确匹配的采集标记时才显示从采集完成到写完的时间，重复补送不重复计入。沿用可选的 PeerInfo 字段；控制通道繁忙时跳过周期快照，旧端或过期数据留空。换路径后等待新采样窗口。

Windows 0.4.5 控制会话在无偏好文件时默认启用静态画面省流。支持的 NVENC 或硬件 MFT 只有在能核对画面标记且整帧在本机写出后，才可减少重复重绘。硬件 H.264 MFT 即使关闭省流，也会有限次补送未确认的最后一张缓存画面。软件 MFT、仅观看和网页邀请不启用这两项优化。

静止画面遇到最后一帧分片缺失时，先留一个 500 ms 周期等待补齐，再按需请求关键帧。收到新分片或解码器暂存关键帧不算恢复；每次停滞最多 3 次空闲补帧，实际出图后才重置预算。Windows 主客户端收到完整的 H.264 非关键画面但暂时没出图时，也先等下一帧；队列持续空闲再按预算请求刷新，不丢弃正常的参考链。切屏使用独立的确认和恢复定时器。单向视频会话不发送控制请求。

若静止前最后一帧整帧丢失，单靠 UDP 无法判断。新版 LAN 协助主机把最后成功写完所有分片的帧号加 1 放在可选字段 `videoTailV1`，0 表示未知；这不是接收确认。仅当本地已出图、队列空闲、3 秒内收到主机报告，且前进 1–8 帧的差距稳定至少 500 ms，控制端才共用上述补帧预算。支持 16 位帧号回绕，重建或切屏后不能沿用旧水位。旧版、观看、账号路径没有这项额外证据，不增加消息类型、端口或重传历史。

在「控制中心 → 画质」选择自动策略。普通网络压力连续三次时，「均衡」降低 15% 目标码率；「帧率优先」降低 20%，尽量保留帧率；「画质优先」降低 15% 并尝试降低一档帧率，恢复时先补足码率。持续两次严重拥塞会更早降码率；三种策略遇到持续解码或队列压力都会尝试降帧率。冷却五秒后，连续八次健康且有足够流量的采样可逐级恢复。接收码率是实际流量，不是可用带宽。手动指定画质会退出自动调整；支持完整调节的会话可以再切回自动，不改变全局偏好。

## 看实际流量与延迟趋势（Windows 0.4.5）

标题栏点击信号图标查看 30 秒 RTT、当前视频接收速度、会话累计视频量。趋势图空白格表示没有收到新样本，不用上一次的 RTT 重复画点。换线路时重置趋势，保留本次累计量。详见[视频压缩、静态画面省流和同源对照](video-traffic.md)。采集或接收帧率在闲置时下降不等于发生网络丢帧。

## 跨屏自动选档（Windows 0.4.4）

- [窗口探测](../cmd/opengv/session_quality_window_windows.go)在移动、缩放、全屏、显示设备变化和还原时作废旧读数。空闲 750 ms 后由原采样节奏异步触发单次查询，最多一个在途；跨档要求两次相同档位。超过 2 秒的返回、过期代次或无效模式不直接改档。失败后按 1、2、4 秒退避，直到下次窗口事件。窗口移动不阻塞心跳，不抢占手动设置。
- [切屏证据](../cmd/opengv/session_quality_source.go)使用现有 PeerInfo 的可选字段 `displaySwitchId` 与 `captureDisplay`（从 1 起）。Applied / Restored 回执成功写出后才绑定；Rejected 不替换旧绑定。接收端核对请求、索引和首帧尺寸，允许编码报告先到。不改变固定长度切屏报文，未带标识时不会把旧显示器的刷新率套在新屏上。详见[使用说明](windows-stream-quality.md#换屏后会怎样)。
- 先按[实窗回环](mygo-migration.md#实窗回环)构建主客户端并设置 `OGV_MYGO_TEST_CLIENT`，再用 `$env:OGV_TEST_SOURCE_HZ='1'` 配合 `go test -count=1 -v ./cmd/opengv -run '^TestMyGoDisplaySwitchLoopback$'`。需本机屏幕至少 60 Hz。2026-12-16 的 Windows 实窗回环以本机 165 Hz、合成对端 60 → 30 → 60 Hz 核对拒绝、还原、新屏、丢首帧及补帧，首个降档回执为 2.5 Mbps / 30 fps。切回时静止画面未触发升档。实际跨两台物理屏幕的拖动、拔插及可变刷新率仍需真机测试。

## 路径切换与低延迟编码

心跳从取得本机控制写锁后开始计时，同一回包不会触发多次调档。最多累积 3 秒、满 20 帧才用组帧丢失率判定压力；样本不足不会当作零丢失上报。角落中的丢失率仍是当前窗口的观测值，不是原始 IP 丢包率。

自动调节保留首次采样时的目标上限，切换线路后重新计算抖动和吞吐量。如果会话一开始就是中转，首次恢复公网直连时按当前显示器、编码器和设备能力重新计算直连上限，不会把中转限额永久当成目标。已确认的公网直连不超过 90 fps / 20 Mbps（4K 为 60 fps）；中转为 30 fps 和 12 Mbps 或更低的服务端限额。中转策略未知时暂停自动请求。线路恢复后需连续健康采样，并检查下一档解码耗时预算，避免在 30/60 fps 间来回切换。手动模式不参与。

NVENC 初始化与动态调码率统一使用一帧的 VBV 预算（最低 16000 bit）。这是码控参数，不是实际延迟。2026-12-15 在 RTX 5080 上用上方第二项合成测试复核，4K 144、165、240 档分别输出 288、330、480 帧，未限速吞吐量 238.0、238.0、239.3 fps。最后一档未达到持续 240 fps；未测试双机网络、复杂运动画质或最终显示。

## 视频与界面分层

- [会话窗口](../cmd/opengv/session_window.go)将首帧尺寸、切屏结果和连接状态送到独立的 UI 更新队列。普通视频帧仅唤醒原生渲染线程。最新画面可以替换尚未提交的旧画面，控制界面的更新仍可送达。
- [独立应用窗口](../cmd/opengv/session_app_windows.go)将 RGBA 交给各自的渲染器。[只读查看器](../cmd/ogv-watch/)将共享纹理、NV12 回退及本机演示画面直接送入原生渲染器。MyGo 只处理界面与交互。
- 右下角统计卡最多 96 × 136 DIP、八行（时长、链路、帧率、码率、RTT、解码帧间隔、组帧丢失、分辨率），缺失项隐藏。黑边充足时可横排，小窗口可精简，读数不会接收点击。帧率优先使用 DXGI 呈现值，没有呈现数据时显示解码帧率，详细分项在「连接信息」。可在「控制中心 → 工具 → 显示网络状态」关闭统计卡。

在仓库根目录运行无窗口回归，先确认未启用真实 GPU 夹具。

```powershell
go test -race -count=1 ./internal/nativevideo
go test -race -count=1 ./cmd/opengv ./internal/desktopui -run '^Test(Presenter|SessionLayer|AppWindowSurface|NativeSessionVideo|NativeAppWindowSurface)'
go test -race -count=1 -tags mygo_retained ./cmd/ogv-watch -run '^Test(Viewer|WatchNativeOwnership|Demo)'
go test ./internal/desktopui -run '^$' -bench BenchmarkSessionStatFields -benchmem
```

统计格式化基准只比较字段变化和字段未变时的开销。2026-12-15 的无窗口迁移试验曾从黑帧开始更新 144 次，检查最终白帧、视图只挂载一次、文字绑定和布局测量次数不增加，再单独更新延迟文字。当前[查看器回归](../cmd/ogv-watch/view_windows_test.go)分别检查提交到渲染替身的画面和透明浮层。两种测试均未测显示吞吐量。

实窗回环使用 PowerShell 7，UI Automation 限定在测试进程。按[构建与测试](mygo-migration.md#构建与测试)将 `OGV_MYGO_TEST_CLIENT` 设为主客户端 EXE 的绝对路径后，在空闲测试桌面运行。

```powershell
go test -count=1 ./cmd/opengv -run '^TestMyGo(Video|DisplaySwitch|Watch)Loopback$'
```

## 4K 会话回环

**历史样本，2026-12-16，Windows 0.4.3 / x64 / RTX 5080。** 这批数字采自迁移到独立渲染器之前。本机 MF 编码合成的移动条纹，重复播放含依赖帧的 3840×2160 H.264 码流，回环传输到真实客户端。目标按每帧 420 kbit 生成，未测网络容量。下表列单轮第 2–7 秒的每秒值范围，包含桌面合成与调度波动。

| 源帧率 / 路径 | 接收 fps | 解码 fps | DXGI 呈现 fps | 呈现间隔 P95 (ms) |
| --- | ---: | ---: | ---: | ---: |
| 144 / 共享 | 144 | 144 | 144 | 7.94–8.23 |
| 144 / 读回 | 144 | 144 | 144 | 8.02–8.37 |
| 165 / 共享 | 164–165.2 | 164–165.2 | 164–166 | 6.97–7.29 |
| 240 / 共享 | 239–240 | 239–240 | 164–165 | 6.91–7.08 |

- 这是窗口播放，不是物理 4K 显示器的扫描结果，也不证明公网游戏、双机传输或持续 240 fps。冷启动时读回路径仍可能排队并触发关键帧请求。启动队列只缓解初始化开销，不保证零丢帧。
- 另在 144 fps 依次丢掉两个不同 P 帧的末片，第一次请求后由发送端回到 IDR，并至少间隔 140 ms 再丢第二次。第二次丢片到测试发送端收到请求，0.4.2 共享 / 读回样本为 355.60 / 356.80 ms，0.4.3 为 11.05 / 11.01 ms。受影响秒呈现分别从 89 / 91 变为 140 / 140 fps。旧版经短时 UI 自动化读取，新的回环日志不需要保持菜单打开。时间统计不含替代帧到达和呈现，不能当成完整恢复时延。
- 下列测试只用本地合成画面。统计模式由测试父进程显式打开，客户端还校验对端是 TCP 回环、非账号且非只看；仅向本地标准错误写数字，正常会话不启用。

```powershell
$env:OGV_MYGO_TEST_CLIENT = Join-Path $env:TEMP "OpenGV-$([guid]::NewGuid()).exe"
./tools/build-video.ps1 -Output $env:OGV_MYGO_TEST_CLIENT
$env:OGV_TEST_UHD_PLAYBACK = '1'
$env:OGV_TEST_UHD_FPS = '144' # 也可用 165 或 240
$env:OGV_DISABLE_SHARED_VIDEO = '0' # 允许共享，改为 1 强制 NV12 读回
go test -count=1 -timeout=2m -v ./cmd/opengv -run '^TestMyGoUHD(Playback|Recovery)$'
```

### 0.4.5：补片与启动队列

- 双方都支持 `VideoRepairV1` 且已授权、媒体已绑定的局域网控制会话，可以在原有 3 ms 乱序窗口内尝试补回缺失的 1 或 2 片（含不相邻的两片）。只在后续依赖帧已齐、前一帧部分到达、最近的实测 RTT 加 1 ms 余量仍来得及时尝试。单槽，忙时跳过。不扩大等待时间；失效时仍按原预算请求关键帧。
- 控制消息 `CtrlVideoRepair` 只携带 4 个小端 uint16（帧号、片数、首缺片、末缺片），首末相同表示一片，不表示范围。只返回到原视频地址。主机仅缓存近两帧、最多 40 ms、每帧不超过 256 片，响应间隔至少 10 ms，每秒最多 8 次。切屏、关键帧和关闭清除旧链。观看、Web、账号和旧端不启用。
- 0.4.5 的强制 NV12 读回只在高刷 LAN 控制会话的 H.264 SDR 起播积压时尝试配对。两张相邻 P 帧仍按序解码，只有时间戳和输出都匹配才可省去前图的 CPU 读回。普通启动队列在 80 ms 后开始收缩，最近 20 ms 内确有合并且仍有积压时最多延至 112 ms。后续版本的适用范围见下节。
- 2026-12-16 记录的本机合成 4K144 回环中，单片、非相邻双片均有无需额外 IDR 的恢复记录。强制缓存未命中则仍发出 IDR 请求。强制读回有过排队、起播刷新乃至高负载下呈现间隔不足以统计的样本，不能保证持续 144 fps。优先使用共享纹理。实际显示还受显示器刷新率和系统负载限制。

```powershell
# 沿用上文生成的测试客户端和 OGV_TEST_UHD_PLAYBACK=1
$env:OGV_TEST_UHD_REPAIR = '1'
$env:OGV_TEST_UHD_REPAIR_MISS = '0' # 改成 1，模拟请求未命中
go test -count=1 -timeout=2m -v ./cmd/opengv -run '^TestMyGoUHDRepair$'
# 以下不需要 GPU
go test -tags ogv_readback_test -run '^TestReadback' ./internal/media
go test -race ./cmd/opengv ./internal/host -run '^Test(SessionReadback|SessionRepair|VideoRepair)'
```

### 0.4.6：读回压力与末帧恢复

**NV12 读回仍需从 GPU 传输像素。** 普通 D3D11 输出可同步写进原生渲染器已释放的缓冲区，省去原生内存到 Go 的整帧复制。只有已验证尺寸、没有旧输出、能独占这块存储时才直写。对于下述硬解候选的首张关键帧，协商尺寸不超过 4096 × 2160 时可先借一块等大小的缓冲，必须验证实际可见尺寸完全匹配且 D3D11 读取成功才可发布，否则仍走普通解码队列。驱动返回额外画面时保留原顺序。

若首次非阻塞读取报告 GPU 仍在复制，优先用 DXGI 事件等待一次，最长申请 8 ms，计入原来的 80 ms 轮询预算。收到信号仍要重新核对 Map；不支持、超时或重试后仍忙则退回原轮询。上一次的信号没有到达就不复用事件。驱动调用和系统调度本身不受这两个时间值保证。

**先显示控制窗口，再协商编码。** Windows 局域网控制窗口独立异步探测一次解码能力。工作线程就绪后等候上限 1 秒，超时仅提供 H.264，迟到的探测不会另行发起连接。取消后不继续拨号；已进入原生库的探测可能留到该子进程退出。仅观看不等待这项探测。

**高刷硬解起播。** 仅限已获准的局域网控制、协商像素总数 ≥ 3840 × 2160 且帧率为 120–240 fps 的硬解候选。解码器就绪即发媒体注册。默认共享或可能切到 HEVC / AV1 的读回路径将等待上限从 120 ms 调到 350 ms。首个 HEVC 或 AV1 关键帧替换未用过的同尺寸、同帧率 AVC 硬解时，可复用 D3D11 设备和上下文。解码器、设备管理器和输出表面仍重建。失败时再冷启动，必要时退回软件。

工作线程真正取走有效首关键帧后，才可临时使用约 100 ms 的帧数加 1 槽，最多 16 槽。强制读回的 H.264 不借用。首包满 80 ms 后有积压才保留，112 ms 起停止扩展启动队列，仅当最近 20 ms 内有实际硬解出图且尚有余量时逐步收缩，最迟 160 ms 结束初始排空。此时已凭正常出图取得的常规额度仍有效，切换时不会在两种规则间短暂跌到更小值。容量上限可更早生效，不能覆盖任意长的驱动阻塞。

**默认共享纹理的短时保护。** 仅在稳定 SDR 会话连续 8 次用不到半个帧周期输出并交付一张真实共享纹理、且每次至多剩 1 帧时，才允许临时借用启动队列，最多 9 个完整视频单元。一次略超半周期的出图本身不续期；只有紧跟着的下一次出图与它合计仍不到一个周期，才能保留已建立的证据。

从最后一次健康出图算 50 ms，正常等包可扣除最多一个目标周期。原期限内若已经清空积压，允许凭连续 4 次快速交付恢复一次；再恢复要重新满足 8 次。到期后，仅当解码器还在交付且继续取帧时，才可短时保留最多 7 槽（原来更深的只收缩）；停止出图 50 ms 即失效，最迟不超过原期限后 100 ms。慢解码和积压本身不延续完整额度。

不等待队列填满，不省略压缩帧的解码，也不提高关键帧请求频率。切屏、退回 CPU、未确认共享或等待恢复时不续期。切屏被拒后需重新积累正常交付证据，换屏成功不沿用旧屏额度。长时间阻塞仍按原有限队列和关键帧机制恢复。`UHD shared spike` 是启动后观察到的共享队列深度，不是丢帧数。

#### 共享纹理何时切到 NV12

[压力判断](../cmd/opengv/session_shared_queue_windows.go)独立于上面的 8 次快速交付。仅限已授权的高刷 LAN 控制会话（硬解、SDR、像素总数 ≥ 3840 × 2160、120–240 fps）。切屏、最小化、设置不匹配、等待恢复或无法核实状态时重置统计。账号、仅观看和公网会话不参与。切换须同时满足以下条件。

- 每次按序提交恰好交付一张原尺寸 D3D11 共享纹理，从入队到交付不足 50 ms，交付后至多剩 1 帧排队。乱序、暂存或仍待出图都会中断统计。
- 按入队时间计，连续交付 `N ≥ 24` 张，相邻间隔不超过 5 个目标帧周期。首尾跨度至少 200 ms，且不超过 `1.5 × N × 目标帧周期`。
- 同期原生渲染器的 `drawn` 最多增加 1。绘制第 2 张新图就重新计数。仅有 UI 暂停、静止、单次慢解码、GPU 占用率高或 DXGI 帧率偏低都不满足切换条件。

[切换时](../cmd/opengv/session_media.go)保留当前有效纹理、解码器和参考链，清除共享队列额度。从下一次提交起，本会话改走 D3D11 NV12 读回，不自动切回。切换本身不请求 IDR，也不修改画质。纹理导入失败走独立的兼容回退，不计为压力切换，也不启用下述配对。

#### 读回配对与排队上限

[读回配对](../cmd/opengv/session_readback_windows.go)仅用于上述高刷 LAN 控制会话的强制读回或压力切换。只取已入队的相邻帧，两帧都解码。首秒最多尝试 4 对，要求含队首至少 4 帧、队首等满 2 个周期且尚未请求关键帧。压力切换的首秒从会话开始算。切换后若最小化、失去授权或有切屏请求，暂停配对和队列续期。

- **H.264** 只配对同 PPS 的相邻 P 帧。稳态要求含队首至少 3 帧、队首等满 1 个周期、已有至少 4 次有效出图且最近一次在 40 ms 内。最多存 4 次额度，每 4 个周期恢复 1 次。上次配对已确认替代、含队首至少 4 帧且队首等满 3 个周期时，可提前用至多 2 次，随后偿还。
- **AV1** 允许首秒配对。稳态配对仅限确认渲染停顿后自动切换到读回。只接受有时间分隔符、帧头与瓦片组分开的连续普通显示帧，原生端再核对时间戳、布局和输出数量。强制读回若已成功替代且持续出图，起播交接期可短暂保留 7 槽，最迟在首包后 192 ms 失效。
- **HEVC** 强制读回逐帧处理。确认渲染停顿并自动切换后，稳态可尝试将相邻帧配对，原生端核对切片和输出时间戳。和 AV1 一样，无法确认下一帧能替代时保留普通读回，继续按序解码压缩帧。
- **切换交接** 期间若仍在会话首秒内，且最近 40 ms 有符合条件的读回出图，三种编码均可临时借用起播队列至多 7 槽。到达首秒边界即恢复常规上限。迟来的切换不重开计时，解码器也不等队列填满。
- **队列扩容** 需要持续出图。常规额度从 3 槽增至 5 槽，有效期 40 ms。首秒后，若已验证配对替代成功且出图持续健康，可短暂借至 9 槽。突发余量以 60 ms 为界，另有 32 ms 的排空期限。压力切换后，连续慢读回若仍有实际交付、配对和排空证据，可保留已有额度。取出一对后剩余 3 帧且仍在 40 ms 内时，不会立即缩回 5 槽。出图中断后最多额外容纳一个 8 ms 的在途读回。物理队列上限仍为 9 帧。
- **自动降档** 单独统计。一个窗口解码工作量达到 30 帧且稳态合并占至少 1/8，计为本地解码压力，连续三次才触发普通自动降档。合并不计作网络丢帧或实际呈现，也不覆盖手动选择。主客户端还会核对[呈现是否持续落后](windows-stream-quality.md#换屏后会怎样)。

#### 末帧恢复

- **静止后检查最后一张。** 局域网补片连接使用 D3D11 时，一次提交没有出图而后续每次只出一张，最后一张仍可能留在解码器内。首张关键帧和刷新关键帧也可能延迟；若首次出图证明走的是软件解码，就不沿用这项推断。按连续提交和实际出图核对，额外输出补齐或新关键帧正常出图可消除疑点。单独的 H.264 分隔符、完整的单层 HEVC AUD 和 AV1 时间分隔符本身不产生画面，若它让解码器吐出上一张，也能结清对应欠帧。静止仍有疑点才走已有的有限刷新机制，不为此引入新协议。整帧完全丢失则继续用发送端末帧报告核对，即使帧号跨越 65535 → 0。
- **AV1 静止后只到了一张新图。** 部分 D3D11 解码器会一直等下一条时间分隔符。对于已正常出过图的 AV1 硬解，空闲至少 500 ms、没有先前欠帧或未取图、收到有明确分隔符前缀的完整图片而未出图时，尝试在本地补交一次两字节分隔符。它不发上网、不计作收到一帧。仍无图则保留原有恢复机制。只收到分隔符不启动等图超时。

#### 播放与末帧复测

以下命令使用 Windows x64、上文构建的主客户端 EXE、交互式桌面和本机合成回环。

```powershell
$env:OGV_TEST_UHD_PLAYBACK = '1'
$env:OGV_TEST_UHD_FPS = '144'
$env:OGV_TEST_UHD_STRICT = '1'
$env:OGV_TEST_UHD_SAMPLES = '30' # 可选，播放测试默认 7，范围 7–300
$env:OGV_TEST_TAIL = '1'
foreach ($readback in '0','1') {
    $env:OGV_DISABLE_SHARED_VIDEO = $readback
    go test -count=1 -timeout=4m -v ./cmd/opengv -run '^TestMyGo(UHDPlayback|(Single|Whole)TailLoopback)$'
    if ($LASTEXITCODE) { throw 'playback or tail failed' }
}
```

严格播放以第一份报告为起播基线，之后至少三分之二的窗口须长达 750 ms 且接收达到目标 90%（短测试允许一个例外，但不能全无有效窗口）。任一窗口因队列压力丢弃完整帧、多请求关键帧、新画面 DXGI 呈现间隔达到 100 ms（含采样时仍未结束的间隙），均判失败。连续两个有效窗口解码工作量不足接收量的 95%，或实际 DXGI 新图速率不足源帧率、窗口所在屏幕刷新率两者较小值的 80%，同样失败。固定窗口模式未知不能通过严格测试。共享与读回按实际 DXGI 回调区分；共享路径只允许首张特意未共享的图像先经 NV12 呈现，首图被合并不会抵消后续回退。故意丢片、命中补片和未命中恢复分开验收。分段计时只用于显式开启的已授权合成回环；Map 等待和原生复制已包含在 Feed 中，不能相加。`UHD readback spike` 只记录观察到的额外排队深度，不代表帧丢失。

补片使用 Windows 高精度计数器测量本地 RTT 和重排已用时间，以免同一时钟刻度内的延迟被当成零。剩余预算取原截止时间和高精度估算的较小值，仍为 RTT 留出 1 ms 余量，计数器不可用时回到原时钟。不扩大 3 ms 窗口。通过回环不代表屏幕刷新率达到源帧率，也不等于测过公网游戏。

### 不打开客户端窗口的 4K 呈现测试

[原生视频回环](../cmd/opengv/session_native_uhd_windows_test.go)用于单独检查视频管线，无需登录、运行主客户端或采集桌面。要求 Windows、NVENC、对应的硬件解码器和 DirectComposition。先在私有纹理上生成一秒运动图案并关闭编码器，再通过本机 UDP 回放。接收、解码、最新帧队列和原生渲染走客户端代码，目标是从未显示的 3840×2160 窗口。**DXGI Present 成功不代表显示器已扫描输出，也不衡量公网或同时采集、编码的性能。**

在新的 PowerShell 窗口中运行：

```powershell
$env:OGV_TEST_NATIVE_UHD = '1'
$env:OGV_TEST_UHD_FPS = '144' # 也可以测 165 或 240
$env:OGV_DISABLE_SHARED_VIDEO = '0' # 改为 1 单测 NV12 读回
go test -tags ogv_traffic_test -count=1 -timeout=2m -v ./cmd/opengv -run '^TestNativeUHDPlayback$'
```

默认分别测 H.264、HEVC 和 AV1。只测一种时，在正则末尾追加 `/^h264$`、`/^hevc$` 或 `/^av1$`。首秒为预热，须有首帧；后七秒分别统计接收、解码、绘制、呈现 FPS 和新图间隔。接收与呈现都须达到目标的 90%，解码工作量（含已验证的读回合并）须达到接收量的 95%。合并不计入呈现。稳态丢弃完整帧、额外请求关键帧、呈现停顿达到 100 ms、共享纹理意外回退或渲染器未释放全部提交帧都会导致测试失败。真实窗口、弱网和双机体验仍需单独验收。

### 三编码实播与反复启停

可单独检查跨设备共享纹理竞争。在已安装 NVENC、FFmpeg 与 FFprobe 的机器上，设置 `OGV_TEST_NV_CODECS=1`、`OGV_TEST_SHARED=1`、`OGV_TEST_SHARED_CONTENTION=1` 后运行 `go test -count=1 ./internal/media -run '^TestNVCodecStreams$'`。只用合成图像，另一个 D3D11 设备持有一到两个旧槽，测试 HEVC 和 AV1 是否继续交付正确纹理。结束后清除这三个测试变量。PQ 分支仅检查编码输出，不代表 HDR 端到端可用。

额外的 NVENC 播放测试需要本机支持所选格式的编码和解码，使用主客户端 EXE 的绝对路径 `OGV_MYGO_TEST_CLIENT`。测试先在私有 NV12 纹理上编码运动图案，关闭编码器后循环发送完整 GOP。只提供指定格式，不用 AVC 顶替 HEVC 或 AV1。144 fps 时请求 60,480 kbps。日志 `NV_MOVIE` 中的 `video_Mbps` 只按一段原始 GOP 的分片量和源时长计算。`NV_STREAM` 统计包括首秒在内的全部关键帧请求。测试持续时间、实际收帧、解码、呈现以及起播异常要分开看，不能用这个测试证明采集与编码同时运行时的吞吐量。

```powershell
$env:OGV_TEST_NV_MOVIE = '1'
$env:OGV_TEST_UHD_FPS = '144'
$env:OGV_TEST_NV_SECONDS = '4' # 单个 GOP，1–4 秒
$env:OGV_TEST_UHD_SAMPLES = '60'
$env:OGV_DISABLE_SHARED_VIDEO = '0'
go test -tags ogv_traffic_test -count=1 -timeout=8m -v ./cmd/opengv -run '^TestMyGoUHDNVENC$'
if ($LASTEXITCODE) { throw 'NVENC playback failed' }
```

个别 NVIDIA 异步 H.264 硬件 MFT 退出时仍可能处理最后提交的样本。仅在用过这一路径后，先通知输入结束，再排空已提交的输出；丢弃退出中的残余图像，不写到网络。关闭阶段轮询限制为 64 次和约 48 ms；不支持或失败时回到原来的刷新清理。Shutdown 后暂留引用约 3 ms 再释放。驱动调用本身不受该轮询计时保证。软件 MFT 和直接 NVENC 不走这段逻辑。

```powershell
# 只用合成首帧以及两次硬件编码，不需要桌面分享、真实账号或网络。
$env:OGV_TEST_TAIL_FIXTURE = '1'
go test -count=90 -timeout=10m -v ./cmd/opengv -run '^Test(DesktopFirstFrameNativeSizes|MyGoTailFixture)$'
$env:OGV_TEST_MEDIA_CODEC = '1'
go test -count=1 -timeout=4m -v ./internal/media -run '^TestSyntheticHardwareMFTReopen$'
$env:OGV_TEST_AV1_IDLE = '1'
go test -tags ogv_traffic_test -count=1 -v ./internal/media -run '^TestAV1IdleDelivery$'
```

### 静止后单帧唤醒实播

**准备录制。** 按上文设置主客户端 EXE 的绝对路径 `OGV_MYGO_TEST_CLIENT`。用 NVENC 在私有纹理上生成 H.264、HEVC 和 AV1 三份 4K144 录制，每份 110 帧，由 FFmpeg 校验。每次录制用新目录，已有的同名 `.wake` 文件不会被覆盖。

```powershell
$env:OGV_TEST_NV_WAKE_DIR = (New-Item -ItemType Directory -Path (Join-Path $env:TEMP ([guid]::NewGuid().ToString('N')))).FullName
$env:OGV_TEST_NV_VERIFY = '1'
go test -tags ogv_traffic_test -count=1 -v ./internal/host -run '^TestRecordNVENCWake$'
if ($LASTEXITCODE) { throw 'NVENC recording failed' }
```

**普通路径验收。** `OGV_DISABLE_SHARED_VIDEO=0` 要求有共享呈现，最多允许一张标记为起播首图的 NV12 画面。设为 `1` 强制读回，只接受 NV12 呈现。两种测试都拒绝中途混用。只测起播时，将 `TestMyGoUHDWake` 换为 `TestMyGoUHDColdStart`。

```powershell
foreach ($rb in '0','1') {
    $env:OGV_DISABLE_SHARED_VIDEO = $rb
    go test -tags ogv_traffic_test -count=1 -timeout=3m -v ./cmd/opengv -run '^TestMyGoUHDWake$'
    if ($LASTEXITCODE) { throw 'wake playback failed' }
}
```

**[压力切换专项](../cmd/opengv/session_uhd_wake_windows_test.go)。** 复用同一录制和主客户端 EXE，在能复现绘制停滞的 GPU 负载下运行。`OGV_TEST_PRESSURE_WAKE` 只选择验收模式，不制造负载。强制读回会报错，模式不匹配或未设录制目录会跳过，跳过不算通过。

```powershell
$env:OGV_DISABLE_SHARED_VIDEO = '0'
foreach ($mode in 'cold','wake') {
    $env:OGV_TEST_PRESSURE_WAKE = $mode
    go test -tags ogv_traffic_test -count=1 -timeout=3m -v ./cmd/opengv -run '^TestMyGoUHDPressureWake$'
    if ($LASTEXITCODE) { throw "pressure $mode failed" }
}
```

- `cold` 只验起播。两种模式都要求 `NV_BOOT` 的解码数加确认合并数等于 109，队列丢弃和关键帧请求均为零。最多合并 4 对，HEVC 合并数必须为零。可用 `NV_BOOT_STAGES` 定位首次丢弃。
- 每种编码都须在前 109 帧内触发 `PressureReadback`。`NV_PRESSURE` 中须有 `NV12 > boot`（`NV12Presents > BootNV12Presents`），共享与 NV12 呈现之和须等于总呈现数。允许共享呈现数为零，仅首图读回无法通过。
- `wake` 还要求静止期间心跳继续、画面计数不变。第 12 秒只发最后一张依赖帧，`NV_WAKE_VIEW` 的接收、解码、呈现各增加 1，新增呈现必须是 NV12，无新增关键帧请求。冷启动通过不能代替唤醒验收。逐帧 NV12 摘要另由 `TestAV1IdleDelivery` 检查。

## UI 与渲染停顿测试

两项测试都用本机合成码流和真实主客户端窗口。仅在空闲的 Windows x64 交互式测试桌面运行。下列三编码命令需要 NVENC 和相应的解码能力。[构建脚本](../tools/build-video.ps1)只在临时测试构建中注入一次 420 ms 等待。两个开关互斥，均要求输出名以 `.test.exe` 结尾，不能与 `-RetainedViewer` 同用。环境变量选择验收条件，单独设置不会制造停顿。测试 EXE 不用于分发。

| 测试构建 | 运行时开关 | 要验证的行为 |
| --- | --- | --- |
| `-TestUIStall` | `OGV_TEST_UI_STALL=1` | 暂停 MyGo 的 UI 回调。[测试](../cmd/opengv/session_video_windows_test.go)要求每个会话恰好一条停顿记录，期间至少有 2 张新图成功呈现。除允许的起播首图外，全程必须保持共享纹理。 |
| `-TestRenderStall` | `OGV_TEST_UHD_PRESSURE=1` | 在提交带回环标记的共享帧时暂停渲染线程。解码器仍能继续交付。[压力测试](../cmd/opengv/session_uhd_gate_windows_test.go)要求触发自动读回、后续持续呈现 NV12 新图，并通过起播后的严格播放检查。 |

### 暂停 UI 线程

在仓库根目录打开新的 PowerShell 7 会话运行。测试源为 3840×2160、144 fps，先编码 4 秒的运动图案，关闭编码器后循环播放，采集 12 份报告。

```powershell
$env:CGO_ENABLED = '1'
$env:OGV_MYGO_TEST_CLIENT = Join-Path $env:TEMP "OpenGV-ui-$([guid]::NewGuid()).test.exe"
./tools/build-video.ps1 -TestUIStall -Output $env:OGV_MYGO_TEST_CLIENT
$env:OGV_DISABLE_SHARED_VIDEO = '0'
$env:OGV_TEST_UI_STALL = '1'
$env:OGV_TEST_NV_MOVIE = '1'
$env:OGV_TEST_NV_SECONDS = '4'
$env:OGV_TEST_UHD_FPS = '144'
$env:OGV_TEST_UHD_SAMPLES = '12'
go test -tags ogv_traffic_test -count=1 -timeout=6m -v ./cmd/opengv -run '^TestMyGoUHDNVENC$'
```

**2026-12-17 单机 4K144 合成回环实测**（`stall-1.log`）。[三编码测试](../cmd/opengv/session_uhd_nvenc_windows_test.go)均通过，各有 11 个起播后采样窗口。暂停期间的新增数取自 UI 回调等待前后的 `presented` 差值，后两列为整轮累计。

| 编码 | UI 暂停 420 ms 期间新增 DXGI 呈现（张） | 共享纹理呈现（张） | 起播 NV12 呈现（张） |
| --- | ---: | ---: | ---: |
| H.264 | 60 | 1692 | 1 |
| HEVC | 62 | 1707 | 1 |
| AV1 | 60 | 1679 | 1 |

三轮窗口所在屏幕均报告 **59 Hz**。这里的 144 fps 是合成源的发送目标。60、62、60 是暂停期间 DXGI 接受的新画面数，说明 UI 线程暂停时视频仍在推进。桌面合成器可以在一次刷新前收到多张画面。本次没有测量物理显示器的扫描输出、双机传输、游戏流畅度或输入到显示的延迟。

### 暂停渲染线程

另开 PowerShell 7 会话，确保未启用 `OGV_TEST_UI_STALL`。起播时允许共享，强制读回无法验证自动切换。

```powershell
$env:CGO_ENABLED = '1'
$env:OGV_MYGO_TEST_CLIENT = Join-Path $env:TEMP "OpenGV-render-$([guid]::NewGuid()).test.exe"
./tools/build-video.ps1 -TestRenderStall -Output $env:OGV_MYGO_TEST_CLIENT
$env:OGV_DISABLE_SHARED_VIDEO = '0'
$env:OGV_TEST_UHD_PRESSURE = '1'
$env:OGV_TEST_UHD_PLAYBACK = '1'
$env:OGV_TEST_UHD_FPS = '144'
$env:OGV_TEST_UHD_SAMPLES = '15'
$env:OGV_TEST_NV_MOVIE = '1'
go test -tags ogv_traffic_test -count=1 -timeout=6m -v ./cmd/opengv -run '^TestMyGoUHD(PressurePlayback|NVENCPressure)$'
```

`PressurePlayback` 使用 MF 合成的 H.264 流，`NVENCPressure` 测三种编码。测试会核对自动切换日志。查看各次 `UHD fallback` 采样，首次出现 `active=true`（`PressureReadback`）后，标记须保持为真。NV12 累计呈现数不能回退，末次采样值须大于 1 且超过首次切换时的值。允许在首张共享图成功呈现前就触发切换。仅有起播首图、纹理导入失败或全程保持共享，均无法通过压力专项。上表记录的是 UI 停顿实测，渲染停顿需单独验收。

以下无窗口测试检查压力判定、设置限制和计数逻辑。实际 GPU 路径仍需用实窗回环验证。检查 `-v` 输出，`SKIP` 代表未执行。

```powershell
go test -count=1 -v ./cmd/opengv -run '^Test(SessionReadbackPressure.*|UHDPlaybackPressureEvidence|UHDPlaybackPathLog)$'
```
