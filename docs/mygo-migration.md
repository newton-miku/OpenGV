# OpenGV 桌面端迁移至 MyGo 1.0

**生产先保留 v0.11.1。** v1.0.0-beta.13 的 `ui.View` 在挂载时构建视图，不再逐帧执行。只改 API 可能让画面、权限和输入状态停在初值。只读查看器与 `mygo_retained` 桥接测试均不替代完整客户端验收。

## 目前能用什么

- **主客户端，v0.11.1。** [视频构建脚本](../tools/build-video.ps1)只在临时副本上增加绘制通知和视频画布的指针处理。首帧、切屏、尺寸或状态变化会完整更新；后续纯画面帧通过同一个图像源请求重绘，尽量不重新构造标题栏、菜单和实时统计。控件更新与视频同时到达时优先保留控件更新。普通构建无该扩展时自动走 `Window.Update`。
- **画面与指针分层。** 没有按钮按下、也未跨入菜单或读数区域的鼠标移动不必重建整棵视图。多个按钮同时拖动时，画布保留捕获直至最后一个按钮松开；失焦或取消则一起释放。只对视频画布启用，普通按钮保持 MyGo 原语义。独立应用窗口收到相同尺寸的新图时也只请求重绘。参见[指针与连续出图回归](../internal/desktopui/session_motion_test.go)。
- **独立预览，v1.0.0-beta.13。** [ogv-watch](../cmd/ogv-watch/) 的图像源只保留最新帧，刷新图像不需要反复挂载视图。统计由信号独立更新，和主客户端共用[读数布局](../internal/streamhud/layout.go)。两套查看器复用分片重组、帧序检查和统计格式，主模块不引入 beta 的 UI API。
- **使用范围。** 无参数启动是本地合成画面，不采集桌面。单击画面或按 H 切换统计；F11 切换全屏，Esc 退出全屏；空格暂停或恢复本地演示，最小化时停止生成演示帧。实验性局域网观看仅供可信网络，**传输未加密**。调用方必须显式传入 `--connect-session <局域网 IP[:端口]> --view-only`，并在 5 秒内写完、关闭标准输入管道（精确字节，无换行）。不从命令行读取访问密码，不接受公网地址、主机名、控制握手或账号交接。没有远程输入、文件传输、音频播放和多屏切换；不要把它替换成主客户端的默认程序。

### 构建与回环（Windows x64、Go、MinGW、PowerShell 7）

在仓库根目录执行。两个构建均会先跑相应的临时 overlay 测试，不修改本机 Go 模块缓存里的源码。

```powershell
./tools/build-video.ps1 -Output dist/OpenGV.exe
# 可选：取消下面两条环境变量命令的注释，随构建导出合成测试图（路径须不存在）
# $env:OGV_RETAINED_SNAPSHOT = Join-Path $env:TEMP "OpenGV-watch-$([guid]::NewGuid()).png"
./tools/build-video.ps1 -RetainedViewer -Output dist/ogv-watch.exe
# Remove-Item Env:OGV_RETAINED_SNAPSHOT
```

在可交互桌面上，用合成帧和仅监听本机的测试端点验证查看器。设置 `OGV_TEST_SHARED=1` 可要求 D3D11 共享纹理和 DXGI 呈现；另起终端设置 `OGV_DISABLE_SHARED_VIDEO=1` 可验证 NV12 回退。不要同时设置这两个互斥条件。

```powershell
$env:OGV_MYGO_TEST_CLIENT = (Resolve-Path dist/OpenGV.exe).Path
$env:OGV_RETAINED_TEST_CLIENT = (Resolve-Path dist/ogv-watch.exe).Path
go test -count=1 -v ./cmd/opengv -run '^TestMyGo(Video|RetainedWatch)Loopback$'
```

### 静止画面补帧与双会话故障隔离

