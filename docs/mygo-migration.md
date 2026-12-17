# OpenGV 桌面端迁移至 MyGo 1.0

**Windows 主客户端已升级到兼容分支 v0 的 `f94f6f9d7fe4`。** 只读查看器使用 v1.0.0-beta.13。该版的 `ui.View` 在挂载时构建视图，不再逐帧执行。只改 API 可能让画面、权限和输入状态停在初值。只读查看器与 `mygo_retained` 桥接测试均不替代完整客户端验收。

### 自动检查依赖

在仓库根目录运行 `python tools/update_mygo.py`，可查询 v0 分支和 v1 标签、下载并校验两个版本。添加 `--apply` 才会同步主模块、桥接和移动绑定的依赖文件。运行 `python -B tools/test_update_mygo.py` 可离线验证版本比较和写入失败时的恢复流程。

[依赖检查工作流](../.github/workflows/mygo.yml)每日运行，也可手动触发。发现变化时，在临时检出中构建主客户端和查看器，成功后输出 `mygo.patch` 供审查。该工作流只有代码读取权限。普通用户使用[客户端更新](software-updates.md)时无需安装 Go 或单独下载 MyGo。

## 目前能用什么

### Windows 完整桌面（v0 兼容分支）

- **标题栏。** [完整桌面](../internal/desktopui/session.go)只保留 40 DIP 高的标题栏，没有底部工具栏。全屏或手动隐藏后，在顶部中央悬停 420 ms 可临时唤回同一标题栏，不改变视频布局。拖动或捕获鼠标时不触发。独立应用窗口保留自己的悬浮条。
- **窗口尺寸。** [会话外窗](../cmd/opengv/session_fit_windows.go)下限从 800×480 降至 **480×300 DIP**。默认请求 1280×720 DIP 客户区；首次显示前仅在默认居中窗口超出工作区时缩小，不等首帧。拖边与「控制中心 → 窗口 → 适应画面比例」共用下限；后者只按当前画面调整一次本机窗口，不锁比例、不改远端分辨率。
- **窄窗布局。** 内容宽度不足 640 DIP 时隐藏时长，「独立窗口」只显示图标；不足 560 DIP 时多屏标签合为「全部显示屏」。[控制中心](../internal/desktopui/session_controls.go)在窄窗中可缩为图标，高度不足时将全屏、退出等操作移到菜单顶部。长菜单、连接详情和按键映射正文可滚动。
- **同窗分层。** D3D11 共享纹理和 NV12 都由 MyGo 与标题栏、统计浮层在同一窗口合成。视频不进控件缓存，不另开交换链。[presenter](../cmd/opengv/session_presenter.go)用单槽合并待提交帧。通过 [build-video.ps1](../tools/build-video.ps1) 构建时，`PostVideo` 在 UI 线程取最新帧，纯画面只请求重绘；首帧、切屏、视频尺寸或状态变化仍优先更新完整视图。独立应用窗口同尺寸换帧也只请求重绘。普通构建走 `Window.Update`，没有 DXGI 呈现回调。
- **输入。** 统计浮层允许点击穿透，菜单阻断远端输入。视频构建中，[画布上的指针移动](../internal/desktopui/session_motion_test.go)在无按钮按下、悬停状态不变时无需重建控件。多按钮拖动保持捕获到最后一个按钮松开。失焦或最小化会收起菜单、释放输入，恢复后须重新单击画面。
- **最小化。** [会话窗口](../cmd/opengv/session_window.go)最小化后继续接收和解码，只暂缓普通画面提交；单纯失焦不会暂缓提交。首帧、切屏和视频尺寸变化仍随状态提交。统计更新不取走暂存帧，替换暂存帧也不计入「待提交帧替换」。还原时提交最新帧，不等新包；断开时释放暂存帧。

### 独立只读窗口（v1.0.0-beta.13）

[ogv-watch](../cmd/ogv-watch/) 是单独构建的查看器（最小 360×240 DIP），不替代主客户端的观看模式。[`RetainedVideo`](../internal/mygobridge/retained_windows.go) 换帧无需重新挂载视图，统计用信号独立更新；两端共用分片重组、帧序检查和[读数布局](../internal/streamhud/layout.go)。单击画面或按 H 切换统计，F11 切换全屏，Esc 退出全屏。

