# Windows 的 MyGo 界面与独立视频渲染

[主客户端](../cmd/opengv/)和[只读查看器](../cmd/ogv-watch/)都使用[根模块](../go.mod)锁定的 MyGo `v1.0.0-beta.14`。MyGo 负责窗口、控件、输入和统计浮层。实时视频和只读查看器的动态演示帧均由 OpenGV 渲染。主客户端的静态示例图、设备预览和窗口缩略图属于界面内容。每个视频窗口有独立的 D3D11 渲染线程和 DXGI 交换链，DirectComposition 将视频合成到同一 HWND 的透明界面下方。连接中和结束时显示不透明的状态页。

## 一帧画面如何到达窗口

1. [桌面会话](../cmd/opengv/session_media.go)先用 NV12 验证首图。后续符合条件的硬解输出由 D3D11 视频处理器转成[共享 BGRA 纹理](../internal/media/shared_video.h)。[只读查看器](../cmd/ogv-watch/watch_windows.go)也在首图后尝试共享。
2. [原生渲染线程](../internal/nativevideo/renderer_windows.go)持有自己的设备和交换链。[D3D11 后端](../internal/nativevideo/backend_windows.cpp)导入共享句柄，在键控互斥锁保护下采样纹理，并用 GPU 端 `CopyResource` 留存一份副本，供重试、缩放和静帧重绘使用。**共享帧无需 CPU 回读，仍有 GPU 内部复制。**
3. 共享不可用时可改用 NV12。硬解走这条路径时要把像素读回系统内存，再由原生渲染器上传。设置 `OGV_DISABLE_SHARED_VIDEO=1` 可以强制对照。只读查看器的本机演示直接生成 NV12。[独立应用窗口](../cmd/opengv/session_app_windows.go)各自将解码后的 RGBA 交给自己的渲染器，选择器只用缩略图。
4. [主客户端的 presenter](../cmd/opengv/session_presenter.go)合并尚未提交的画面，渲染线程只取最新一帧。[窗口状态](../cmd/opengv/session_model_windows.go)单独发给 UI 线程，包含尺寸和控件数据，不携带纹理或像素。只读查看器[直接提交画面](../cmd/ogv-watch/feed_windows.go)，统计文字用信号更新。两端分别统计提交、绘制和成功呈现的新图，重绘同一帧不重复计数。

