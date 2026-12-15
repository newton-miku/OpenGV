# 4K 高刷新率验证

局域网直连且确认 NVENC 后，自动画质按两端刷新率和对端声明的上限选择帧率。4K 的 120、144、165、240 fps 起始目标分别为 50.4、60.48、69.3、100 Mbps。旧端最高请求 144 fps。公网直连和 MF 硬件路径的 4K 自动档最高 60 fps。这里的码率是初始预算，未测量可用带宽。手动设置优先。

在 Windows 项目根目录执行以下命令。第一项用明暗切换的 NV12 输入串行测试 MF 编码、解码和读回。第二项用带移动条纹的私有纹理测 NVENC 吞吐量。

```powershell
go run ./cmd/benchmark-encode -width 3840 -height 2160 -fps 144 -kbps 60480 -frames 1440 -prefer-hw-decode
g++ -DOGV_TEST_UHD -std=c++17 -O2 internal/media/frame_evidence_fixture.cc -o "$env:TEMP/ogv-uhd.exe" -ld3d11 -ldxgi -lmfplat -lmfuuid -lmfreadwrite -lole32 -loleaut32 -luuid -luser32 -lgdi32
& "$env:TEMP/ogv-uhd.exe" uhd
```

2026-12-13，RTX 5080 单机样本。第一项 10.93 秒解码 1439 帧，平均 131.67 fps，零解码错误。第二项在 144、165、240 档分别输出 288、330、480 帧，未限速时约 245 fps。两者负载不同。测试通过只说明码流可用，不能据此推断双机显示帧率或高速游戏图像质量。双机验收需使用持续运动的画面，同时记录采集、编码、传输、解码和实际呈现帧率与延迟。

## Windows 低延迟显示与统计

从仓库根目录执行 `./tools/build-video.ps1 -Output OpenGV.exe`。脚本使用 MyGo 临时副本和 Go overlay，在 DXGI 成功接受新视频帧时计数。普通 `go build` 保留共享纹理功能，呈现指标留空。更新 MyGo 时需要复查适配模块及构建脚本。

硬件解码先通过首帧验证 NV12，再用 D3D11 视频处理器将解码纹理转换为共享 BGRA 纹理，避免整帧经过系统内存。若转换失败或窗口请求 CPU 像素，后续帧回到 NV12 读回。兼容性排查可设置 OGV_DISABLE_SHARED_VIDEO=1。

会话信息中的采集和编码由新版主机按秒报告。接收只计完成组装的帧，解码耗时按每秒 Feed 总耗时除以输出帧数。提交、绘制、DXGI 呈现分别对应界面更新、画面被绘制代码取用、交换链接受新帧。显示器实际扫描输出还受系统合成影响。队列丢弃单独统计。解码前最多保留三帧，最新关键帧可清除旧依赖链。

静止画面遇到最后一帧分片缺失时，先留一个 500 ms 周期等待补齐，再按需请求关键帧。收到新分片或解码器暂存关键帧不算恢复；每次停滞最多 3 次空闲补帧，实际出图后才重置预算。切屏使用独立的确认和恢复定时器。单向视频会话不发送控制请求。

在「控制中心 → 画质」选择自动策略。普通网络压力连续三次时，「均衡」降低 15% 目标码率；「帧率优先」降低 20%，尽量保留帧率；「画质优先」降低 15% 并尝试降低一档帧率，恢复时先补足码率。持续两次严重拥塞会更早降码率；三种策略遇到持续解码或队列压力都会尝试降帧率。冷却五秒后，连续八次健康且有足够流量的采样可逐级恢复。接收码率是实际流量，不是可用带宽。手动指定画质会退出自动调整；支持完整调节的会话可以再切回自动，不改变全局偏好。

## 路径切换与低延迟编码

自动调节保留首次采样时的目标上限，切换线路后重新计算抖动和吞吐量。已确认的公网直连不超过 90 fps / 20 Mbps（4K 为 60 fps）；中转为 30 fps 和 12 Mbps 或更低的服务端限额。中转策略未知时暂停自动请求。线路恢复后需连续健康采样，并检查下一档解码耗时预算，避免在 30/60 fps 间来回切换。手动模式不参与。

