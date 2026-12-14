# OpenGV：把网页放在自己的 CDN，由被控电脑邀请浏览器

网页是**主控端**。协助者只需浏览器，不运行本地网关、不安装插件，也不输入被控电脑的 IP。被控者在 Windows 上使用 OpenGV 桌面端创建并发出一次性邀请；仅打开链接不会开始采集或接受键鼠。公网部署需要两个独立入口：**HTTPS 静态站点**和**WSS 会合服务**。不同网络直连失败时还需要 TURN。

## 构建静态站点

只构建无部署地址的静态包：在仓库根目录执行 `python tools/build-hosted-invite.py --viewer-out dist/viewer`。文件在 `dist/viewer/opengv-hosted-viewer.zip`。

如需 EdgeOne 成品，在构建环境中指定 `OGV_ACCOUNT_URL`（HTTPS 源）和至少一个信令主机名：`OGV_WEB_SIGNAL_HOST`（backend）或 `OGV_WEB_CDN_SIGNAL_HOST`（free-cdn）。主机名使用小写 DNS 名，不带协议、端口或路径。执行 `python tools/build-web-zip.py`，只会为已配置的变体生成 `dist/edgeone/OpenGV-web-<变体>.zip`。同时配置两个变体时请按名称选包，不要混合解压。

构建脚本从 [响应头模板](../deploy/hosted-invite/edgeone.example.json) 和网页源码生成两层一致的连接策略。构建后服务地址对网页用户可见，不要将访问令牌、TURN 密钥或私人配置放入静态包。部署前检查配置和响应头；测试可运行 `python tools/test_hosted_viewer_assets.py`。

手机横屏可用侧边工具切换全屏。浏览器不支持或拒绝全屏时，点「铺满窗口」；「还原窗口」回到原布局。远程输入激活时先点「释放键鼠」，再退出铺满。旋转设备会释放输入，需重新确认开启。

## 分给谁

| 发布包 | 给谁 | 内容与放置位置 |
|---|---|---|
| `opengv-hosted-viewer.zip` | 网站 / CDN 运维 | 根目录是完整静态站点。完整解压到同一 HTTPS 目录，例如 `https://cdn.example.org/assist/`；无需 Node、数据库或后端模板。 |
| `opengv-invitesignal-servers.zip` | 服务运维 | Windows x64、Linux x64 / ARM64 的独立会合服务，与反代、静态站点、systemd 和被控端配置样例；不是网页下载器，也不运送桌面数据。 |
| `opengv-hosted-windows-host.zip` | Windows x64 被控者 | OpenGV 桌面被控端预览版、配置示例、说明和第三方许可。解压到单独目录，不覆盖已安装的版本；先退出正在运行的 OpenGV，再启动预览版。 |

归档旁的 `SHA256SUMS.txt` 校验原始下载；Linux 可在分发目录运行 `sha256sum -c SHA256SUMS.txt`（校验全清单需所有列出的文件在场）。部署修改公开配置后该文件自然与原始归档不同。旧 `ogv-webcontroller` 是另一种局域网工具，既不是本方案的网页，也不是这个信令服务。

## 从旧站点升级邀请网页

整包上传 HTML、样式、启动脚本、会话与输入模块、设备 ID 加密模块，以及 `desktop-launch.mjs`、`video-quality.mjs` 和 `config.json`。不要只替换首页。有效邀请先显示加入卡片；打开不含邀请的首页，可手动输入设备 ID。看到第一个真实视频帧后才显示悬浮会话工具，键鼠仍须另行启用。

分两步升级：先把完整新网页放到新的发布目录，保留本站公开 `config.json` 的 WSS 地址及可选设备 ID API，一次切换并刷新 CDN 缓存。用仍在有效期内的旧格式邀请验收。等现有协助结束后再换新版信令；确认所有使用此信令的网页都支持短链接后，才加 `-compact-invites`。开关默认关闭：旧被控端仍发长链接，新被控端遇到旧信令或未开启开关也自动回退。若回滚网页，先关闭开关并等待已发短链接过期。

只打 CDN 包的维护者可在项目根目录运行 `python tools/build-hosted-invite.py --viewer-out dist/cdn-only`。仅使用 Python 标准库，输出静态 ZIP 和单包校验和，不需要 Go、Node 或 Windows 构建环境。

## 配置三个端点

以下域名仅为占位；替换成你的域名，浏览器与被控电脑都须正常信任证书。无需禁用证书验证。

1. **静态站。** 上传静态包全部内容，将同目录 `config.json` 设为：
   ```json
   {"signalingUrl":"wss://signal.example.org/v1/viewer","deviceApiUrl":"https://account.example.org/v1/web-id/request"}
   ```
   `deviceApiUrl` 可选，指向 `ogv-accountd` 的公开地址，启用「按设备 ID 连接」。该接口需跨域放行 `OPTIONS` 与 `Authorization` 请求头、不缓存，并把其 origin 加入 CSP `connect-src`。
   支持放在子目录，邀请内的路径要指向真正的静态入口；推荐目录 URL 以 `/` 结尾。默认值为空，不会连接任何公共服务。`.js` / `.mjs` 按 JavaScript MIME，`.json` 按 JSON。先用 `Cache-Control: no-store`，整组原子发布并刷新 CDN 缓存。使用独立可信域名，仅部署本包资源，不加统计、外链脚本、第三方 Service Worker 或试验插件。