[UI 与渲染停顿测试](uhd-quality.md#ui-与渲染停顿测试)使用两个独立的主客户端测试构建。`-TestUIStall` 配合 `OGV_TEST_UI_STALL=1` 检查界面阻塞时视频能否继续呈现。`-TestRenderStall` 配合 `OGV_TEST_UHD_PRESSURE=1` 检查渲染受阻时能否自动切换到 NV12。DXGI 接受新画面的次数不能用来推算显示器实际扫描次数。

### 独立应用窗口

[独立窗口视频通道](../cmd/opengv/session_app_video_windows.go)根据窗口 ID 和本次打开的序号选择渲染器。JPEG 在接收线程解码为 RGBA，直接提交给该窗口的渲染线程。尺寸与输入状态稳定时，后台继续拉帧。远端尺寸、光标、输入状态或本地焦点有变化时，界面再更新布局和输入映射。选择器仅接收不超过 192×108 的缩略图。首次成功呈现后，若独立窗口仍在前台，才收起桌面。

## 自动检查依赖

在仓库根目录运行 `python -B tools/update_mygo.py`，查询并校验 MyGo v1 标签。添加 `--apply` 才会同步根模块和移动绑定的依赖文件。运行 `python -B tools/test_update_mygo.py` 可离线验证版本比较和写入失败时的恢复流程。

[依赖检查工作流](../.github/workflows/mygo.yml)每日运行，也可手动触发。发现变化时，在临时检出中构建主客户端和查看器，成功后输出 `mygo.patch` 供审查。该工作流只有代码读取权限。普通用户使用[客户端更新](software-updates.md)时无需安装 Go 或单独下载 MyGo。

## 窗口行为

### Windows 完整桌面

- **标题栏。** [完整桌面](../internal/desktopui/session.go)只保留 40 DIP 高的标题栏，没有底部工具栏。全屏或手动隐藏后，在顶部中央悬停 420 ms 可临时唤回同一标题栏，不改变视频布局。拖动或捕获鼠标时不触发。独立应用窗口保留自己的悬浮条。
- **窗口尺寸。** [会话外窗](../cmd/opengv/session_fit_windows.go)下限从 800×480 降至 **480×300 DIP**。默认请求 1280×720 DIP 客户区；首次显示前仅在默认居中窗口超出工作区时缩小，不等首帧。拖边与「控制中心 → 窗口 → 适应画面比例」共用下限；后者只按当前画面调整一次本机窗口，不锁比例、不改远端分辨率。
- **窄窗布局。** 内容宽度不足 640 DIP 时隐藏时长，「独立窗口」只显示图标；不足 560 DIP 时多屏标签合为「全部显示屏」。[控制中心](../internal/desktopui/session_controls.go)在窄窗中可缩为图标，高度不足时将全屏、退出等操作移到菜单顶部。长菜单、连接详情和按键映射正文可滚动。
- **画面布局。** [会话窗口](../cmd/opengv/session_window.go)将标题栏占用的高度按当前缩放换算为物理像素，再把上边距和画面缩放方式交给渲染器。全屏或隐藏标题栏时上边距为零。改变窗口大小会重绘保留的画面，即使远端已停止发包。
- **输入。** 统计浮层允许点击穿透，菜单阻断远端输入。[指针移动](../internal/desktopui/session_motion_test.go)在无按钮按下、悬停状态不变时无需重建控件。多按钮拖动保持捕获到最后一个按钮松开。失焦或最小化会收起菜单、释放输入，恢复后须重新单击画面。
- **最小化。** [会话窗口](../cmd/opengv/session_window.go)最小化后继续接收和解码，只暂缓普通画面提交；单纯失焦不会暂缓提交。首帧、切屏和视频尺寸变化仍随状态提交。统计更新不取走暂存帧，替换暂存帧也不计入「待提交帧替换」。还原时提交最新帧，不等新包；断开时释放暂存帧。

### 独立只读窗口

[ogv-watch](../cmd/ogv-watch/) 是单独构建的查看器（最小 360×240 DIP），与主客户端的观看模式分开。两端共用分片重组、帧序检查和[统计布局](../internal/streamhud/layout.go)。查看器在整个客户区等比显示视频。单击画面或按 H 切换统计，F11 切换全屏，Esc 退出全屏。

- **本机演示。** 无参数启动只生成合成画面，不采集桌面。空格暂停或恢复；隐藏时停止生成。
- **局域网只看。** 窗口最小化或隐藏时（`WindowHidden`）仍解码 H.264。首帧照常发布，之后[只暂存最新帧](../cmd/ogv-watch/output_windows.go)，替换或退出时释放废弃的纹理句柄。还原时发布暂存帧一次，无需新包。
- **仅限可信网络，传输未加密。** 只接受 `--connect-session <局域网 IP[:端口]> --view-only`，调用方须在 5 秒内向标准输入管道写完访问密码原始字节（不加换行）并关闭。不接受命令行密码、公网地址、主机名、控制握手或账号交接；无远程输入、剪贴板、文件传输、音频播放或切屏。

### 静止画面补帧与双会话故障隔离

**静止画面。** 两端共用 [IdleRefresh](../internal/desktopcore/video.go)，每 500 ms 检查一次。首帧未出、恢复无输出或共享纹理回退时可请求关键帧；末帧缺片先等一个周期。每次停滞最多 3 次空闲重试，解码出图后重置。局域网只看也可请求，单向 `videoOnly` 不发控制包。整帧丢失且无后续包时，只有已授权的局域网控制会话能借助对端的 [`videoTailV1`](../cmd/opengv/session_tail_windows.go) 请求关键帧，沿用同一重试上限。该字段只表示对端完整写出，不是收包确认。

**进程隔离。** 各桌面控制会话在独立子进程中解码和渲染。[主窗](../cmd/opengv/session_registry.go)登记进程和窗口，不转发逐帧视频。

- [双会话回环](../cmd/opengv/session_isolation_windows_test.go)共用临时配置。强退一个测试子进程并确认其登记已清除后，另一个须在原连接上再上报至少两次有效统计（`FPSx10`、`RecvKbps` 均大于 0）。剩余会话正常退出后才可取得被控角色。
- [带主窗的回环](../cmd/opengv/session_isolation_main_windows_test.go)还检查原主窗可见、响应 `WM_NULL`，会话列表按 0 → 2 → 1 → 0 更新。测试使用受限 Job 和[专用入口](../cmd/opengv/session_isolation_entry_windows_test.go)，不启动账号服务、局域网发现或托盘。

## 构建与测试

在 Windows 10/11 x64 的仓库根目录运行，使用 Go 1.27.3+、MinGW-w64 GCC/G++ 和 PowerShell 7。普通 `go build` 和[构建脚本](../tools/build-video.ps1)使用相同的原生视频路径，都包含 DXGI 呈现计数。脚本先测试原生渲染器，主客户端另有托盘注册状态适配和输入测试。`-RetainedViewer` 选择只读查看器，使用 `mygo_retained` 构建标签和同一份依赖。

### 分层验证

用 `go list -mod=readonly -deps ./internal/nativevideo ./internal/media` 查看解码和渲染依赖。Windows CI 会拦截两者对 MyGo 或桌面 UI 包的直接或间接依赖。

在交互式桌面上，以下命令分别验证渲染器像素和真实窗口的合成效果。[窗口适配层](../internal/mygowindow/video_windows.go)查找当前进程拥有的 MyGoSurface 子窗口，使原生视频和透明界面使用同一个合成目标。顶层窗口仍负责最小化、恢复和输入。即使 DXGI 已接受视频帧，错误绑定到顶层窗口也可能出现整片透明。回归测试同时检查加载时的浅色壁纸、播放时的透明 UI 与最终合成颜色，以及断开后遮挡视频的状态页。

```powershell
$env:OGV_TEST_NATIVE_VIDEO = '1'
go test -count=1 -v ./internal/nativevideo
$env:OGV_TEST_OVERLAY = '1'
go test -count=1 -v ./cmd/opengv -run '^TestSessionOverlay$'
Remove-Item Env:OGV_TEST_NATIVE_VIDEO, Env:OGV_TEST_OVERLAY
```

### 无窗口回归

依赖已缓存时可设置 `$env:GOPROXY = 'off'`。以下测试无需预先生成客户端。在未启用 GPU 夹具的环境中运行。

```powershell
$env:CGO_ENABLED = '1'
go test -mod=readonly -race -count=1 ./internal/nativevideo
go test -mod=readonly -tags mygo_retained -race -count=1 ./cmd/ogv-watch
go test -mod=readonly -race -count=1 -run '^Test(NativeSessionVideo|NativeAppWindowSurface|AppWindowSurfaceLayers|Retained.*)$' ./internal/desktopui
go test -mod=readonly -race -count=1 -run '^TestSession(RecallTitleBar|CompactTitleHitTargets|ControlCenter.*|DialogLayout|LayerRefresh)$' ./internal/desktopui
go test -mod=readonly -race -count=1 -run '^Test(IdleRefresh.*|SessionDecoder(StillPictureRefresh|LostWholeTail))$' ./internal/desktopcore ./cmd/opengv
go test -mod=readonly -race -count=1 -run '^Test(Presenter.*|Session(Initial|Fit)Bounds.*|PresentIntervals.*|Isolation(Profile|SessionArgs|MainViewTracksChildExit))$' ./cmd/opengv
go test -mod=readonly -tags opengv_input_test -count=1 -run '^TestSessionPassivePointer' ./internal/desktopui
```

[查看器的界面测试](../cmd/ogv-watch/view_windows_test.go)用渲染替身连续更新 144 次，检查文字绑定、测量和布局次数不变，再单独更新 RTT。可将 `OGV_RETAINED_SNAPSHOT` 指向尚不存在的 PNG 路径，导出测试中合成的演示画面和统计浮层。该图无法验证真实 GPU 呈现。

### 实窗回环

以下回环会打开真实窗口，只在空闲的交互式测试桌面按组运行。测试使用临时配置，向 `127.0.0.1` 发送合成视频，不采集桌面。若只验证后端，可单独设置 `OGV_TEST_NATIVE_VIDEO=1` 并运行 `go test -count=1 -v ./internal/nativevideo`，结束后清除该变量。

```powershell
$env:OGV_MYGO_TEST_CLIENT = Join-Path $env:TEMP "OpenGV-$([guid]::NewGuid()).exe"
./tools/build-video.ps1 -Output $env:OGV_MYGO_TEST_CLIENT
$env:OGV_RETAINED_TEST_CLIENT = Join-Path $env:TEMP "ogv-watch-$([guid]::NewGuid()).exe"
./tools/build-video.ps1 -RetainedViewer -Output $env:OGV_RETAINED_TEST_CLIENT

# 主客户端：检查标题栏和连接信息，另测控制 / 观看切屏
$env:OGV_TEST_COMPACT = '1'  # 仅 Video 按窗口 DPI 缩到外窗下限
go test -count=1 -v -run '^TestMyGo(Video|DisplaySwitch|Watch)Loopback$' ./cmd/opengv
# 只读查看器连续播放
go test -count=1 -v -run '^TestMyGoRetainedWatchLoopback$' ./cmd/opengv

# 只读查看器最小化、还原与最后一帧
$env:OGV_TEST_RETAINED_MINIMIZE = '1'
go test -count=1 -v -run '^TestMyGoRetainedMinimizeLoopback$' ./cmd/opengv

# 主客户端：最小化与还原、末帧整帧丢失（均需 DXGI 回调）
$env:OGV_TEST_MINIMIZE = '1'
go test -count=1 -v -run '^TestMyGoMinimizeLoopback$' ./cmd/opengv
$env:OGV_TEST_TAIL = '1'
go test -count=1 -v -run '^TestMyGoWholeTailLoopback$' ./cmd/opengv

# 可选：GPU 桌面上用主客户端测试合成 4K 播放及丢片恢复，默认要求共享纹理和 DXGI 回调
$env:OGV_TEST_UHD_PLAYBACK = '1'
go test -count=1 -v -run '^TestMyGoUHD(Playback|Recovery)$' ./cmd/opengv

# 双会话用预构建客户端；带主窗版自行离线编译，不依赖上述 EXE
$env:OGV_ISOLATION_TEST_CLIENT = $env:OGV_MYGO_TEST_CLIENT
go test -count=1 -v -run '^TestMyGoSessionIsolationLoopback$' ./cmd/opengv
$env:OGV_ISOLATION_TEST_MAIN = '1'
go test -count=1 -v -run '^TestMyGoSessionIsolationMainLoopback$' ./cmd/opengv
```

- [视频回环](../cmd/opengv/session_video_windows_test.go)中，设置 `OGV_TEST_SHARED=1` 后，`Video` 和 `RetainedWatch` 都要求共享纹理与 DXGI 成功呈现日志。另开终端用 `OGV_DISABLE_SHARED_VIDEO=1` 测 NV12，避免同时设置两者。
- 检查最终画面时设置 `$env:OGV_TEST_VIDEO_PIXELS = '1'`，单独运行 `go test -count=1 -v -run '^TestMyGoVideoLoopback$' ./cmd/opengv`。[合成检查](../cmd/opengv/session_composition_windows_test.go)核对回环窗口的进程归属，并验证标题栏、黑边和双色画面。Windows Graphics Capture 不可用时会短暂置顶测试窗口，只检查未被遮挡的指定像素，不保存桌面图像。此测试不能测量显示器扫描输出。
- [最小化回环](../cmd/opengv/session_minimize_windows_test.go)检查最小化时继续解码、不再提交普通帧；还原后动态画面继续播放，停发时也能呈现一次暂存帧。
- [只读查看器最小化回环](../cmd/opengv/session_retained_minimize_windows_test.go)使用只读握手和合成视频。验证动态播放、最小化期间不提交或呈现新帧、还原时恢复播放，并检查停发后还原所呈现的序列号等于最后解码帧。仅在显式设置 `OGV_LOOPBACK_METRICS=1` 且连接回环地址时，查看器才将测试指标写入本地标准输出管道。这些指标不会随控制消息发送到网络。另测强制读回时取消 `OGV_TEST_SHARED` 并设 `OGV_DISABLE_SHARED_VIDEO=1`。
- [4K 回环](../cmd/opengv/session_uhd_windows_test.go)分别统计接收、解码、提交、绘制和 DXGI 呈现。[呈现间隔](../cmd/opengv/session_present_gaps_windows.go)的 P95 和最大值只统计新帧之间的间隔，最小化、还原、切屏或视频尺寸变化时重置。这些读数不代表屏幕刷新率或端到端延迟。
- 隔离用例发现已有 OpenGV 时会跳过。查看 `-v` 输出，`SKIP` 不算通过。回环不覆盖真实网络、游戏、完整生产启动或其他平台。

## 历史记录

### 2026-12-16 机械迁移审计

审计使用 OpenGV `4f591bc9`（2026-12-15）、Windows/amd64、Go 1.27.4，比较 MyGo `a6b14439` → `fbcf77d0`。按该提交原始字节导出客户端及 UI 编译依赖，根模块扫描 297 个 Go 文件，其中 109 个直接导入 `mygo/ui`。另扫当时嵌套模块的 3 个文件，无改写或 TODO。以下只记录机械改写时的工作量。

| 目录 | 改写文件（非测试 + 测试） | 含 TODO 文件 | TODO（非测试 + 测试） |
| --- | ---: | ---: | ---: |
| `internal/desktopui` | 37 + 9 | 38 | 517 + 6 |
| `cmd/opengv` | 4 + 4 | 4 | 2 + 3 |
| `internal/shortcut` | 1 + 0 | 0 | 0 |
| **合计** | **55** | **42** | **528** |

当时复扫新增改写 **0**，仍有 528 条提示，主要涉及元素键（161）、样式（146）和只执行一次的分支或循环（95）。`internal/desktopui/app.go` 单文件 98 条。本机 CRLF 副本报 109 个改写文件，多出的 54 个只是换行变化，TODO 相同。

当时的 `internal/desktopui` 在迁移前可编译。仅做机械改写并换到 beta 后，`go test -c` 在 52 个文件中报出 **383 条诊断**（非测试 249，测试 134），其中 16 个测试文件未被工具改写。诊断可能连锁，不能与 TODO 相加。此项未包含 `cmd/opengv`。

## 回归范围

- **窗口和控件。** MyGo 的 `ui.View` 在挂载时构建视图，[控制器通过信号发布状态](../internal/desktopui/retained.go)。核对输入焦点、菜单、滚动位置和弹窗，确认静帧能更新浮层、动帧不重建控件。另验冷启动、托盘唤回、多窗口关闭、定时器取消及迟到回调。
- **画面。** 分开验证共享纹理和强制 NV12。检查首帧、遮挡恢复、切屏、缩放及结束清屏。主客户端在首张新图成功呈现且窗口可见后，才向启用状态报告的父进程通知就绪。
- **输入与权限。** [完整桌面](smart-desktop-input.md)使用物理键和远端 IME。核对 DPI、黑边坐标和相对鼠标。失焦、最小化、切屏或断线时释放捕获和按键。[独立窗口](independent-window-remote.md)另行授权，本地 IME 只发确认文字。仅观看不发输入，受限协助不开放工具。
- **平台。** Windows 原生渲染器留在桌面端。Linux 服务、Android 和网页查看器需各自回归。
