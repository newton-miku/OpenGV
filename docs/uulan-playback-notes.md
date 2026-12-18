# uulan 与 OpenGV 的 Windows 播放链路

2026-12-16 静态复核了下文引用的 6 个 uulan 文件，它们在 [31f8f95](https://github.com/jizizr/uulan/tree/31f8f95849c0968ec57c4a4c6aa577f68e7d268e) 与[原对照](uulan-comparison.md)的 `44ba092` 中内容相同。原对照使用 OpenGV Windows 0.4.3，表中 OpenGV 一栏已按 2026-12-17 的工作区源码更新。对照范围限于所引开源代码，未运行 uulan，也不推断商业 UU 远程的私有实现。

两端都保留有限的队列。uulan 在一批解码结果里选最新画面，OpenGV 在向原生渲染器提交前合并待显示画面。解码器仍须按序处理后续画面依赖的参考帧。

| 环节 | uulan | OpenGV Windows 主客户端 |
| --- | --- | --- |
| 起播 | 等[渲染器和解码器就绪](https://github.com/jizizr/uulan/blob/31f8f95849c0968ec57c4a4c6aa577f68e7d268e/client/src/win/mod.rs#L934-L942)才发[首个 UDP Hello](https://github.com/jizizr/uulan/blob/31f8f95849c0968ec57c4a4c6aa577f68e7d268e/crates/core/src/net.rs#L1874-L1887)，Ping 可先发。 | [高刷 LAN 控制会话](../cmd/opengv/session_live.go)在媒体注册前给解码器有限的准备时间。协商 ≥90 fps 时通常最多等 120 ms，符合条件的高刷 UHD 硬解候选最多 350 ms。解码器就绪即可注册，无需等待首图。 |
| 静止末帧 | [UDP 分片，无 FEC](https://github.com/jizizr/uulan/blob/31f8f95849c0968ec57c4a4c6aa577f68e7d268e/PROTOCOL.md#L184-L189)。[帧尾心跳](https://github.com/jizizr/uulan/blob/31f8f95849c0968ec57c4a4c6aa577f68e7d268e/crates/host-core/src/udp.rs#L741-L769)报告已发帧号；起播后即使没有下一帧，仍可对[缺片或整帧丢失](https://github.com/jizizr/uulan/blob/31f8f95849c0968ec57c4a4c6aa577f68e7d268e/crates/core/src/net.rs#L2222-L2238)发 NACK，由发送端[从历史帧补发](https://github.com/jizizr/uulan/blob/31f8f95849c0968ec57c4a4c6aa577f68e7d268e/crates/host-core/src/udp.rs#L641-L672)。 | 末帧缺片且无后续帧时，[每 500 ms 检查](../internal/desktopcore/video.go)，先等乱序补齐。允许回传时，每次停滞最多[空闲请求 3 次关键帧](../cmd/opengv/session_media.go)。若整帧丢失，支持此功能的 LAN 协助主机通过 PeerInfo 报告[完整写出帧号](../internal/host/host.go)。已出图、本地无积压且[差值前进 1–8 帧并稳定 500 ms](../cmd/opengv/session_tail_windows.go)后共用这一预算。 |
| 乱序与断链 | 按序交付；队头不齐可[跳到更新的完整关键帧](https://github.com/jizizr/uulan/blob/31f8f95849c0968ec57c4a4c6aa577f68e7d268e/crates/core/src/net.rs#L1800-L1838)。[超时放弃](https://github.com/jizizr/uulan/blob/31f8f95849c0968ec57c4a4c6aa577f68e7d268e/crates/core/src/net.rs#L2013-L2039)后跳过依赖帧，限频请求关键帧。 | 前帧未齐时可[暂存一张先收齐的依赖帧](../internal/desktopcore/video.go)，占用队列名额。已协商的 LAN 控制会话可在原有 3 ms 窗口内[尝试补片](../cmd/opengv/session_repair.go)。超时后按条件请求关键帧，断链后由 [Order.Accept](../internal/desktopcore/video.go) 拦截依赖帧。 |
| 解码积压 | 正常播放时，队首等待超过 `max(2 个目标帧周期, 35 ms)` 或一批超过 6 帧，才[检查最新关键帧](https://github.com/jizizr/uulan/blob/31f8f95849c0968ec57c4a4c6aa577f68e7d268e/client/src/win/mod.rs#L979-L1034)，决定追赶还是请求新关键帧。6 是判断阈值，不是容量。 | [主控稳态解码前队列](../cmd/opengv/session_live.go)常规容量为 3 帧。高刷起播和有连续交付证据的短时积压可临时扩容，详见[回环与排队规则](uhd-quality.md#4k-会话回环)。[未迟到的关键帧](../internal/desktopcore/video.go)可清旧队。解码后 [presenter](../cmd/opengv/session_presenter.go) 只保留一张待提交画面。 |
| GPU 呈现 | 取本批[最后一张解码输出](https://github.com/jizizr/uulan/blob/31f8f95849c0968ec57c4a4c6aa577f68e7d268e/client/src/win/mod.rs#L1112-L1138)，按[纹理和切片复用输入视图](https://github.com/jizizr/uulan/blob/31f8f95849c0968ec57c4a4c6aa577f68e7d268e/client/src/win/renderer.rs#L207-L225)。Blt 至[双缓冲翻转交换链](https://github.com/jizizr/uulan/blob/31f8f95849c0968ec57c4a4c6aa577f68e7d268e/client/src/win/renderer.rs#L90-L122)后，[按 VSync 设置调用 Present](https://github.com/jizizr/uulan/blob/31f8f95849c0968ec57c4a4c6aa577f68e7d268e/client/src/win/renderer.rs#L251-L262)。 | 首图后[尝试共享](../cmd/opengv/session_media.go)。[四个 BGRA 输出槽](../internal/media/shared_video.h)轮用，每次转换创建输入视图。[独立 D3D11 渲染器](../internal/nativevideo/backend_windows.cpp)绘制到双缓冲 DXGI 翻转交换链，调用 `Present(0, …)`，用 DirectComposition 将画面合成在 UI 下方。 |
| 时间口径 | [解码排队](https://github.com/jizizr/uulan/blob/31f8f95849c0968ec57c4a4c6aa577f68e7d268e/client/src/win/mod.rs#L1069-L1075)从[按序交付](https://github.com/jizizr/uulan/blob/31f8f95849c0968ec57c4a4c6aa577f68e7d268e/crates/core/src/net.rs#L1842-L1862)起算，不含等待前帧补齐的时间。按 [MFT 输出时间戳](https://github.com/jizizr/uulan/blob/31f8f95849c0968ec57c4a4c6aa577f68e7d268e/client/src/win/decoder.rs#L331-L347)配对，[未命中时可退回队首](https://github.com/jizizr/uulan/blob/31f8f95849c0968ec57c4a4c6aa577f68e7d268e/client/src/win/mod.rs#L873-L886)。校时有效时估算采集到[绘制返回](https://github.com/jizizr/uulan/blob/31f8f95849c0968ec57c4a4c6aa577f68e7d268e/client/src/win/mod.rs#L1172-L1199)的耗时。 | [本机计时](../cmd/opengv/session_live.go)分开统计入队至 Feed 的 P95 和 Feed 耗时。参考帧等待单列在回环日志。解码耗时用 Feed 总耗时除以输出帧数与已确认读回合并数之和。[呈现间隔 P95](../cmd/opengv/session_present_gaps_windows.go)取相邻两张新图成功 Present 的时间差。 |

## OpenGV 的窗口渲染（2026-12-17）

[主客户端与只读查看器](mygo-migration.md)统一使用 MyGo `v1.0.0-beta.14` 管理界面，各视频窗口由自己的原生渲染线程呈现画面。共享路径用键控互斥锁同步纹理，在 GPU 上执行 `CopyResource` 留存重绘副本，无 CPU 回读。D3D11 硬解回退到 NV12 时仍需读回系统内存并上传。

[两种停顿测试](uhd-quality.md#ui-与渲染停顿测试)分开检查 UI 暂停时的新图呈现和渲染停顿后的自动读回。合成回环中的 DXGI 呈现次数反映交换链接受的新图数。实际屏幕扫描和输入到显示的延迟仍需另测。

## 选择与验证（2026-12-16 记录）

1. **拆分等待时间。** [模拟时钟测试](../cmd/opengv/session_present_gaps_windows_test.go)让参考帧尾片晚到 2 ms、让消费者暂停 10 ms，两段分别计入重排等待和解码排队。正常画面不额外等 3 ms；迟来的旧帧也不能重启截止时间。
2. **暂不缓存转换输入视图。** 单机 4K144 交替跑 8 轮，每轮 1440 次送入，缓存命中率约 96.66%，但每轮解码批次 P95 的中位数从 0.618 ms 变为 0.657 ms。未见稳定收益，不将实验缓存引入默认路径。
3. **按时间戳核对硬解内部滞留。** Feed 返回不表示同一输入已出图。只有输出样本时间戳精确匹配当前解码器接受的输入，才能计算落后几帧。缺失或重建时不能把队首或上一轮输出当作匹配。仓库外诊断版在本机对 H.264 同源样本分别走两条 D3D11 路径，4K144 每条 432 帧、1080p60 每条 180 帧，全部精确配对。输出时最新已接收输入序号减去匹配序号均为 0，未看到固定滞后一帧；不代表实际解码耗时为零，也不代表其他 MFT、编码格式或设备。

### OpenGV 0.4.5 的后续实现（2026-12-16）

- [补片](../cmd/opengv/session_repair.go)只借用已有的 3 ms 乱序窗口，不单独添加等待。没有近期 RTT、剩余时间不足或控制写忙时仍走原来的关键帧恢复。
- [强制读回的启动追赶](../cmd/opengv/session_readback_windows.go)只合并已排队的相邻 P 帧的读回，不跳过解码器的参考输入。解码输出使用真实时间戳，与两个提交精确配对，不能用队首猜测。
- 后续的起播保护、压力切换和不同编码的配对条件见[高刷会话回环](uhd-quality.md#4k-会话回环)。