2. **信令。** 例如反代部署时，服务在服务器本机监听，公网 NGINX 终止 TLS 并转发 WebSocket：
   ```sh
   ./ogv-invitesignal-linux-amd64 -listen 127.0.0.1:8943 -signal-host signal.example.org -viewer-origin https://cdn.example.org
   ```
   开放 `/v1/host` 和 `/v1/viewer`；保留 `Origin`、指定正确 `Host`、转发 `Upgrade`、禁用缓冲。`-viewer-origin` 是网页的 **origin，不带 `/assist/` 或尾斜杠**。若公网启用非默认端口，Origin、对应 Host 和客户端 URL 都带真实端口。默认无 ICE 服务，也不走外部公共 STUN。非 loopback 监听要求服务直接配置 `-tls-cert` 和 `-tls-key`；反代后端才使用 loopback HTTP。
3. **被控电脑。** 将包内 `opengv-webinvite.example.json` 复制为 **EXE 同目录** `opengv-webinvite.json`：
   ```json
   {"viewerBase":"https://cdn.example.org/assist/","hostSignal":"wss://signal.example.org/v1/host"}
   ```
   或在启动时指定 `OpenGV-WebInvite-Host-windows-amd64.exe -web-invite-config "D:/OpenGV/opengv-webinvite.json"`。显式路径出错不会回退。实际的公开 URL 只在点击「复制并分享」时读取；浏览器不会把邀请里的主机名当作信令地址。

服务包中的 `examples/static.nginx.conf.example`、`examples/signal.nginx.conf.example` 和 `examples/opengv-invitesignal.service.example` 是起点，不会自动发布、签发证书或启动后台服务。HTTPS 静态响应建议设置 `Referrer-Policy: no-referrer`、禁止被嵌入、禁止页面读取摄像头/麦克风，CSP 的 `connect-src` 只放本站、配置的 WSS 以及已启用设备 ID 功能的 HTTPS API origin。不要记录 WebSocket 帧、Authorization、邀请内容或上传带链接的诊断截图。

## 被控者与协助者怎么用

1. 被控者打开 OpenGV 桌面端 → **开始协助 → 本设备**，点 **复制并分享**。邀请就绪后会复制整段协助信息；没有可用设备 ID 时仅附网页链接。请保持主窗口可见。局域网监听可以同时开启；如果另一个协助会话正在使用本机，请先结束那一场。
2. 确认桌面提示复制成功后，经私密渠道把链接发给预期协助者；也可只告知 9 位设备 ID，协助者在网页首页输入后，被控端会在邀请仍有效时自动回传加密的同一链接（服务端看不到链接内容）。邀请尚未使用时可再次点同一按钮重拷；剪贴板暂时被占用时可重试。协助者用支持 WebRTC、H.264 和视频帧回调的浏览器打开链接，核对发件人后点 **加入本次协助**。不要刷新、复制清理过的地址或转发给多人。
3. 被控电脑会显示 **网页协助请求**。只有被控者点 **同意网页协助**，才协商视频和输入通道。点 **不同意** 即结束。加入者知道链接并不等于其实名身份，批准前请核对邀请对象。
4. 浏览器先仅观看。出现实际视频帧后，如确需操作再点 **启用键鼠**。鼠标与物理键盘只在画面获焦时生效；屏上快捷键沿用同一授权。`Shift + Esc`、页面失焦等会释放输入。提供 H.264 画面、常用物理键、鼠标和垂直滚轮，不含音频、文件、剪贴板、远程命令、后台常驻或无人值守。
5. 任一端都可随时结束。被控者可点 **撤销网页邀请** / **结束网页协助**，或在托盘菜单退出 OpenGV。最小化或收进托盘**不会**结束本轮，会话持续到任一端结束；有新申请时主窗口会自动弹出等待确认。重连要重新点击「复制并分享」并再次确认，旧链接不会复活。

**网页画质：**在被控端确认后，新版按浏览器的 H.264 接收能力选择编码档位。双方支持时目标最高为 `1920×1080 / 60 fps / 12 Mbit/s`；兼容档目标上限为 `1280×720 / 30 fps / 4 Mbit/s`。保持被控屏幕方向和宽高比，不将小屏放大编码；需要缩小时使用双线性采样。目标不是实测：可从悬浮工具栏的「网络状态」查看实际接收分辨率、解码帧率和码率。全屏只改变显示面积，不能把低分辨率源变为高清。普通原生会话的画质设置不受影响。

## 浏览器会话工具