NVENC 初始化与动态调码率统一使用一帧的 VBV 预算（最低 16000 bit）。这是码控参数，不是实际延迟。2026-12-15 在 RTX 5080 上用上方第二项合成测试复核，4K 144、165、240 档分别输出 288、330、480 帧，未限速吞吐量 238.0、238.0、239.3 fps。最后一档未达到持续 240 fps；未测试双机网络、复杂运动画质或最终显示。

## MyGo 视频与界面分层

- 一个窗口仍由 MyGo 合成，视频与控件不是两个原生窗口，也没有第二条交换链。桌面会话只保留标题栏，不再叠加底部工具栏。图像源常驻，视频不放入控件 Cache。使用构建脚本时，稳定版的 [PostVideo](../tools/mygo/video_repaint.go.txt) 在 UI 线程取出最新帧；只有纯画面更新才请求重绘，输入、状态或布局更新仍可重建 View。普通 go build 使用 Window.Update，保留兼容路径。
- 首帧、分辨率变化、同尺寸切屏及状态变化统一投递；普通视频帧仅替换图像。UI 忙碌时只保留最新帧，不能丢失已经排队的控件更新。NV12 在状态锁外复制，已显示、待提交和复制中的平面不共享可写存储。共享纹理按 NativeID 复用，NV12 上传复用纹理标识但每帧版本独立。DXGI 回调属于每个图像而不是纹理。
- Windows 联网预览、CI 产物和发布构建都使用 build-video.ps1。预览构建需要 PowerShell 7。右下角统计卡最多八行（时长、链路、帧率、码率、RTT、解码帧间隔、组帧丢失、分辨率），缺失项隐藏。帧率优先使用 DXGI 呈现值，没有呈现数据时显示解码帧率，详细分项在「连接信息」。可在「控制中心 → 工具 → 显示网络状态」关闭统计卡；同一帧因菜单等重绘而重复提交只计一次，不表示物理屏幕扫描次数。

离线回归（仓库根目录）：

```powershell
go test -race ./cmd/opengv ./internal/desktopui github.com/egoist/mygo/opengvbridge -run 'TestPresenter|TestSessionLayer|TestAppWindowSurface|TestPoolShared'
go test ./internal/desktopui -run '^$' -bench BenchmarkSessionStatFields -benchmem
```

统计格式化基准只比较字段变化和字段未变时的开销，不代表端到端帧率。实际渲染需用按上文构建的 EXE 和合成回环，分别检查 GPU 共享与 OGV_DISABLE_SHARED_VIDEO=1 下的 NV12 路径。

### MyGo 1.0 兼容性试验

Windows 客户端使用 v0.11.1。上游 [v1.0.0-beta.13 迁移说明](https://github.com/egoist/mygo/blob/v1.0.0-beta.13/docs/ui/migration.md) 将每帧执行的 View 改成一次挂载、信号驱动的视图。旧版 ui.Handle、ui.Cursor 和 ui.RGB 等接口不兼容。不能只改根模块版本，否则会影响输入焦点、菜单和会话生命周期。

```powershell
cd internal/mygobridge
go test -mod=readonly "-modfile=beta13.mod" -tags mygo_retained -race -count=5
```

隔离测试使用 OpenGV 的 NV12 图像桥和 MyGo 无窗口测试器。初始黑帧后更新 144 次，检查最终白帧、视图只挂载一次、文字绑定和布局测量次数不增加；再单独更新延迟文字。它不测真实显示吞吐量，也未将 beta 引入正式客户端。现有[独立只读预览](mygo-migration.md)使用 beta.13，主客户端仍需逐项迁移输入、焦点、菜单和窗口生命周期。

窗口回环测试使用 PowerShell 7，限定测试进程的 UI Automation。设置 OGV_MYGO_TEST_CLIENT 为本机构建的 EXE 后，运行：

```powershell
go test -count=1 ./cmd/opengv -run '^TestMyGo(Video|DisplaySwitch|Watch)Loopback$'
```
