<div align="center">
  <img src="cmd/opengv/opengv-preview.png" width="96" height="96" alt="OpenGV 标志" />
  <h1>OpenGV</h1>
  <p>从 Windows、Android 或浏览器连接 Windows 桌面。支持局域网直连和自建服务。</p>
  <p>
    <a href="docs/hosted-web-quickstart.md">自建部署指南</a> ·
    <a href="docs/desktop-oneclick-share.md">分享与连接</a> ·
    <a href="../../releases">下载</a> ·
    <a href="README.md">English</a>
  </p>
</div>

<div align="center">

[![Platform](https://img.shields.io/badge/被控端-Windows%2010%2F11%20x64-blue?style=flat)](#下载)
[![Viewer](https://img.shields.io/badge/协助端-WebRTC%20%2B%20Android-2ea44f?style=flat)](#下载)
[![Language](https://img.shields.io/badge/语言-Go-00ADD8?style=flat)](go.mod)
[![License](https://img.shields.io/badge/许可证-MIT-blue?style=flat)](#许可证)

</div>

---

## 简介

OpenGV 通过一次性邀请链接或九位设备 ID，将 Windows 桌面与浏览器协助端连接起来。
被控端使用 Win32、DXGI、Media Foundation 和 WASAPI 进行画面采集、编码和音频处理。
浏览器端无需安装。手机长期使用可选择 [Android 主控预览版](mobile/android-compose/README.md)。
可选账户服务器负责设备 ID、身份认证和密码找回，全部组件均可自行部署。

---

## 选择连接方式

| 需求 | 入口 | 操作说明 |
|---|---|---|
| 临时协助 | [浏览器](docs/hosted-web-quickstart.md) | 打开邀请链接，确认画面后再开启操作。点侧边「释放键鼠」可交还控制。 |
| 远程办公 | [Windows 桌面](docs/independent-window-remote.md) | 局域网协助和公网控制均可单独申请独立窗口；完整桌面默认使用远端输入法。 |
| 手机控制电脑 | [Android 10+ ARM64](mobile/android-compose/README.md) | 支持同账号与局域网、手势、实体键鼠和按游戏切换触屏布局。 |
| Mac、iPhone、iPad、鸿蒙 | [原生移植进度](mobile/native/README.md) | 当前可先尝试兼容 WebRTC 的浏览器。原生应用尚未发布，不能作为被控端。 |

浏览器不支持全屏或拒绝全屏时，可在会话工具里选择「铺满窗口」。这不会隐藏浏览器自身的地址栏。画质取决于双方编解码能力和网络；网页端检测 1080p60 能力不代表会话达到该帧率。

## 功能

| 功能 | 说明 |
|------|------|
| **浏览器协助端** | 被控端分享一次性邀请链接，协助者在浏览器中即可加入，无需安装 |
| **设备 ID** | 账户服务分配九位设备号。桌面端先输入伙伴 ID，再在独立窗口选择输入验证码或请求对方同意。 |
| **访客接收** | 被控端无需账号。关闭接收时已分配的号码仍灰显，但不能凭此号码连接或分享验证码；接收时的八位字母数字临时码不区分大小写，每 10 分钟轮换。 |
| **局域网模式** | 局域网直连，使用临时验证码，无需账号或联网 |
| **高质量视频** | Windows 桌面可选最高 4K 240 fps / 200 Mbps 目标，实际受设备、链路和刷新率限制。公网以最高 1080p、H.264 起播，兼容控制会话可协商 HEVC 或 AV1，不兼容时回退到 H.264；浏览器最高 1080p60。 |
| **桌面键盘设置** | 在「设置 → 键盘」自定义全屏、下一个显示器、标题栏和断开四组快捷键。保存后的快捷键与本地按键提示设置对新会话生效。 |
| **文件传输** | 双向文件传输，配备独立传输窗口 |
| **剪贴板同步** | 仅完整控制会话双向同步新复制的文字；Windows 授权后默认开启，Android 每次手动开启。仅观看和受限协助不可用。[同步范围与上限](docs/video-traffic.md#剪贴板和会话流量) |
| **桌面控制中心** | 传输分辨率可手选，也可按窗口自动适配，弱网降档、稳定后恢复。画质、本机缩放和鼠标模式在标题栏单独调节。点信号图标查看延迟趋势、帧率、实时码率和本次接收的视频量；可选的半透明读数会避开指针，优先利用画面黑边。 |
| **紧凑邀请链接** | 可选短链格式（46 字符片段），兼容经典格式 |
| **投屏预览** | 局域网只读屏幕镜像，不传递键鼠操作 |
| **浏览器按 ID 连接** | 浏览器输入设备 ID 即可发起邀请，无需安装任何客户端 |
| **桌面协议集成** | Windows 注册表集成 `opengv://open`，可从浏览器唤起已运行的实例 |
| **完全自建** | 账户服务器、信令服务器和网页端均可独立自建 |

**当前源码**：扫码登录、撤销设备登录和共享设备摘要需升级[账号服务](docs/unified-server.md)及客户端。独立窗口、远程终端和[传输分辨率](docs/windows-stream-quality.md)需两端 Windows 客户端均支持。本次新增功能尚待[异地双机验证](docs/p2p-roadmap.md)，包括直连和 TURN 中继。

---

## 下载

Windows x64 桌面端请从 [Releases](../../releases) 下载。发布页提供 SHA256SUMS.txt，可用 PowerShell 的 `Get-FileHash .\OpenGV.exe -Algorithm SHA256` 对照对应文件。校验和不能代替发布者签名；如遇未知发布者或 SmartScreen 提示，请先核实来源和签名，不要关闭系统保护。

从 **v0.4.6-beta2** 起，官方 Windows 客户端支持[软件内更新](docs/software-updates.md)。右上角 **主菜单 → 检查更新** 可查看进度和立即重启。默认在空闲时自动检查和下载，正常退出时安装，关闭到托盘会继续运行。可在 **设置 → 常规 → 自动更新** 关闭。旧版需先手动升级一次。

**窗口关闭与升级：** 托盘图标注册成功时，点 × 会将主窗口收到托盘。如果 Windows 未确认注册，窗口会改为最小化到任务栏。再次打开程序会唤醒原来的实例，不会切换版本。升级前请先结束远程会话，再点「主菜单 → 退出 OpenGV」，也可以右键托盘图标选择「退出」。

自建浏览器协助端和账户服务器请参阅 [docs/hosted-web-quickstart.md](docs/hosted-web-quickstart.md)。

| 组件 | 平台 | 说明 |
|------|------|------|
| `OpenGV.exe` | Windows 10/11 x64 | 桌面被控端 + 控制端 |
| Android 主控 | Android 10+ ARM64 | 预览版，见 [构建说明](mobile/android-compose/README.md)，不是手机被控端 |
| 浏览器协助端 | 支持 WebRTC 和 H.264 的浏览器 | 无需安装，打开邀请链接即可 |
| `opengv-server` | Linux (amd64 / arm64) | 统一服务端（推荐） |
| `ogv-accountd` | Linux (amd64) | 账号、设备 ID、密码找回 |
| `ogv-invitesignal` | Linux (amd64) | WebSocket 信令服务器 |

---

## 编译

**Windows 串流** · [自动省流与实测](docs/video-traffic.md) · [画质与呈现统计](docs/uhd-quality.md) · [MyGo 界面与原生视频](docs/mygo-migration.md) · [与 uulan 的技术对照](docs/uulan-comparison.md)

Windows 主客户端和可选的局域网只读查看器统一使用 MyGo `v1.0.0-beta.14`，仅用于界面。每个视频窗口都有独立的 [D3D11 渲染器和 DXGI 交换链](internal/nativevideo/)，DirectComposition 将视频放在透明界面下方。共享纹理路径用 GPU 端 `CopyResource` 保留重绘所需的画面，无需 CPU 回读。硬解回退到 NV12 时，像素需先读回系统内存再上传。

普通构建已包含 DXGI 呈现统计。[UI 与渲染停顿测试](docs/uhd-quality.md#ui-与渲染停顿测试)统计 DXGI 接受的新画面数，物理显示器的扫描输出需要另测。

**Windows 联网测试版**：在仓库根目录运行 `go run ./tools/windows-preview`。设置 `OGV_ACCOUNT_URL`（HTTPS 源），可同时设置 `OGV_VIEWER_BASE`（HTTPS）和 `OGV_HOST_SIGNAL`（WSS，路径为 `/v1/host`）。也可以通过 `-config` 显式指定仓库外的 UTF-8 JSON 文件，文件模式不会混用环境变量：

```powershell
go run ./tools/windows-preview -config "$env:LOCALAPPDATA\OpenGV-Build\windows-preview.json"
```

```json
{"accountURL":"https://accounts.example.org","viewerBase":"https://viewer.example.org/","hostSignal":"wss://signal.example.org/v1/host"}
```

工具使用客户端自身的校验规则读取公开配置，经验证后才替换 `dist/OpenGV-local-windows-amd64.exe`。构建失败时请勿误用上次产物。仅写入允许公开的服务地址，不要填写密码或令牌。测试版不自动注册桌面协议；EXE 旁已有的 `opengv-webinvite.json` 优先于内置网页邀请配置。旧版 Android 客户端也使用编译环境中的 `OGV_ACCOUNT_URL` 作为登录页建议地址，未配置时留空。

Windows 构建需要 Windows 10/11 x64、Go 1.27.3+、MinGW-w64 GCC/G++ 并启用 cgo。PowerShell 7 命令见[构建与测试](docs/mygo-migration.md#构建与测试)。

```bash
# 桌面端（内嵌账户服务器地址）
OGV_PUBLIC_STRIP=1 OGV_ACCOUNT_URL=https://your-account-server.example.com \
  bash tools/build_public_preview.sh

# 单独编译各组件
go build -o bin/OpenGV.exe        ./cmd/opengv
go build -tags mygo_retained -o bin/OpenGV-watch.exe ./cmd/ogv-watch  # 只读查看器，仅支持 Windows
go build -o bin/ogv-host.exe      ./cmd/ogv-host
go build -o bin/ogv-accountd.exe  ./cmd/ogv-accountd

# 通用静态网页包（未配置部署地址）
python tools/build-hosted-invite.py --viewer-out dist/viewer

# 可选：EdgeOne 包。以下仅为示例，实际值从环境或 CI 注入
OGV_ACCOUNT_URL=https://account.example.org OGV_WEB_SIGNAL_HOST=signal.example.org python tools/build-web-zip.py

# 单独构建 Linux 信令服务
python tools/build-hosted-invite.py --signal linux-amd64
```

在 Windows 上分别运行默认测试和带构建标签的只读查看器测试。

```bash
go test ./...
go test -tags mygo_retained ./cmd/ogv-watch
```

---

## 快速上手

**局域网远程协助（无需账号）**

1. 在被控端运行 `OpenGV.exe`。
2. 在 **设置 → 安全** 中开启局域网接收，将显示的地址和验证码告知协助者。
3. 协助者在自己的 `OpenGV.exe` → 输入地址和验证码 → **连接**。

**完整桌面 · 智能鼠标（Windows）**

两端更新后，单击画面即可操作，无需切换输入法或调鼠标参数。键盘发送物理按键，由**远端输入法**处理文字。默认「智能」使用桌面指针；检测到远端游戏隐藏并锁定指针或将其拉回中心时，自动切换为相对移动。暂停菜单重新显示系统指针后，自动恢复点击定位。

**Shift + Esc** 临时释放鼠标，单击画面重新进入；单独按 Esc 仍发给远端。旧版被控端或识别不准时，可在 **远控选项 → 高级设置 → 交互** 选择「桌面」或「游戏」。[识别条件、兼容性与测试方法](docs/smart-desktop-input.md)

**独立窗口远程（Windows）**

在局域网协助、同账号或设备 ID 桌面控制中，点击 **独立窗口**。被控端选择 **本次允许** 后，对方可访问本次连接中的所有可共享窗口。按标题搜索并打开最多三个应用窗口。每个窗口都可以通过任务栏、Alt+Tab 切换，没有额外的常驻标题栏。将鼠标移到顶部中央即可拖动本地窗口或切回桌面。拖边默认会尝试调整远端应用尺寸，可在浮动条的齿轮菜单里关闭。

左键单击应用中的输入框，就能用**本机输入法**选词。拼音和候选词留在本机，确认后的文字才发到远端。需要按键映射或使用远端输入法时，移到窗口顶部中央，打开齿轮菜单，取消「使用本机输入法」。切换应用或还原后，重新单击画面再输入。旧版被控端自动沿用物理键盘模式。

有多个显示器时，用桌面顶部标签切换。全屏或隐藏标题栏后，将指针停在顶部中央约 0.4 秒即可临时唤回；游戏锁鼠时先按 Shift+Esc。**完整桌面仍在共享**，独立窗口不是只分享一个应用的隐私模式。[界面、用法与限制](docs/independent-window-remote.md)

**远程终端（Windows）**

公网控制中打开 **控制中心 → 工具 → 远程终端**。需两端支持，即使同账号免密也须被控端单独同意。最多同时运行四个 PowerShell 会话，权限与被控端 OpenGV 相同。关闭窗口不会结束终端，请在管理器中结束或断开桌面连接。受限局域网协助和仅观看不可用。

**浏览器协助（分享链接）**

1. 未内置网页邀请配置时，将 `opengv-webinvite.json` 放在 `OpenGV.exe` 旁（参考 [deploy/opengv-webinvite.example.json](deploy/opengv-webinvite.example.json)）。
2. 点击桌面端中的 **复制并分享**。
3. 将复制的消息私下发给协助者，对方在浏览器中打开链接即可。
4. 协助者申请接入，你在桌面端同意或拒绝。

**按设备 ID 连接**

1. 被控端开启接收，分享 **开始协助** 面板上的九位设备 ID。访客接收无需注册账号。
2. **Windows**：协助方登录，输入设备 ID 后，使用验证码或请求对方确认。
3. **浏览器**：配置了网页按 ID 连接时，输入 ID 可领取仍有效的一次性邀请。无需桌面验证码，但须被控端确认。

**账号与设备**

- [扫码登录](docs/qr-login.md)默认关闭。服务端启用 `--enable-qr-login` 后，用已登录同一服务的 Android 端扫码，核对并确认电脑，再在电脑上输入手机显示的六位确认码。也可继续用密码登录。
- Windows 和 Android 都可以让同账号的其他设备退出登录。核对设备 ID 再确认，撤销其登录和相关桌面授权，不删文件。离线设备重新联网后需再次登录。
- [同账号设备信息共享](docs/simple-experience.md)按设备默认关闭，摘要不含 MAC、UUID 和 IP，不授予远控权限。另有独立的管理员上报：Windows 登录、恢复登录或开启访客接收成功后会上报硬件资料，含一个网卡 MAC 和 OpenGV 生成的 UUID。

---

## 自建部署

推荐使用[统一 Linux 服务端](docs/unified-server.md)：一个进程运行账号、可选邀请信令和限速 UDP TURN。以下分体部署方式仍然兼容。

在 Linux VPS 上部署账户服务器和信令服务器，将浏览器协助端上传至任意静态托管服务或 CDN。

```bash
# 账户服务器
ogv-accountd serve \
  --data-dir /var/lib/opengv/account \
  --listen 127.0.0.1:18443 \
  --admin-user admin \
  --admin-password-file /etc/opengv/admin-password \
  --allow-registration

# 信令服务器
ogv-invitesignal \
  -listen 127.0.0.1:8943 \
  -signal-host your-domain.example.com \
  -viewer-origin https://your-web-viewer.example.com
```

nginx、coturn、systemd 及 EdgeOne CDN 的示例配置见 [`deploy/`](deploy/) 目录。
完整部署指南：[docs/hosted-web-quickstart.md](docs/hosted-web-quickstart.md)。

---

## 文档

| 文档 | 说明 |
|------|------|
| [简单上手](docs/simple-experience.md) | 面向普通用户的初次使用指南 |
| [桌面分享](docs/desktop-oneclick-share.md) | 一键分享邀请链接、按设备 ID 连接、显式粘贴协助信息 |
| [网页端快速入门](docs/hosted-web-quickstart.md) | 自建浏览器协助端、账户服务器和信令服务器 |
| [邀请协议规范](docs/hosted-invite-wire.md) | 信令与邀请格式规范 |
| [投屏快速入门](docs/cast-quickstart.md) | 局域网只读投屏 |
| [项目结构](docs/project-structure.md) | 包结构与架构说明 |
| [公网传输](docs/p2p-roadmap.md) | 直连实现说明与实测证据 |
| [网页控制器](docs/web-controller.md) | 基于网页的控制端配置 |

---

## 许可证

MIT
