# OpenGV Android M1 调试包（仅主机构建）

这是 `org.opengv.controller` 的 Kotlin/平台原生应用工程，不是 M0a 测试页。仅产出 arm64-v8a 调试包；没有 release variant。`build.py` 不下载任何东西，不连接服务器，不安装 APK，不调用 ADB，也不接受其他 AAR/APK 路径。

## 输入

- 已完成的真实 `MainActivity`、`SessionScreen` 及产品绑定 `mobile/android/app/libs/mobileapi.aar`，另需来自**这一次绑定构建**的 SHA-256；不要拿旧探针、空壳类或样例 AAR 补位。
- 只读的 M0a Gradle 供给目录（官方 Gradle 8.13 ZIP、解压目录、`state/gradle/caches/modules-2`）。AGP 8.13.2、Kotlin 2.3.21、JBR 21、JVM 17 字节码。
- Android SDK platform 35、build-tools 35.0.0、cmdline-tools/latest 和 NDK 28.2.13676358。此工程 minSdk 29、targetSdk 35。SDK/NDK/JBR 只作输入，输出及密钥在工作树内；禁止公私用默认签名配置混用。

## 构建与验包

从仓库根目录，在源码与 AAR 都已固定后运行（MSYS Bash 示例）：

```bash
export SDK="D:/andorid-sdk"
export JBR="D:/Program Files/Android/Android Studio/jbr"
export SUPPLY="E:/Project/OpenGV-android-session-core/dist/m0a/gradle-supply"
# 从此次生产者构建结果填 AAR_SHA256，不要从待验证旧文件自算当作输入。
python -B mobile/tools/package/build.py --sdk "$SDK" --jdk "$JBR" \
  --gradle-supply "$SUPPLY" --aar-sha256 "$AAR_SHA256"
```

输出 APK 在 `mobile/android/app/build/outputs/apk/debug/app-debug.apk`。每次构建生成单独的 `dist/m1/package/runs/<UTC时间>/assemble-offline.log`；仅本次实际构建和所有结构检查成功时才会写同目录 `verified-package.json`，失败不复用上次通过的记录。它记录源码/产物/Gradle 日志摘要，不存生产账号、口令或令牌。
要单独核验**同一工作树**已有的调试包（绝不创建替代签名）：

```bash
python -B mobile/tools/package/verify.py --sdk "$SDK" --jdk "$JBR" --aar-sha256 "$AAR_SHA256"
python -B -m unittest discover -s mobile/tools/package -p test_package.py -v
```

构建器使用 Gradle 官方 `GRADLE_RO_DEP_CACHE` 接入原缓存，其**可写** Gradle/JBR/Android 签名目录全部位于 `dist/m1/package/state`。不 source 原供给的 `env.sh`，不改全局配置；本地缓存缺包即离线失败。签名密钥是此工作树新建或复用的 `state/home/.android/debug.keystore`（公开默认 debug 口令，仅用于开发测试），不复制/发布该密钥。每个独立工作树的证书、签名 APK 字节都可能不同；这里的可复现是构建/验包流程，不承诺跨密钥字节一致。

## 门禁和边界

- 实际 AAR 不存在：构建器和 Gradle 工程都 fail closed（`MISSING_MOBILEAPI_AAR`）。`test_package.py` 可持续验证缺失路径，不需删/改真实 AAR。摘要不符同样拒绝。
- 检查编译后 Manifest 的包名/SDK、唯一导出 MAIN/LAUNCHER Activity、不含后台/深链组件、仅 INTERNET、禁止备份/明文、直接加载 JNI；包内显示名为 OpenGV。Manifest 明文标志不能替代 Go 传输层本身的 TLS/授权策略。
- 比对 AAR 中实际 `Mobileapi`/`Client`/`Frame` 的 Java JNI 描述符与 ELF 导出，检查 AArch64 ET_DYN、16 KiB PT_LOAD/ZIP 对齐、单一未压缩 `libgojni.so`，AAR 与 APK 的库逐字节相同。
- 从 DEX 定义表确认实际绑定、Go runtime、主页与会话类存在；用官方 `apksigner verify` 核对签名方案及唯一证书 SHA-256，须等于此工作树 debug 密钥的导出证书摘要。
- 这只是 **主机结构和调试签名通过**；不证明 Android 安装/启动、Keystore 生命周期、OEM 网络行为、MediaCodec 首帧/回调、输入、电量或实际账号/Windows 互通，不是生产签名或发布。
