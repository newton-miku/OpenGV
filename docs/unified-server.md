# 统一 Linux 服务端

新部署只需一个常驻进程 **opengv-server**。它与 ogv-accountd 使用同一入口：账号、设备 ID、管理后台和桌面协商照常运行，邀请 WebSocket 和内置 IPv4 UDP TURN 分别显式开启。没有内置 TURN 参数时，不额外绑定 UDP，原有外部 coturn 部署不变。需要 TCP/TLS 中继、IPv6 中继或独立扩容时，继续使用外部 coturn。

**账号功能升级**：要支持[扫码登录、设备登录撤销和同账号资料共享](simple-experience.md)，先升级账号服务，再升级客户端。扫码默认关闭，需要时给 `opengv-server serve` 或 `ogv-accountd serve` 增加 `--enable-qr-login`。此开关不启用设备资料共享。

**升级前检查邮件配置**：以前用 `--smtp-host` 开启密码找回的部署，需要在部署配置中显式指定 `--mail-from=noreply@example.com`（替换为已验证的发件地址）。新版本不再内置任何部署的发件域名，也不会把 SMTP 登录名当成公开发件人。漏配时服务会在打开数据库前提示并退出。不使用 SMTP 则无需增加该参数。

## 部署

1. 取和 CPU 匹配的 Linux amd64 或 arm64 产物，在下载目录按 SHA256SUMS.txt 核对。也可运行 `make unified-server SERVER_ARCH=amd64`（或 arm64）。安装为 `/opt/opengv/opengv-server`，用 `opengv-server version` 查看构建版本。
2. 准备非特权用户和组 opengv，服务端证书与私钥、管理密码文件和独立 TURN REST 密钥。管理密码为单行 12–128 字节；内置 TURN 密钥为 32–512 个无空白可打印 ASCII 字符，建议随机生成。仅允许服务账户和管理员读取。不要把密钥、真实部署配置或私钥打包或提交；旧部署复用原密钥及数据目录。
3. 复制 [服务模板](../deploy/opengv-server.service.example) 到 `/etc/systemd/system/opengv-server.service`，[配置模板](../deploy/server.env.example) 到 `/etc/opengv/server.env`。替换 PUBLIC_IPV4，核对证书、域名和监听地址。配置只放参数及文件路径，不放密码。systemd 直接拆分 SERVER_ARGS，不执行 shell。
4. 默认示例需要 TCP 8443（HTTPS/WSS），UDP 3478（TURN）及 UDP 49152–49343（中继分配）。如做地址转换，需保持端口映射一致，双端都使用同一中继时需要公网地址回流能力。不要与原服务同时占用端口或打开同一数据目录。仅测试时允许监听地址和公告地址同时为回环。
5. 运行 `systemctl daemon-reload` 和 `systemctl enable --now opengv-server`。登录 `/admin/` 在连接配置中发布 TURN 的 `主机:端口` 并勾选启用，首次部署优先保留直连。**仅启动监听不等于允许分配**。管理开关关闭后不接受新分配（包括内置邀请中继），已建立连接不会立刻断开。需要立即停止全部分配时应安排服务停机。
6. 在系统看板确认配额与计数。验证时可短暂使用仅中继策略，确认两端建立连接、双向字节增长后恢复优先直连；不要在有其他用户时直接修改全局策略。

### 同端口邀请信令

在 SERVER_ARGS 引号内追加 `--invite-host=HOST:PORT --invite-origin=https://VIEWER`，分别替换为请求中的精确 Host（非默认端口要带端口）及网页 Origin。仅 `/v1/host` 和 `/v1/viewer` 转交给原信令模块。反代必须保留 Host、Origin 和 HTTP/1.1 WebSocket 升级；限额按直接 TCP 来源计算，反代后的用户可能共享配额。静态网页仍需托管，旧局域网控制网关不会自动公开。

可重复添加 `--invite-stun-url=stun:HOST:PORT`。要给邀请签发 TURN 凭证，另加 `--invite-turn-url=turn:HOST:PORT?transport=udp --invite-host-key-file=/etc/opengv/invite-host-key`。宿主授权是独立 32 字节随机值的无填充 base64url 编码，仅分发给可信宿主，不得放进公共客户端。未配置宿主授权时不要开启邀请 TURN。启用 `--invite-compact` 之前先升级网页端。需要自定义全部房间和生命周期参数时可继续独立部署 ogv-invitesignal。

## 限速、配额与观测

| 参数 | 默认值 | 口径 |
|---|---:|---|
| --max-bps | 1500000 | 每账号或邀请凭证，每方向 12 Mbps。账号跨设备和登录共享；显式 0 在内置模式下拒绝启动 |
| --turn-total-bps | 12500000 | 所有媒体出口共享 100 Mbps，不低于单用户值 |
| --turn-max-allocations | 128 | 同时分配总量，不能超过端口数 |
| --turn-per-user / --turn-per-ip | 4 / 12 | 每账号或邀请凭证 / 每来源 IPv4 分配数 |
| --turn-min-port / --turn-max-port | 49152 / 49343 | 含端点，不能包含监听端口 |

- 单位为十进制 **字节/秒**。来源 IP 每方向共享单用户上限的三倍，不超过总出口。令牌桶允许约 100 ms 突发；超限丢包而非缓存旧帧。新建分配另有限频，重连不立即重置突发额度。媒体限速包含每次 UDP 发送的 IPv4/UDP 头；双中继路径按两个出口分别消耗额度。控制请求另有限频，非主机所有网络流量的硬上限。
- 目标仅允许公网 IPv4、端口不低于 1024，排除本机地址；同一公告地址只允许其他已分配中继端口。新分配验证临时凭证；桌面已建连接只能在原来源和同一身份下续期，最长 8 小时。邀请以签发到期时间为上限。
- 登录后台后，系统看板按能力响应头加载 `GET /v1/admin/relay`。仅显示聚合快照。ToPeerBytes / ToClientBytes 为实际成功写出的 UDP 数据字节，不含 IP/UDP 头。RateDrops 是限速丢包，ControlDrops 是控制限频，QuotaDenials 是配额或新分配限频拒绝。累计值重启清零，不记录账号、地址或凭证。
- `serve --check-relay-bandwidth` 可搭配内置参数预检额度，不检查密钥文件、不打开数据库或绑定端口。旧 OGV_TURN_BANDWIDTH_ARG 仍生效，不能与显式参数冲突。外部模式 0 仅代表不向客户端宣告，限速仍由外部中继负责。

## 兼容及回滚

- 保留旧命令、systemd 模板、数据目录、设备号、TURN REST 用户名和签名格式。管理统计使用独立端点与可选响应头，旧版严格解析的 v1 JSON 不增加必填字段；旧服务端缺少能力头时新版看板隐藏中继卡片。早期版本不保证所有历史二进制组合均可互通。
- 稳定版发布目标：当前及前两个次版本互通，弃用提前至少 90 天公告。变更优先用可选能力；不兼容语义需新端点并行，发布前测试新旧客户端与服务端双向组合、升级及回退。不把这项策略视为已完成的跨版本实测。
- 迁移前记录端口、ICE 配置和服务参数，停止写入后备份数据目录及凭证。升级服务端再升级客户端。回滚时先还原 ICE 地址和策略，停止统一服务，恢复旧单元与 coturn；若需要恢复备份，先核对迁移后新增数据。中继切换会中断已有中继会话。
