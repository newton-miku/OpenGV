# 4K 高刷新率验证

局域网直连且确认 NVENC 后，自动画质按两端刷新率和对端声明的上限选择帧率。4K 的 120、144、165、240 fps 起始目标分别为 50.4、60.48、69.3、100 Mbps。旧端最高请求 144 fps。公网直连和 MF 硬件路径的 4K 自动档最高 60 fps。这里的码率是初始预算，未测量可用带宽。手动设置优先。

在 Windows 项目根目录执行以下命令。第一项用明暗切换的 NV12 输入串行测试 MF 编码、解码和读回。第二项用带移动条纹的私有纹理测 NVENC 吞吐量。

```powershell
go run ./cmd/benchmark-encode -width 3840 -height 2160 -fps 144 -kbps 60480 -frames 1440 -prefer-hw-decode
g++ -DOGV_TEST_UHD -std=c++17 -O2 internal/media/frame_evidence_fixture.cc -o "$env:TEMP/ogv-uhd.exe" -ld3d11 -ldxgi -lmfplat -lmfuuid -lmfreadwrite -lole32 -loleaut32 -luuid -luser32 -lgdi32
& "$env:TEMP/ogv-uhd.exe" uhd
```

2026-12-13，RTX 5080 单机样本。第一项 10.93 秒解码 1439 帧，平均 131.67 fps，零解码错误。第二项在 144、165、240 档分别输出 288、330、480 帧，未限速时约 245 fps。两者负载不同。测试通过只说明码流可用，不能据此推断双机显示帧率或高速游戏图像质量。双机验收需使用持续运动的画面，同时记录采集、编码、传输、解码和实际呈现帧率与延迟。
