# OpenGV Web 主控：局域网协助快速上手

这是**主控端**：在浏览器里观看、操作运行 OpenGV 桌面端的 Windows 电脑。浏览器不采集自己的桌面。程序只在两种协议之间转发；不启动被控服务，不替用户接受协助，也不修改被控电脑上的 OpenGV 程序。

## 第一次连接（推荐）

1. **被控电脑（Windows）**：新版 OpenGV 桌面端在「设置 → 安全」开启局域网协助，将该模式显示的**连接地址**和**临时验证码**私下给协助者。保留本机确认窗口。不要把首页「复制并分享」生成的网页链接填入此网关；它属于另一种协助方式。
2. **主控电脑**：运行与你系统/CPU 对应的 `ogv-webcontroller`。Windows x64 可双击 `ogv-webcontroller-windows-amd64.exe`；Linux x64 解压后运行 `chmod +x ogv-webcontroller-linux-amd64 && ./ogv-webcontroller-linux-amd64`。macOS 选择 `darwin-arm64`（Apple Silicon）或 `darwin-amd64`（Intel）。保留进程窗口。
3. 程序默认打开**本机浏览器**。如果没有打开，将终端 `OPEN_URL=` 后的**完整地址**粘到新版 Chrome 或 Edge。链接包含仅在网关进程存活时有效的启动凭据；浏览器读入后从地址栏清除，刷新时请重新打开原链接。不要把此链接或验证码放进日志、截图、公开聊天。
4. 在页面填对方显示的 IPv4 地址及端口、临时验证码，点「请求连接」。先看到等待对方同意；**被控电脑**核对请求后点击「同意协助」，浏览器才会收到视频。密码错误或对方未同意时没有画面。
5. 出现真实画面后，默认**仅观看**。需要操作时点「开启键鼠」，在画面内移动/点击/滚动或使用普通键盘；`Shift+Esc` 退出控制。焦点离开画布会释放已按下的键鼠；隐藏标签页或切到其他窗口会退出控制，回来后需再次开启。在页面点「断开」，或让对方在 OpenGV 桌面端结束本次协助。关闭网关可结束所有连接并使旧启动链接失效。

### 全屏和帧率

画面就绪后，可点「全屏观看」让画布占满浏览器。进入全屏会停用键鼠，按 Esc 或单击画面返回窗口，**不会自动恢复控制**。切出页面、失去焦点或画面长时间没有更新时，请先确认视频恢复，再手动开启键鼠。此处的全屏功能与桌面端的游戏鼠标捕获无关。

「实测帧率」按画布成功绘制的次数和实际经过时间计算，与协商的目标帧率分开。无新画面达 5 秒时不再沿用上一段帧率；这不是显示器的扫描频率。

## 三段链路与适用网络

`浏览器（WebCodecs，H.264 → canvas） ← WebSocket → Go 网关 ← OpenGV TCP 控制 + UDP 视频 → OpenGV 桌面被控端（Windows）`。浏览器本身不连原生 UDP；原生主控程序不必装在协助者那台电脑。网关没有转码，网页和静态资源全在程序内，没有 CDN。

- 默认网关仅监听 `127.0.0.1` 的随机端口。被控地址是**本网卡直连子网的私有 IPv4**（或 `127.0.0.1` 测试），省略端口时用 `47000`，优先使用实际显示的端口。没有账号发现、自动搜索、远程站点或中转。
- 本版强制临时口令 + 被控端逐次明确同意，并检查会话媒体绑定；密码自动通过的旧宿主、免密配置和不支持绑定的宿主均不会建会话。一个网关同时允许一个连接。
- 原生局域网协议**没有端到端加密**。媒体绑定防止错配，不是加密。只在可信局域网使用；浏览器侧的 HTTPS 也不为网关至原生宿主这一段加密。
- 本版只转发第一块协商显示屏的 H.264 视频和手动开启的基本键鼠；识别 H.264 关键帧，丢片后请求新的关键帧。**不播放声音、不切屏，无剪贴板、文件传输、远端命令或无人值守模式。**宿主协议要求登记两个 UDP 媒体端口，即使网页不播放音频。

## 可选：另一台设备仅用浏览器访问

将网关运行在可信局域网中，**显式固定被控地址**；选择网关真实的私网接口和固定端口，给浏览器配置已信任且名称匹配的 HTTPS 证书。例如（请替换示例地址和路径）：

```text
ogv-webcontroller-windows-amd64.exe -listen 192.168.1.10:8443 -host 192.168.1.20:47000 -origin https://assist.example:8443 -tls-cert cert-chain.pem -tls-key key.pem -no-open
```

`assist.example` 必须在客户端解析到所选网关地址，证书包含此 DNS 名或实际使用的地址。请使用正常受信任证书；浏览器不需要为本地默认模式安装证书。LAN 网关仅接受所选私网接口同子网的客户端；用完整 HTTPS 启动链接打开，裸 IP 的普通 HTTP 页面不支持。浏览器仍需支持 WebCodecs 与 H.264，手机浏览器和触控体验另作实机验收。不要开放公网转发。

## 排查与复现

| 现象 | 先检查 |
| --- | --- |
| 页面报启动链接无效 | 重新复制该进程打印的完整链接；进程退出后需重新启动。 |
| 连接后等待许可 | 让被控端在 OpenGV 中开启局域网协助并在本轮窗口确认；检查地址和临时码来自同一次开启。 |
| 浏览器没有可用视频解码器 | 用支持 WebCodecs H.264 的桌面 Chrome/Edge；另一台设备打开页面时应为受信任的 HTTPS。 |
| 同意后仍无首帧或视频中断 | 核对被控电脑有活动显示屏、宿主能采集和编码、两台设备能互达宿主显示的控制端口及协商的 UDP 媒体端口。勿用全面关闭防火墙代替按应用放行。 |
| 能看但没有键鼠 | 首帧出现后，点击「开启键鼠」；黑边不属于远端桌面。回到页面后，若控制已退出请再次开启；控制已开启时，请先让画布获得焦点。个别系统快捷键仍由本地浏览器/操作系统保留。 |

### 从源码测试与打包

在仓库根目录执行。打包需要 Go 1.27.3+、已缓存的 Go 依赖和 Python 3（仅标准库）；网页测试使用 Node.js 24。

```powershell
go test -mod=readonly -buildvcs=false ./cmd/ogv-webcontroller ./internal/webnative ./internal/webinput
node --test cmd/ogv-webcontroller/web.test.mjs
python tools/build-webcontroller.py --bundle
python tools/build-webcontroller.py --verify
```

可选浏览器测试使用独立的无头 Chrome 或 Edge，模拟网关和解码器，不连接被控电脑：

```powershell
$env:OGV_TEST_GATEWAY_BROWSER='1'
node --test cmd/ogv-webcontroller/web.browser.test.mjs
```

`--bundle` 离线交叉编译并验包，默认新建 `dist/webcontroller-042/`，不覆盖已有目录。再次打包时给两条 Python 命令都加上同一个 `--out 新目录`。输出为：

- `OpenGV-WebController-0.4.2.zip`：Windows、Linux、macOS（darwin）各含 amd64 和 arm64 两个主控程序，另附 `docs/web-controller.md`、`docs/webcontroller-notices.txt` 和 `SHA256SUMS-binaries.txt`。
- `SHA256SUMS-webcontroller.txt`：整个 ZIP 的 SHA-256。

`--verify` 只读复核 ZIP 和六个程序的 SHA-256、包内文件清单及各程序的文件格式和 CPU 架构，不启动程序，也不代表六个平台均已实机测试。
