# Windows 编解码核验历史记录

> 本文记录使用 MyGo v0.10.0 的旧版测试环境。当前 Windows 客户端已改用[独立的 D3D11 视频渲染器](mygo-migration.md)。H.264、HEVC 和 AV1 的现行验证方法见[高分辨率串流](uhd-quality.md)。以下路径与结论只适用于当时的构建。

**本机已用三条发送路径产出 H.264：异步硬件 MFT、显式 NVENC、微软软件 MFT。控制端默认仍取系统内存 NV12；在这个预览版开启「优先硬件解码」后，已在 RTX 5080 上取得并校验真正的 D3D11 解码表面。** 这不是根据显卡型号或绘制后端推断。AV1 仍只有候选，没有会话支持。除单独注明的查询、离屏 UI 与模拟故障外，下文都使用自生成画面，不采集桌面或安装驱动。

## 1. 哪一端实际走什么路径

| 端 / 环节 | 主线选择与报告 | 本次证据 |
| --- | --- | --- |
| 被控端 `ogv-host`（远控 TX） | [发送循环](../internal/host/host.go)先打开 MF；收到 NV12 时尝试显式 NVENC，用注册的 D3D11 纹理。NVENC 不可用或失败则走已选 MF，切换参考链时要求新 IDR。[MF 选择](../internal/media/native.cc)先尝试带 HARDWARE 标志的异步 MFT（NV12 → H.264），再走 `CLSID_MSH264EncoderMFT`。 | 三条编码路径都有**独立的合成输出**，不是在一次真实会话里观察到三种切换。 |
| 同账号只看（发送） | [画面源](../cmd/opengv/view_source_windows.go)用 `OpenEncoder`，按输入走 `EncodeNV12` / `Encode`；这里没有显式 `NvencOpen` 分支。[观看端](../cmd/opengv/view_live.go)标记 `H.264`、复用主线解码。 | 已核对代码；未发起只看会话。MF 硬编不等于显式 NVENC。 |
| 控制端 `opengv`（RX） | [单线程接收循环](../cmd/opengv/session_media.go)使用同一微软 H.264 解码 MFT。默认读系统内存；偏好开启时尝试绑定 DXGI 设备管理器。仅在[校验来自该解码器的同设备 NV12 输出表面、读对数组片与行距](../internal/media/decoder_d3d11.h)后才报告 D3D11。初始化失败沿用兼容路径；运行中失去输出则重建系统内存路径并重新等可解码的 IDR。 | 同一 1080p 生成样本两组各喂入 / 解出 **119 / 119**：对照组 **119 系统内存**、预览组 **119 D3D11**，暗 → 亮均正确。把 GPU 表面回读后交现有 presenter，**不是零拷贝**。 |
| 控制端呈现 | [presenter](../cmd/opengv/session_presenter.go)在 `Pop` 前复制借用的像素；[窗口](../cmd/opengv/session_window.go)用 `Bitmap.UpdateYUV` 提交 Y/UV（小尺寸按 BT.601，其余 BT.709）。 | 主线的像素所有权/提交测试通过；界面库 MyGo v0.10.0 的独立 D3D11 隐藏窗口测试上传 NV12 两平面、回读与 CPU 参考比较，另有 `Bitmap.UpdateYUV` 离屏像素测试通过。D3D11 可回落 WARP；未测真实窗口/屏幕呈现时延。 |

**读会话日志时分清两端。** 握手中的 `H.264 · Media Foundation` 是初始值；`Video path: NVENC (registered NV12 texture)` 也只是成功打开。正式发送循环取得非空码流并通过启动 IDR 门槛后才打印 `Video encoder producing frames:`，后缀为 `H.264 · NVENC`、`H.264 · MF 硬件` 或 `H.264 · MF 软件`，经 `CtrlPeerInfo.Encoder` 更新[连接面板](../cmd/opengv/session_live.go)。这是**对端发送**所用路径，不是接收/渲染后端，也不是已送达 ACK。`OpenGV first decoded frame` 与 `OpenGV first frame presented` 分别记录解到像素与 UI 提交；当前「连接信息」将本机 `检测中 / GPU: D3D11 硬解 / 系统内存` 与对端编码分行，演示模式均为「未测量」。可选[旧客户端](../cmd/ogv-client/main.go)另走 `GpuDraw` / `Blit`，其显示统计不计入现行 OpenGV 桌面端。