- **本机演示。** 无参数启动只生成合成画面，不采集桌面。空格暂停或恢复；隐藏时停止生成。
- **局域网只看。** 窗口最小化或隐藏时（`WindowHidden`）仍解码 H.264。首帧照常发布，之后[只暂存最新帧](../cmd/ogv-watch/output_windows.go)，替换或退出时释放废弃的纹理句柄。还原时发布暂存帧一次，无需新包。
- **仅限可信网络，传输未加密。** 只接受 `--connect-session <局域网 IP[:端口]> --view-only`，调用方须在 5 秒内向标准输入管道写完访问密码原始字节（不加换行）并关闭。不接受命令行密码、公网地址、主机名、控制握手或账号交接；无远程输入、剪贴板、文件传输、音频播放或切屏。

### 静止画面补帧与双会话故障隔离

**静止画面。** 两端共用 [IdleRefresh](../internal/desktopcore/video.go)，每 500 ms 检查一次。首帧未出、恢复无输出或共享纹理回退时可请求关键帧；末帧缺片先等一个周期。每次停滞最多 3 次空闲重试，解码出图后重置。局域网只看也可请求，单向 `videoOnly` 不发控制包。整帧丢失且无后续包时，只有已授权的局域网控制会话能借助对端的 [`videoTailV1`](../cmd/opengv/session_tail_windows.go) 请求关键帧，沿用同一重试上限。该字段只表示对端完整写出，不是收包确认。

**进程隔离。** 各桌面控制会话在独立子进程中解码和渲染。[主窗](../cmd/opengv/session_registry.go)登记进程和窗口，不转发逐帧视频。

- [双会话回环](../cmd/opengv/session_isolation_windows_test.go)共用临时配置。强退一个测试子进程并确认其登记已清除后，另一个须在原连接上再上报至少两次有效统计（`FPSx10`、`RecvKbps` 均大于 0）。剩余会话正常退出后才可取得被控角色。
- [带主窗的回环](../cmd/opengv/session_isolation_main_windows_test.go)还检查原主窗可见、响应 `WM_NULL`，会话列表按 0 → 2 → 1 → 0 更新。测试使用受限 Job 和[专用入口](../cmd/opengv/session_isolation_entry_windows_test.go)，不启动账号服务、局域网发现或托盘。

### 构建与回环（Windows x64、Go、MinGW、PowerShell 7）

在仓库根目录执行，需已缓存依赖。**无窗口单测**不需要预构建客户端：

```powershell
$env:GOPROXY = 'off'; $env:CGO_ENABLED = '1'
go test -mod=readonly -race -count=1 -run '^TestSession(RecallTitleBar|CompactTitleHitTargets|ControlCenter.*|DialogLayout|LayerRefresh)$' ./internal/desktopui
go test -mod=readonly -race -count=1 -run '^Test(IdleRefresh.*|SessionDecoder(StillPictureRefresh|LostWholeTail))$' ./internal/desktopcore ./cmd/opengv
go test -mod=readonly -race -count=1 -run '^Test(Presenter.*|Session(Initial|Fit)Bounds.*|PresentIntervals.*|Isolation(Profile|SessionArgs|MainViewTracksChildExit))$' ./cmd/opengv
go -C internal/mygobridge test -mod=readonly '-modfile=beta13.mod' -tags mygo_retained -race -count=1
go test -mod=readonly -race -count=1 ./cmd/ogv-watch/output_windows.go ./cmd/ogv-watch/output_windows_test.go
```

**以下回环会打开真实窗口**，只在空闲的交互式测试桌面按组运行。测试用临时配置，向 `127.0.0.1` 发送合成视频，不采集桌面。构建脚本先跑临时 overlay 测试；`-RetainedViewer` 另测[窗口可见性](../cmd/ogv-watch/view_windows_test.go)和[静帧恢复](../cmd/ogv-watch/watch_windows_test.go)，不改主模块版本。可将 `OGV_RETAINED_SNAPSHOT` 指向尚不存在的 PNG 文件，随查看器构建导出合成测试图。

