# OpenGV 原生客户端移植

这是 macOS、iOS/iPadOS 和 HarmonyOS 的**局域网只看**接入层，不是安装包。桌面被控端仍是 Windows。没有给新平台开放输入、剪贴板、文件或账号凭据接口。Android 继续通过 gomobile 使用完整的 [mobileapi](../mobileapi)。

| 目标 | 已有代码 | 还需要验证或实现 |
|---|---|---|
| macOS | C ABI、Objective-C++ 可用的帧所有权封装、XCFramework 构建脚本 | Xcode 链接、VideoToolbox 与原生窗口、键盘焦点 |
| iOS / iPadOS | 共用 Apple 构建入口、长度前缀视频样本 | 局域网权限说明、签名、前后台切换、触摸和外接键鼠 |
| HarmonyOS | 平台标识、C++17 帧适配器、Annex-B 输出 | 适用的 Go / OHOS 工具链、NDK 链接、ArkUI 与原生解码器 |
| 兼容浏览器 | [网页协助](../../docs/hosted-web-quickstart.md) | 全屏、编解码支持由浏览器决定；未逐机认证 |

交互方向参考 [OpenUU](https://github.com/onekb/OpenUU/tree/071426bf692d856df6d3a58b9c14827086526403) 的独立窗口与移动工作区，以及 CrossDesk 的 iOS 和鸿蒙分平台界面。OpenGV 不使用这些项目的二进制或网络协议。窗口模式要单独获得授权，不能用裁剪整屏替代。手机旋转只改变本地布局，不直接拉伸远端应用。

## 构建与检查

在仓库根目录运行（Go 版本见 go.mod；Python 3.10+、C/C++17 编译器）：

~~~sh
python mobile/native/check.py
# 在本机生成动态库及匹配头文件，扩展名按平台调整
go build -tags ogvnative -buildmode=c-shared -o OGVViewer.so ./mobile/native
# 仅限安装完整 Xcode 的 Mac，输出 dist/OpenGVViewer.xcframework
python mobile/native/build_apple.py
~~~

第一条命令以 CGO 关闭的方式编译 darwin、ios 的 arm64/amd64 核心和带 openharmony 标签的 linux/arm64 核心，再在当前系统实际编译动态库。测试只连接本机临时端口，验证只看握手、媒体绑定、两种帧封装、过期回调和 C++ 所有权。测试图像只含协议头，不执行硬解。Linux ARM64 预检不产生 OHOS 二进制，不能直接打入 HAP。Apple 构建脚本是待验证入口；不要把核心交叉编译当成完成应用签名或系统兼容测试。

## 接入约定

1. 仅在用户确认后，把以 NUL 结束的 UTF-8 地址、访问密码和设备名传给 OGVOpenViewer。返回 0 表示无法启动；非零是异步尝试的句柄，不代表主机已接受。旧主机未确认只看时不会降级为控制会话。
2. 在后台串行取帧，UI 不阻塞。OGVStatus 是需用 OGVFreeStatus 释放的 JSON；streaming 表示网络连接，不代表已显示。不要记录密码、令牌或画面。
3. OGVNextFrame 返回空时等待下一次调度，不要忙轮询。OGV_ANNEX_B 保留起始码；OGV_LENGTH_PREFIXED 每个 NAL 使用四字节大端长度，关键帧另外提供不含起始码的 SPS、PPS，用于配置解码器。这不是 avcC 记录。两种路径都是 H.264，未实现 HEVC、HDR 或零拷贝。
4. 送解成功后用原始 handle、epoch、pts_us 回报 OGV_SUBMITTED；送解前丢弃则回报 OGV_REJECT。只在真实呈现后回报 OGV_RENDERED。回调必须保留原值，不得套用新会话的代次。不要在解码器仍借用数据时释放 OGVFrame；每帧用 OGVFreeFrame 释放一次。
5. C++ 可直接用 [viewer.hpp](viewer.hpp) 包装与库一起生成的 OGVViewer.h。使用 Viewer::next 获取帧，成功送解后保存 submitted() 返回的票据，在真实呈现回调调用 rendered()；未提交帧析构时自动拒绝。关闭时停止取帧、排空解码器并销毁 Viewer。C 调用者使用 OGVCloseViewer 关闭连接。不可在主线程等待网络清理。