**静止画面补帧。** 主客户端和 `ogv-watch` 共用 [IdleRefresh](../internal/desktopcore/video.go)，每 500 ms 检查一次。首帧未出、恢复时解码仍无输出或共享纹理回退时可请求关键帧；已有画面但末帧缺片时，先等一个完整周期让迟到分片补齐。每次停滞最多重试 3 次，解码出图后重置。局域网仅观看可请求，单向 `videoOnly` 不发控制包。

接收器和主客户端的内存测试已通过；上面的 `-RetainedViewer` 构建另含 [TestWatchRefreshOnStillDesktop](../cmd/ogv-watch/watch_windows_test.go)。

```powershell
go test -mod=readonly -race -count=1 -v -run '^Test(IdleRefreshIncompleteTail|IdleRefreshBudgetWithoutOutput|SessionDecoderStillPictureRefresh)$' ./internal/desktopcore ./cmd/opengv
```

**双会话故障隔离。** [Windows 回环测试](../cmd/opengv/session_isolation_windows_test.go)在 `-race -count=3` 下通过。两个控制端子进程共用临时 profile，分别接收合成视频。强退一个并确认其登记已清除后，另一个在原连接上至少再上报两次健康统计（`FPSx10` 和 `RecvKbps` 均大于 0）。此时仍不能切换到被控角色，正常断开剩余会话后才可获取该角色。

在可交互桌面复用上面的主客户端；未设置变量时测试会跳过。这些结果不覆盖真实游戏和网络、其他平台或完整 UI 迁移。

```powershell
$env:OGV_ISOLATION_TEST_CLIENT = (Resolve-Path dist/OpenGV.exe).Path
go test -race -count=3 -v -run '^TestMyGoSessionIsolationLoopback$' ./cmd/opengv
```

## 机械迁移实测

OpenGV `4f591bc9`，Windows/amd64，Go 1.27.4，MyGo `a6b14439` → `fbcf77d0`。下方脚本按 HEAD 原始字节导出客户端及 UI 编译依赖：根模块扫描 297 个 Go 文件（109 个直接导入 `mygo/ui`），嵌套模块 `internal/mygobridge` 的 3 个文件另扫，无改写或 TODO。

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
- **渲染**：[build-video.ps1](../tools/build-video.ps1) 的 D3D11 呈现补丁在两版均可应用；临时 overlay 下 D3D11、UI 包编译及桥测试通过。`TestPoolSharedSurfaceLifetime` 模拟回调，`TestRetainedVideoLayer` 用内存图像。仍须真机核验常规与 uncapped Present、遮挡恢复、共享句柄寿命及失败回落 NV12。提交、绘制、呈现分别计数，不等于屏幕刷新率。
- **窗口**：迁移 `Tester`（`ClickAt(ui.Point)`、`MoveTo`、`Resize`），检查 `Untracked()`、`StaticEffects()` 为空。验证静帧能更新浮层、动帧不重建控件、浮层收起无残影。另验冷启动、托盘唤回、多窗口关闭、定时器取消及迟到回调。
- **输入与权限**：[完整桌面](smart-desktop-input.md) 用物理键、远端 IME；核对 DPI 与黑边映射，相对移动只取 Raw Input，首次捕获不透传点击。Shift+Esc、失焦、最小化、开菜单、切屏或断线须释放捕获和按键。[独立窗口](independent-window-remote.md) 另行授权，本地 IME 接 `TextInputClient`，只发确认文字；仅观看不发输入，受限协助不开放工具。
- **平台与回退**：Windows 原生桥不进入共享核心。回归 Linux 服务端构建、Android 与 Web 查看端；任一门槛未过，沿用稳定版及配套补丁。

## 离线复现（仓库根目录，pwsh 7）

确认 `mygo version` 为 `1.0.0-beta.13`，Go 依赖已缓存。本机缺少完整 CLI 所需的 `rpm`、`circl` 指定版本，本次单独编译上游原版 `cmd/mygo/migrate_ui.go` 与 `internal/uimigrate`，仅另接命令入口。只改临时副本 `$d`；末步预期编译失败，查看 `$e` 后可丢弃副本。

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