## 2. 复现（Windows x64，仓库根目录，Git Bash）

本机：Windows 10.0.28000.3501；Go 1.27.4 windows/amd64，CGO + MinGW-w64 gcc/g++；界面库 MyGo v0.10.0；RTX 5080（NVIDIA 驱动 617.42）及 AMD Radeon Graphics。使用已有工具链与模块缓存；`GOPROXY=off` 不拉取依赖。原生编解码例程写的诊断日志隔离在临时目录。

```bash
export GOPROXY=off GOTOOLCHAIN=local CGO_ENABLED=1
go test -count=1 -v ./cmd/benchmark-encode
go run ./cmd/benchmark-encode -inventory
go run ./cmd/benchmark-encode -width 320 -height 192 -fps 30 -kbps 900 -frames 60
go run ./cmd/benchmark-encode -width 1920 -height 1080 -fps 60 -kbps 8000 -frames 120
go run ./cmd/benchmark-encode -width 1920 -height 1080 -fps 60 -kbps 8000 -frames 120 -prefer-hw-decode
# 另测 GPU 共享输出；不支持时会明确失败而不是把回退路径计入
go run ./cmd/benchmark-encode -width 1920 -height 1080 -fps 60 -kbps 8000 -frames 120 -shared-video

# 同一 Go 生产绑定：回环编解码；冻结末次 8×6 像素变化。
OGV_TEST_MEDIA_CODEC=1 go test -count=1 -v -run '^TestSyntheticH264(RoundTrip|FinalTinyUpdate)$' ./internal/media
# 独立 C++ 测试进程：明确选择微软软件编码或显式 NVENC；不是生产配置开关。
OGV_TEST_MEDIA_NATIVE=1 go test -count=1 -v -run '^TestNativeMediaEvidence$/(software|nvenc)$' ./internal/media
# 仅合成数据：实际 D3D11 表面、尺寸变化与回退；以及两种解码下的末帧。
OGV_TEST_MEDIA_NATIVE=1 go test -count=1 -v -run '^TestNativeMediaEvidence$/decoder-' ./internal/media
OGV_TEST_MEDIA_CODEC=1 go test -count=1 -v -run '^TestPreviewH264FrozenPixels$' ./internal/host

# 主线 presenter（不建会话）；依赖的离屏 UI / 隐藏 HWND 像素验证。
go test -count=1 -v -run '^TestLive(SessionPresenterCoalescesAndOwnsPixels|DisplayPresenterCommitsOnlyWithPixels)$' ./cmd/opengv
go test -count=1 -v -run '^Test(DrawsVideoAsTheCPURenderer|BitmapUpdateYUV)$' github.com/egoist/mygo/internal/gpu/d3d11 github.com/egoist/mygo/ui
```

`-inventory` 只建设备做查询、枚举 MFT 元数据，不激活编解码器。普通 [benchmark](../cmd/benchmark-encode/main.go) 用灰色 NV12（Y 40 → 205，UV 128），等待实际 Annex-B IDR 才喂解码器，验证 `w*h*3/2`、中心 Y 先 <80 后 >165、至少 3 幅图且解码错误为零。看 `SELECTED`、`OBSERVED` 与 `CHECK=PASS` 三行；[共享路径](uhd-quality.md)另看 `SHARED` 的纹理数、预热读回数和明暗像素验证，不把成功打开算成产出。`dedicated_NVENC=not-tested` 等字段只描述**本次 benchmark**；下述隔离测试另行提供证明。单项 `SKIP`（未设开关、后端/证据不可用）不是该项通过，按 `-v` 的子测试结果判断。

## 3. 已实际产出：合成样本，不是网络链路性能

