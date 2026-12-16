# Windows 直连桌面视频

新版 Windows 直连控制端在握手前探测本机 Media Foundation 解码器。desktopCodecsV1 的低两位分别表示 HEVC 和 AV1。NVENC 按 AV1、HEVC、H.264 顺序尝试双方支持的格式。未声明能力、仅观看、浏览器、账号中转会话沿用原路径。0.4.5 起，NVENC 的三种 SDR 格式均可在有可靠输出标记时[减少重复发送](video-traffic.md)。若只有配置数据、未确认画面或时间戳无法对应，停用合并并请求 IDR。切回 H.264 时重建标记，不沿用旧编码器的回执。

新格式在每个完整访问单元前附加 OGV、版本字节 1 和格式字节，最高位标记关键帧。H.264 保持 Annex B。若解码器无法打开、设备恢复失败或输入后两秒没有解码画面，控制端发送 CtrlVideoAVC，要求本次会话保持 H.264。检测到解码器不保证硬件加速或目标帧率。

## 验证

```powershell
go run ./cmd/benchmark-encode -inventory
$env:OGV_TEST_NV_CODECS='1'
go test ./internal/media -run TestNVCodecStreams -count=1
$env:OGV_MYGO_TEST_CLIENT="$env:TEMP/OpenGV-codec-check.exe"
go build -o $env:OGV_MYGO_TEST_CLIENT ./cmd/opengv
go test ./cmd/opengv -run 'TestMyGoModernLoopback|TestDesktopCodecFallback' -count=1
```

硬件测试需要 NVENC、Windows 解码扩展、g++、ffmpeg 和 ffprobe。4K 合成测试每种格式只编码 24 帧，检查输出和关键帧恢复。客户端回环使用 640×480 合成关键帧。测试不衡量持续高刷或双机延迟。

实时桌面使用 8 位 NV12。P010、BT.2020 和 PQ 只在合成 HEVC Main10 与 AV1 10 位编码测试中启用。真实 HDR 桌面还需要高精度采集、色彩转换、接收端 10 位呈现及 SDR 色调映射。