- **悬浮工具栏。** 收到首帧后，画面边缘会出现「会话工具」手柄。窗口和全屏用的是同一组按钮：可以启用或释放键鼠、查看网络状态、切换全屏、缩放或结束协助。打开工具会释放远端按键，不会把工具栏点击发送给对方。在全屏中同样可以点手柄；若浏览器不支持全屏，可继续在窗口里使用。缩放在 1–3 倍之间，仅改变本地视图。
- **触屏。** 默认绝对定位；切换相对触控板后，单指滑动移动网页标记，短点在标记处左击。标记是网页选点，不读取系统鼠标位置。画面获焦、实际图像仍在可视区且已手动启用控制时，才可用左右键、上下滚轮及 Tab、Enter、Backspace、Esc。多指或取消手势不产生短点。结束后连本地触控偏好也锁定。
- **连接信息。** 展开统计才读取浏览器自己的 WebRTC 状态：直连或中继、实际接收分辨率、解码帧率、接收码率、丢包率、RTT、平均缓冲和解码耗时。没有可用样本时显示 `—`，不是 0；RTT 不是从被控屏幕到眼睛的总延迟。面板不会上传指标、候选地址或设备资料。
- **结束。** 在观看区点「结束协助」后可取消并继续观看，确认才结束会话。被控者撤销、画面断线或页面离开直接释放，不受确认框阻挡。

## 跨不同网络与 TURN

- 通道是 WebRTC（H.264 经 SRTP，键鼠经 DTLS/SCTP DataChannel），不是把桌面塞进 WSS。公网信令可达不代表 ICE 可达。STUN 辅助发现路径；两个受限 NAT、UDP 封锁等情况要有可用的 TURN 与正确放行的转发端口。
- 先为自己的 coturn 配置受限的 TURN REST 服务、相应证书、外部地址与转发端口范围；拒绝多播、环回和其他内网目标，按部署设置每用户及总带宽、连接配额。不要将中继变成公开通用代理。
- 信令加上 `-stun-url stun:turn.example.org:3478 -turn-url turn:turn.example.org:3478?transport=udp -turn-secret-file /run/secrets/opengv-turn -host-key-file /run/secrets/opengv-host`。在 shell 内建议给 `-turn-url` 的值加引号。可追加自己的 `turns:` TCP/TLS 入口供受限网络使用。文件权限只给服务身份；信令的 TURN 密钥必须匹配 coturn，至少 32 个可打印 ASCII 字节。
- `-host-key-file` 是独立生成的 32 字节随机值（43 个未补位 base64url 字符），与 TURN 密钥不同。仅在受信任的被控设备上，通过进程环境 `OGV_INVITE_HOST_KEY` 将此注册凭据传给 OpenGV 桌面端；不用网页、邀请 URL 或 CLI 明文传递。共享注册密钥仅适合运维自己管理的有限设备组，**不要嵌入公开下载的客户端**。能读取宿主注册密钥的设备可创建房间并在获准的会话中消耗中继配额；面向大量不受管理用户需另做逐设备认证、吊销和配额。
- 默认邀请 5 分钟、审批 90 秒、协商 90 秒、活跃时间 30 分钟，临时 TURN 凭据 35 分钟。只有本机批准后，双方才收到本轮 ICE 配置。活动会话到时或任一端断线就结束，不会续租为永久授权。
- 服务端按直接 TCP 来源限流。若所有请求来自同一反代，服务端视为同一来源（默认该来源最多 8 房间、32 sockets、每分钟 60 次升级）；先在公网反代按客户 IP 限流，再按实测容量调整服务的来源上限。v1 房间在内存，不跨进程共享；先用单实例，不要轮询多个独立 broker。重启将结束在途邀请。

## 如何确认是哪个环节

| 观察 | 排查 |
|---|---|
| 空网页、模块加载错误、未配置 | 静态子目录末尾 `/`、完整发布包、`config.json`、`.mjs` MIME、缓存、CSP `connect-src`。裸入口没有邀请是正常行为。 |
| 创建邀请失败或加入立即结束 | 被控端配置路径、WSS 证书、角色路径、代理 Host 和 Origin、可选宿主注册密钥；链接是否过期、已消费或被撤销。 |
| 显示等待确认 | 请被控者核对 OpenGV 主窗口的真实审批框；不靠刷新或重试绕过。 |
| 双方同意仍无画面 | 看 ICE 是否选中候选对、TURN 是否可分配、信令是否早退；再查浏览器和 Windows 编码器是否有相容 H.264 profile/level。不要以 WebSocket 101 或 ICE connected 替代真实首帧。 |
| 主机撤销时网页显示「连接中断」 | WebRTC 和信令是两条链路。若数据通道先关闭，浏览器先停控并移除画面，再来的结束信令不会改变文案。这一条提示本身不等于网络故障；如需继续，由被控者另发新邀请。 |
| 有画面但键鼠无效 | 确认视频是真实首帧，点击启用键鼠并聚焦视频区域；失焦后重新启用。系统保留键和 UAC 安全桌面不是本功能。 |

本地无公网依赖的开发测试允许静态页 HTTP 和信令 WS 同时使用字面 `127.0.0.1`；普通域名、局域网 HTTP 或忽略 TLS 错误不等价。浏览器 fixture 仅提供合成屏幕与虚拟输入收集。公开发布前另做两台真机、OpenGV 桌面端的真实审批与编码、各自不同网络、强制 TURN、断线回收和浏览器矩阵的验收。