下表是此前记录的两次**默认系统内存解码**，发送均走 `mf-hardware-async`：`HardwareMFT()` 报告实际打开的异步硬件分支，另用非空 H.264 和解码像素验证输出。编码侧创建/重置 DXGI 设备管理器并调用 `MFT_MESSAGE_SET_D3D_MANAGER`；目前未上报这步的 HRESULT、获选 MFT 的 CLSID 或适配器 LUID。用同一生产解码绑定读出 NV12，两组均先暗后亮、0 解码错误。

| 输入（配置码率） | 提交 / 非空缓冲 / 含 IDR 缓冲 | 编码总字节 | 喂解码器 / 解出图 | 每图 NV12 字节 | 首图 / 全程墙钟 ms | `EncodeNV12` 调用 P50 / P95 ms | `dec.Feed` 调用 P50 / P95 ms |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 320×192 @30（900 kbps） | 60 / 59 / 2 | 1,553 | 59 / 59 | 92,160 | 38.26 / 1,990.42 | 0.265 / 0.525 | 0.253 / 1.079 |
| 1920×1080 @60（8,000 kbps） | 120 / 119 / 3 | 12,811 | 119 / 119 | 3,110,400 | 27.92 / 2,042.54 | 0.354 / 0.581 | 1.869 / 3.034 |

首图自循环开始（编/解码器已打开）计时；全程含按目标 FPS 等待。P50/P95 用 QPC 计 Go→原生调用墙钟（最近秩）：编码含空返回、数据复制和异步事件处理；`Feed` 含同步处理及取可用图，不含后续 UI。一次调用未必对应本次输入的图；没有 EOS 强排，提交数、非空缓冲和图数不要求相等。**不是单帧硬件耗时、最大吞吐、输入到显示的 P95 或实机带宽。** 近静态素材的总字节也不是配置码率的保证。

**冻结 8×6 小补丁（320×192，本机一次记录）：** 分清编码器首次返回归属于最终输入的 AU、以及接收端实际看见亮补丁。次数是提交次数，不是毫秒或跨设备常数。

