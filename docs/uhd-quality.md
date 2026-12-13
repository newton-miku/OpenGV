# 4K 高刷新率验证

局域网直连且确认 NVENC 后，自动画质按两端刷新率和对端声明的上限选择帧率。4K 的 120、144、165、240 fps 起始目标分别为 50.4、60.48、69.3、100 Mbps。旧端最高请求 144 fps。公网直连和 MF 硬件路径的 4K 自动档最高 60 fps。这里的码率是初始预算，未测量可用带宽。手动设置优先。

在 Windows 项目根目录执行以下命令。第一项用明暗切换的 NV12 输入串行测试 MF 编码、解码和读回。第二项用带移动条纹的私有纹理测 NVENC 吞吐量。

```powershell
go run ./cmd/benchmark-encode -width 3840 -height 2160 -fps 144 -kbps 60480 -frames 1440 -prefer-hw-decode
g++ -DOGV_TEST_UHD -std=c++17 -O2 internal/media/frame_evidence_fixture.cc -o "$env:TEMP/ogv-uhd.exe" -ld3d11 -ldxgi -lmfplat -lmfuuid -lmfreadwrite -lole32 -loleaut32 -luuid -luser32 -lgdi32
& "$env:TEMP/ogv-uhd.exe" uhd
```

2026-12-13，RTX 5080 单机样本。第一项 10.93 秒解码 1439 帧，平均 131.67 fps，零解码错误。第二项在 144、165、240 档分别输出 288、330、480 帧，未限速时约 245 fps。两者负载不同。测试通过只说明码流可用，不能据此推断双机显示帧率或高速游戏图像质量。双机验收需使用持续运动的画面，同时记录采集、编码、传输、解码和实际呈现帧率与延迟。

## Windows 低延迟显示与统计

从仓库根目录执行 `./tools/build-video.ps1 -Output OpenGV.exe`。脚本使用 MyGo 临时副本和 Go overlay，在 DXGI 成功接受新视频帧时计数。普通 `go build` 保留共享纹理功能，呈现指标留空。更新 MyGo 时需要复查适配模块及构建脚本。

硬件解码先通过首帧验证 NV12，再用 D3D11 视频处理器将解码纹理转换为共享 BGRA 纹理，避免整帧经过系统内存。若转换失败或窗口请求 CPU 像素，后续帧回到 NV12 读回。兼容性排查可设置 OGV_DISABLE_SHARED_VIDEO=1。

会话信息中的采集和编码由新版主机按秒报告。接收只计完成组装的帧，解码耗时按每秒 Feed 总耗时除以输出帧数。提交、绘制、DXGI 呈现分别对应界面更新、画面被绘制代码取用、交换链接受新帧。显示器实际扫描输出还受系统合成影响。队列丢弃单独统计。解码前最多保留三帧，最新关键帧可清除旧依赖链。

自动画质连续三次检测到网络或解码压力时降低码率，解码或队列繁忙时也降低帧率。冷却五秒后，连续八次健康且有足够流量的采样可逐级恢复。接收码率反映实际流量，可用带宽仍需估算。手动指定画质会退出该策略。