```powershell
$env:OGV_MYGO_TEST_CLIENT = Join-Path $env:TEMP "OpenGV-$([guid]::NewGuid()).exe"
./tools/build-video.ps1 -Output $env:OGV_MYGO_TEST_CLIENT
$env:OGV_RETAINED_TEST_CLIENT = Join-Path $env:TEMP "ogv-watch-$([guid]::NewGuid()).exe"
./tools/build-video.ps1 -RetainedViewer -Output $env:OGV_RETAINED_TEST_CLIENT

# 主客户端：检查标题栏和连接信息，另测控制 / 观看切屏
$env:OGV_TEST_COMPACT = '1'  # 仅 Video 按窗口 DPI 缩到外窗下限
go test -count=1 -v -run '^TestMyGo(Video|DisplaySwitch|Watch)Loopback$' ./cmd/opengv
# beta.13：检查连续出图，不操作最小化
go test -count=1 -v -run '^TestMyGoRetainedWatchLoopback$' ./cmd/opengv

# beta.13：最小化、还原与最后一帧（需增强查看器）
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

- [视频回环](../cmd/opengv/session_video_windows_test.go)中，`OGV_TEST_SHARED=1` 对 `Video` 额外检查呈现指标标签，对 `RetainedWatch` 要求共享纹理与 DXGI 呈现日志。另开终端用 `OGV_DISABLE_SHARED_VIDEO=1` 测 NV12，不要同时设置两者。
- [最小化回环](../cmd/opengv/session_minimize_windows_test.go)检查最小化时继续解码、不再提交普通帧；还原后动态画面继续播放，停发时也能呈现一次暂存帧。
- [beta.13 最小化回环](../cmd/opengv/session_retained_minimize_windows_test.go)使用只读握手和合成视频。验证动态播放、最小化期间不提交或呈现新帧、还原时恢复播放，并检查停发后还原所呈现的序列号等于最后解码帧。测试专用指标仅在显式设置 `OGV_LOOPBACK_METRICS=1` 且连接回环地址时输出；不会随控制消息发送到网络。另测强制读回时取消 `OGV_TEST_SHARED` 并设 `OGV_DISABLE_SHARED_VIDEO=1`。
- [4K 回环](../cmd/opengv/session_uhd_windows_test.go)分别统计接收、解码、提交、绘制和 DXGI 呈现。[呈现间隔](../cmd/opengv/session_present_gaps_windows.go)的 P95 和最大值只统计新帧之间的间隔，最小化、还原、切屏或视频尺寸变化时重置。这些读数不代表屏幕刷新率或端到端延迟。
- 隔离用例发现已有 OpenGV 时会跳过。查看 `-v` 输出，`SKIP` 不算通过。回环不覆盖真实网络、游戏、完整生产启动或其他平台。

## 机械迁移实测

OpenGV `4f591bc9`，Windows/amd64，Go 1.27.4，MyGo `a6b14439` → `fbcf77d0`。以下是该提交的历史审计，不是当前工作区的统计。脚本按该提交原始字节导出客户端及 UI 编译依赖：根模块扫描 297 个 Go 文件（109 个直接导入 `mygo/ui`），嵌套模块 `internal/mygobridge` 的 3 个文件另扫，无改写或 TODO。

| 目录 | 改写文件（非测试 + 测试） | 含 TODO 文件 | TODO（非测试 + 测试） |
| --- | ---: | ---: | ---: |
| `internal/desktopui` | 37 + 9 | 38 | 517 + 6 |
| `cmd/opengv` | 4 + 4 | 4 | 2 + 3 |
| `internal/shortcut` | 1 + 0 | 0 | 0 |
| **合计** | **55** | **42** | **528** |

复扫新增改写 **0**，528 条提示仍在。优先查元素键（161）、样式（146）和只执行一次的分支或循环（95）；`internal/desktopui/app.go` 单文件 98 条。本机 CRLF 副本报 109 个改写文件，多出的 54 个只是换行变化，TODO 相同。

`internal/desktopui` 在稳定版可编译；改写后换 beta，`go test -c` 在 52 个文件中报出 **383 条诊断**（非测试 249，测试 134），其中 16 个测试文件未被工具改写。诊断可能连锁，不能与 TODO 相加；不含 `cmd/opengv`。

## 人工迁移顺序

1. **迁移窗口状态。** `cmd/opengv` 有 7 个 `ui.View` 入口：主窗、会话、窗口选择器、独立窗口、文件传输、终端、端口映射。保持 [UI 与控制器分工](project-structure.md)，通过 `Window.Update` / `Context.Post` 在 UI 线程写信号。空 `Update` 和 `Invalidate` 不会重跑 `session_tools.go` 的 `snapshot/fill`。表单指针换 `ui.NewSignal`，列表用稳定 ID + `ui.For`，条件用 `ui.Show`，尺寸在绑定内读 `c.Size().Get()`。
2. **拆开视频和首帧通知。** 保留 [presenter](../cmd/opengv/session_presenter.go) 的单槽合帧；纯视频只走 `applyVideo`，切屏、改尺寸、结束时同步更新状态。[会话窗口](../cmd/opengv/session_window.go) 的 `ready/readyFrame` 要移出视图构建，在首个视频帧绘制后只通知一次，不能用解码或赋值代替。
3. **接通图源。** 桥内调用 `imagesrc.Enable()`，用 `ui.Image(func() ui.ImageSource { … })` 绑定。同一图源换帧时调用 `Frame` 收到的刷新回调。无窗口对照：省略 `Enable` 会挂载失败，省略刷新只画首帧。
4. **重做浮层与事件路由。** 统计和提示允许点击穿透，菜单、设置、授权弹窗阻断远端输入。`PopoverBase/DialogBase` 用开关信号，菜单用 `Placement`、`OnClick`。把 [画布](../internal/desktopui/session_input.go) 的 `HandleInput` 拆为 `OnPointer`、`OnPointerMove`、`OnScroll`、`OnKey` 和 `OnKeyUp`，再适配到 [会话队列](../cmd/opengv/session_input.go)。`ObserveInput` 不消费事件；焦点元素可先于窗口快捷键处理按键，勿将本地快捷键的重复和抬键转发给远端。

## 切换生产前的验收门槛

- **构建**：对目标版本重跑审计，同步根模块和桥模块的 MyGo 版本及校验和，保留 `opengvbridge` 的本地替换。Windows 10/11 x64（CGO + MinGW）普通构建与补丁构建都须通过；逐项处理 TODO，跑 `mygo vet` 和 [CI](../.github/workflows/ci.yml)。
- **渲染**：在两版的临时 overlay 下复验 D3D11 呈现补丁、UI 包编译及桥测试。`TestPoolSharedSurfaceLifetime` 在 overlay 下模拟回调，`TestRetainedVideoLayer` 用内存图像。仍须真机核验常规与 uncapped Present、遮挡恢复、共享句柄寿命及失败回落 NV12。提交、绘制、呈现分别计数，不等于屏幕刷新率。
- **窗口**：迁移 `Tester`（`ClickAt(ui.Point)`、`MoveTo`、`Resize`），检查 `Untracked()`、`StaticEffects()` 为空。验证静帧能更新浮层、动帧不重建控件、浮层收起无残影。另验冷启动、托盘唤回、多窗口关闭、定时器取消及迟到回调。
- **输入与权限**：[完整桌面](smart-desktop-input.md) 用物理键、远端 IME；核对 DPI 与黑边映射，相对移动只取 Raw Input，首次捕获不透传点击。Shift+Esc、失焦、最小化、开菜单、切屏或断线须释放捕获和按键。[独立窗口](independent-window-remote.md) 另行授权，本地 IME 接 `TextInputClient`，只发确认文字；仅观看不发输入，受限协助不开放工具。
- **平台与回退**：Windows 原生桥不进入共享核心。回归 Linux 服务端构建、Android 与 Web 查看端；任一门槛未过，沿用稳定版及配套补丁。

## 离线复现（仓库根目录，pwsh 7）

确认 `mygo version` 为 `1.0.0-beta.13`，Go 依赖已缓存。历史审计时因缺少完整 CLI 所需的 `rpm`、`circl` 指定版本，曾单独编译上游原版 `cmd/mygo/migrate_ui.go` 与 `internal/uimigrate`，仅另接命令入口。只改临时副本 `$d`；末步预期编译失败，查看 `$e` 后可丢弃副本。

```powershell
$ErrorActionPreference='Stop'
$env:GOWORK='off'; $env:GOPROXY='off'; $env:CGO_ENABLED='1'
$b = (Resolve-Path ../mygo-beta13-check).Path
$d = (New-Item -Type Directory -Path "../ogv-audit-$([guid]::NewGuid())").FullName
$dirs = 'cmd/opengv','internal/desktopui','internal/shortcut','internal/power','internal/proto','internal/wake'
$files = $dirs | ForEach-Object { "$_/*.go" }
git -c core.autocrlf=false archive -o "$d/src.tar" 4f591bc9 -- go.mod go.sum internal/mygobridge $files
tar -xf "$d/src.tar" -C $d
if ($LASTEXITCODE -or !$d -or !(Test-Path "$d/go.mod")) { throw '未生成副本' }
mygo migrate-ui $d | Select-Object -Last 1
mygo migrate-ui -write $d | Select-Object -Last 1
$r = mygo migrate-ui $d
$r[-1]; ($r -match '\.go:\d+: ' -replace ':\d+: .*','' | Sort-Object -Unique).Count
mygo migrate-ui "$d/internal/mygobridge"
go -C $d mod edit '-require=github.com/egoist/mygo@v1.0.0-beta.13' "-replace=github.com/egoist/mygo=$b"
$e = go -C $d test -c -mod=mod '-gcflags=opengv/internal/desktopui=-e' ./internal/desktopui 2>&1
($e -match '\.go:\d+:\d+: ').Count
```
