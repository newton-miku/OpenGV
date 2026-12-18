# uulan 与 OpenGV：低延迟与进程边界

2026-12-15 静态核对：[uulan 44ba092](https://github.com/jizizr/uulan/tree/44ba092d4e82a19bbf625ad723c210dc8dca3788) 与 OpenGV Windows 桌面端 `7d8617b`（仅已提交源码）。用户截图比较的是 UU 远程与 RustDesk，并非 uulan 的实现说明；未运行 uulan，也未测端到端延迟。下列路径分别相对各仓库。

| 截图中的技术方向 | uulan 源码与限制 | OpenGV 对照 |
| --- | --- | --- |
| Mac 用 ScreenCaptureKit / Metal / VT | uulan 也使用其中部分技术。被控端用 ScreenCaptureKit 采集、VideoToolbox 编码；Metal 用于可选的 4:2:0 缩小，控制端显示用 AVSampleBufferDisplayLayer，不能概括为全程 Metal。见 `host/Sources/UulanMac/` 下 Capture、HostAdapters、Scaler、Encoder、ViewerWindow 的 Swift 文件。 | `internal/media/native.cc` 使用 D3D11 / DXGI 桌面复制；可借鉴按需缩放，不照搬 Apple API。 |
| RTP + FEC | uulan 采用不同方案。[协议](https://github.com/jizizr/uulan/blob/44ba092d4e82a19bbf625ad723c210dc8dca3788/PROTOCOL.md#L118-L189) 定义自有 UDP 视频分片，明确不做 FEC；`crates/core/src/net.rs:2002` 按帧号请求补发缺片。 | `internal/host/host.go` 使用 UDP 媒体；[desktopcore.Order](../internal/desktopcore/video.go) 对依赖帧断链有等待 IDR 的保护。补发应与此恢复策略配合。 |
| 零缓存 | 不能由播放策略推断所有队列深度为零。`Capture.swift:170` 配置队列深度 6，`net.rs` 还需重组分片。容量不代表固定延迟六帧，零拷贝也不等于零排队。 | `internal/host/stream_pacing.go` 已做节奏控制；应测帧龄，不能任意丢弃编码后的参考帧。 |
| 独立输入通道 | 是按事件分流，不是输入独占连接。`net.rs:618–625` 移动走 UDP，按钮走 TCP；协议中两者还分别承载媒体和其他控制消息。 | `cmd/opengv/session_input.go:92–175` 已合并移动，仍经 CtrlInputEvent 发送。 |

## 落地顺序

1. **P0：先验证进程隔离。** uulan 的 `client/src/host/service.rs:526–575` 是 Windows 服务拉起被控进程，不是每个媒体阶段一个进程。OpenGV 的 `cmd/opengv/session_launch.go` 已能拉起控制端会话子进程。先测双会话中强退一个，确认另一会话和主界面可用、按键释放、资源回收；不先拆采集和编码，避免新增跨进程帧拷贝。
2. **P1：先测再分流。** 已在连接详情分段显示 P95，尚未改变输入传输方式。若控制消息阻塞明显，协商启用带序号的绝对移动 UDP，丢弃旧坐标；点击携带坐标，按键、相对位移保留可靠路径，旧端回退。验证拖拽、乱序和断连松键。
3. **P2：限时补发。** 分别在低 RTT、高 RTT 和突发丢包下比较卡顿与帧龄；仅在预计能赶上显示期限时请求缺片，超时走关键帧恢复。不要把局域网重传经验当作公网保证。

## 本轮实现（相对上述基线）

- 参考 uulan 的 `client/src/host/nvenc.rs` 初始化和重配置策略，OpenGV 在 `internal/media/native.cc` 统一 NVENC 单帧 VBV 预算，见[测试范围](uhd-quality.md)。
- 借鉴积压时优先寻找可解码起点的思路，`internal/webnative/video.go` 在队首受阻时检查后续完整 IDR。仅当该帧自带必要的 SPS/PPS 时提前恢复，保留其后的依赖帧；否则维持原重排等待。这不是全平台零缓冲，也没有新增传输协议。
- Windows 桌面与实验性只读查看器共用 [desktopcore.Receiver](../internal/desktopcore/video.go) 的分片重组和有界接收队列。最新完整关键帧可提前清掉旧链；迟到的关键帧不能清空更晚的画面。局域网收包复用临时缓冲，只交付独立的有效载荷，避免每个小包都保留最大数据报容量。
- [Windows 主客户端与只读查看器](mygo-migration.md)统一用 MyGo `v1.0.0-beta.14` 绘制界面。各窗口由独立 D3D11 渲染器向 DXGI 交换链提交视频，DirectComposition 将画面合成到透明界面下方。共享纹理用 GPU 端 `CopyResource` 保留重绘副本，无 CPU 回读。硬解回退至 NV12 时仍需回读再上传。详见[UI 与渲染停顿测试](uhd-quality.md#ui-与渲染停顿测试)。
- **P0 部分验证（2026-12-16 记录）。** Windows 合成视频回环中，强退同一临时配置下的一个会话进程，另一个至少再上报两次健康统计。在专用临时配置中，主窗口同一 PID 和 HWND 在会话列表 0→2→1→0 时都能响应。未验证真实远端按键释放和系统全部资源回收。
- **静止画面补帧不等于 P2。** 末帧缺片且没有后续帧时，接收端先等乱序分片，再有限次请求新关键帧，不重传指定分片、不做插帧。新版局域网协助主机还通过已有的 PeerInfo 通报完整写出帧号。即使整个末帧丢失，控制端也有机会请求刷新；旧端、只看或账号会话仍不能仅凭分片推断整帧丢失。详见[起播、末帧、乱序和 GPU 的源码对照](uulan-playback-notes.md)。见[补帧与隔离的复现命令及限制](mygo-migration.md#静止画面补帧与双会话故障隔离)。
- **停下时别留在倒数第二帧。** [uulan 9a81a40](https://github.com/jizizr/uulan/commit/9a81a402676436323721acc2868e6934c744d1c2) 处理的是 Mac 采集节流的末帧。OpenGV 对应的问题是 Windows 硬件 MFT 可能输出上一次提交的画面。[发送端](../internal/host/stream_pacing.go)核对采集标记和本地写出结果，静止后才有限次补送，不把“提交给编码器”当作“已显示”。
- **P1 的测量范围。** Windows 的「连接信息」可查看本机输入排队、写出，以及被控端分片写出、可精确匹配时的采集后至写完 P95。数据仅在有足够样本时出现，[各项单独计时](uhd-quality.md)，未测量端到端延迟，也未切换键鼠协议。

- **0.4.5：先减少不必要的编码。** [同源流量测量](video-traffic.md)把无重绘、重复重绘、微小变化、运动与输入分开，避免用空闲结果代表游戏。已授权的新端 LAN 控制连接还可[在乱序窗口内尝试补片](uhd-quality.md#4k-会话回环)。不据此推断其他软件使用相同的节流策略。