| 独立入口 | 结果 | 成立的结论 |
| --- | --- | --- |
| [Go 生产 MF 路径](../internal/media/codec_tail_windows_test.go) | `hwMFT=true`；冻结提交 **2** 次，变化后先解出 **1** 幅旧图，最终 **6** 个输出 / **6** 幅解码图。另一个[整帧回环](../internal/media/codec_roundtrip_windows_test.go)是 **21 / 21**，真实 IDR 和两个亮度均验证。 | 异步硬件 MFT 路径出 H.264，系统内存解码看见末次变化，不绑定具体厂商。 |
| [独立显式 NVENC](../internal/media/frame_evidence_fixture.cc) | 自建私有 D3D11 NV12 纹理并回读；第 **1** 次冻结提交取得最终标签，未经 EOS 的解码器也在第 **1** 次看见亮补丁，**6 AU / 6 图**；0 旧标签、0 未知标签、0 解码错误。 | 验证了专用 NVENC 调用的真实输出；没有拿生产桌面纹理，也没有认定上一行的 MFT 是 NVIDIA。 |
| [独立微软软件 MFT](../internal/media/native_evidence_windows_test.go) | 上一媒体预览版的 `openSW`，未请求本轮的软件低延迟选项。变化后先有 **16** 个旧标签；第 **17** 次取得最终标签，此刻 **23 AU / 22 图**、解码画面仍暗；第 **19** 次才看见亮补丁，总 **25 AU / 24 图**。0 未知、0 解码错误。 | 两条隔离编码路径均做前缀对照：在新解码器以 EOS 排空，去掉最终 AU 仍暗，包含它则亮。最终编码字节 ≠ 实时解码器已呈现；软件回落沿用原调度，后续画质预览版在同机请求软件低延迟，首次补交即解出；见[新旧软件配置对照](windows-stream-quality.md#本地验证与剩余验收)。 |

### 接收端：本次新增的 D3D11 实证

- 同一命令仅切 `-prefer-hw-decode`，输入为 `1920×1080 @60` 生成图、120 次提交。两组均输出 119 个 AU、3 个含 IDR 的缓冲、12,811 字节；各解出 119 张 3,110,400 字节的 NV12，先暗后亮，0 解码错误、0 重建。仅开关开启的一组报告 119 个经校验的 D3D11 解码表面。60 是输入节奏，不是显示器实测 FPS。
- [D3D11 解码实证夹具](../internal/media/decoder_evidence_fixture.h)在本机选中 NVIDIA 非软件设备（vendor `10de` / device `2c02`）。从解码器样本取 `IMFDXGIBuffer`，检查 `D3D11_BIND_DECODER`；320 像素宽的图实际 `RowPitch=384`，数组有 9 片，验证了第 6 片与可见区域的 Y、U、V。另测 350×198 的非对齐可见尺寸。
- 故意让原生 `Map` 失败（`0x80070057`），验证系统内存路径只重建一次，并在收到新 IDR 后继续出正确像素。设备移除/等待超时是注入的故障，不是实机拔显卡。账户只看沿用发布侧周期 IDR，没有新增上行控制消息。
- [同区末帧复核](../internal/host/stream_pacing_windows_test.go)：硬件 MFT 编码，系统内存与 D3D11 两个接收组都在冻结重送 2 次后解出 8×6 最终亮块，周围保持不变。验证的是内容，不是远端送达或显示时延。

## 4. 只枚举到的候选，与仍未覆盖的项目

[只读清单实现](../cmd/benchmark-encode/inventory_windows.cc)分开列 DXGI 适配器 LUID、D3D11 解码 profile + NV12、D3D12 节点 0 CBR 查询，以及按压缩子类型查询的 MFT 名称/CLSID/标志。

| 驱动上报 | H.264 / AV1 解码：D3D11 NV12 | H.264 / AV1 编码：D3D12 CBR |
| --- | --- | --- |
| NVIDIA GeForce RTX 5080（DXGI 两个不同 LUID 条目） | 是 / 是 | 是 / 是 |
| AMD Radeon(TM) Graphics | 是 / 是 | 是 / 否 |
| Microsoft Basic Render Driver | 软件适配器，跳过 | 跳过 |

解码限定 H.264 VLD NOFGT、AV1 Profile 0；编码限定所查 API 的 CBR 模式。`unknown(HRESULT)` 是查询失败，不是 `no`。同名适配器按各自 LUID 列出，不等于多块物理卡；单项 `no` 不代表其他 API/模式也不支持。

| MFT 查询 | H.264 候选 | AV1 候选 |
| --- | --- | --- |
| 编码，`HARDWARE` | `NVIDIA H.264 Encoder MFT` ×1，`AMDh264Encoder` ×2 | `NVIDIA AV1 Encoder MFT` ×1 |
| 编码，`SYNCMFT` + `ASYNCMFT` | `H264 Encoder MFT` ×1 | 0 |
| 解码，`HARDWARE` | 0 | 0 |
| 解码，`SYNCMFT` + `ASYNCMFT` | `Microsoft H264 Video Decoder MFT` ×1 | `AV1VideoExtension` ×1（本次未给 CLSID） |

候选名称和顺序不表示当前进程选中了谁；硬件解码 MFT 枚举为 0，也不否定普通 decoder 经 DXVA/D3D 的潜在能力。当前 Go 发送使用 H.264 编码 GUID/子类型，接收固定 H.264、首帧恢复认 Annex-B IDR；通道传 `CtrlVideoCodecData` 不等于实现了 AV1 协商。

**仍未测：** 真实双机远控、AMD/Intel 接收端的实际硬解与驱动回退、GPU 视频引擎占用与功耗、AV1 码流/协商、GPU 表面直送窗口、屏幕真实呈现时延。另测 `32×32 @30 / 200 kbps` 在本机 `encoder open failed`，说明候选支持不保证任意尺寸。下一步对同一对设备记录实际后端、可读性、首/末帧、回退与输入到呈现延迟；AV1 的协商、关键帧和回落单独验收。
