# OpenGV 公网传输：实现与实测证据

## 参考边界

- [UU 官方防卡顿指南](https://uuyc.163.com/blog/guide-worker-20250711.html)区分 UDP P2P 与 Relay；OpenGV 也按 ICE 实际选中的候选报告 `UDP P2P` 或 `UDP relay`。
- [此前传输静态分析](../OpenGV/docs/re/transport-and-qos.md)只作为协议研究资料；OpenGV 不接触 UU 私有服务器，也不把静态字符串当成当前产品的运行结果。
- 官方成功率宣传不作为本项目实测结果。不同 NAT、运营商和物理设备需要分别记录样本。

## 当前实现

MyGo 保留原 LAN TCP/UDP 会话。公网桌面有两个入口：同账号设备目录，以及独立的手输设备 ID。账户服务处理在线状态、接收策略、邀请和加密封装信令；双方一次性 X25519 密钥绑定邀请和设备角色；ICE 建立 UDP 路径，DTLS/SCTP 承载控制、H.264 视频分片、音频包及已允许的键鼠事件。服务端不持有媒体私钥。客户端读取服务端发布的 ICE 配置，并为会话领取短期 TURN 凭证；公网预览包不依赖本机 TURN 密码文件。

登录后默认启用「每次询问」。接收端可关闭公网接收，或显式启用「同账号可信设备」，让同账号目录连接免访问码和逐次确认。手输设备 ID 支持跨账号连接，两端当前均须登录；无论是否同账号，都需要接收端逐次同意，或由接收设备验证临时／永久密码。被控时独占入站角色，禁止发起其他会话；停止会话或关闭接收会撤销相应授权。

独立 `ogv-p2pcheck` 仍用于只测 ICE/DTLS 数据通道，不传桌面、声音、输入或文件。

## 已验证证据

| 层级 | 实测与范围 |
| --- | --- |
| 虚拟网络选路 | 直连可用时优先直连；只丢弃配对端直接 UDP 时选择 TURN。 |
| 本机真实窗口 | 合成 H.264 经真实账户协商、ICE/DTLS、Media Foundation 解码和 MyGo 呈现；UIA 验证连接信息、统计、控制中心及窗口按钮。 |
| 部署后 P2P 全链路 | 2026-11-23，真实 HTTPS 账户服务器、公网 STUN/TURN 配置、同账号可信接收和真实 MyGo 窗口通过，面板为 `UDP P2P`；合成接收端与窗口都在当前 Windows。 |
| 部署后 TURN 全链路 | 2026-11-23，真实 HTTPS 信令和短期 TURN 凭证，同账号目录与跨账号手输 ID 的同意、临时密码、永久密码均通过。真实 MyGo 窗口解码并显示 640×480 合成画面，面板为 `UDP relay`，ICE 为 IPv4 relay/relay。错误密码被拒。 |
| 真正跨设备直连 | 当前 Windows 与湖北 Linux 上两个独立 `ogv-p2pcheck` 进程完成 DTLS 双向回声；Windows 报 `ICE host/host`，Linux 报 `ICE host/prflx`，应用回声 RTT 33.894 ms。 |
| 真正跨设备中继 | 同一 Windows/Linux 组合强制 TURN，双方报 `ICE relay/relay`；应用回声 RTT 26.948 ms。 |

RTT 只是数据通道回声，不是首帧时间或远程画面延迟。部署后的 MyGo 用例仍使用合成视频，不冒充跨设备真实桌面采集；当前只有一台 Windows 实机。

## 下一步

1. 用两台物理 Windows 设备跑真实 DXGI 采集、原生编码、键鼠和音频的跨运营商会话，记录首帧 P50/P95、码率、丢包和断线恢复。
2. 分别验收对称 NAT、移动热点、IPv6、UDP 受限与路径失效后的 ICE 重启；不把一次成功外推为普遍成功率。
3. 完成物理双屏异分辨率切换与 4K120，保留当前实测约 59 fps 的编码限制说明，不把诊断回声当作 4K120 验收。

标准参考：[ICE RFC 8445](https://www.rfc-editor.org/rfc/rfc8445)、[STUN RFC 8489](https://www.rfc-editor.org/rfc/rfc8489)、[TURN RFC 8656](https://www.rfc-editor.org/rfc/rfc8656)。
