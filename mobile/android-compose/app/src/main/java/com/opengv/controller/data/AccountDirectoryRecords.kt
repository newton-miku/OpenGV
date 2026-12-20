package com.opengv.controller.account

import java.net.URI
import java.util.Locale

internal val accountDeviceId = Regex("[1-9][0-9]{8}")

internal data class DirectoryDevice @JvmOverloads constructor(
    val id: String, val name: String, val online: Boolean, val profile: DirectoryProfile? = null,
)

// mobileapi validates the sharedProfile projection before serializing it. Read
// only the display allowlist here; don't retain JSON, inventory or credentials.
internal class DirectoryProfile private constructor(val rows: List<Pair<String, String>>) {
    companion object {
        fun read(value: (String) -> Any?): DirectoryProfile? {
            fun text(key: String) = (value(key) as? String)?.takeIf { s ->
                s.isNotBlank() && s.toByteArray(Charsets.UTF_8).size <= 128 &&
                    s.none { it.isISOControl() || it.category == CharCategory.FORMAT }
            }.orEmpty()
            val os = text("os")
            val system = when (os.lowercase(Locale.ROOT)) {
                "windows" -> "Windows"
                "linux" -> "Linux"
                "darwin" -> "macOS"
                "android" -> "Android"
                "ios" -> "iOS"
                else -> os
            }
            val kind = when (text("type")) {
                "desktop" -> "台式机"
                "laptop" -> "笔记本电脑"
                "server" -> "服务器"
                "vm" -> "虚拟机"
                "phone" -> "手机"
                "tablet" -> "平板电脑"
                "other" -> "其他"
                else -> ""
            }
            val memory = when (val n = value("memoryMiB")) {
                is Int -> n.toLong()
                is Long -> n
                else -> 0L
            }
            val size = when {
                memory !in 1L..(1L shl 30) -> ""
                memory % 1024L == 0L -> "${memory / 1024} GiB"
                else -> "$memory MiB"
            }
            val rows = listOf(
                "系统" to "$system ${text("osVersion")}".trim(),
                "CPU" to text("cpu"), "显卡" to text("gpu"), "物理内存" to size,
                "设备类型" to kind, "主板" to text("motherboard"),
            ).filter { it.second.isNotEmpty() }
            return if (rows.isEmpty()) null else DirectoryProfile(rows)
        }
    }
}

// mobileapi.Devices returns an authenticated account snapshot, never a list of grants.
internal class DirectorySnapshot(val username: String, val self: String, devices: List<DirectoryDevice>) {
    val devices = devices.toList()

    init {
        require(username.matches(Regex("[a-z0-9@._-]{3,64}")) && this.devices.size in 1..32 &&
            this.devices.singleOrNull { it.id == self }?.let { it.profile == null } == true &&
            this.devices.distinctBy { it.id }.size == this.devices.size &&
            this.devices.all { accountDeviceId.matches(it.id) && it.name.isNotBlank() &&
                it.name.toByteArray(Charsets.UTF_8).size <= 128 && it.name.none(Char::isISOControl) }) {
            DirectoryMessage.INVALID_SNAPSHOT
        }
    }

    fun canRequest(id: String) = id != self && devices.any { it.id == id && it.online }
    fun canRemove(id: String) = id != self && devices.any { it.id == id }
}

internal enum class DirectoryPhase { SIGNED_OUT, SIGNING_IN, READY, REFRESHING, REMOVING, SIGNING_OUT }

internal data class DirectoryState(
    val version: Long = 0,
    val phase: DirectoryPhase = DirectoryPhase.SIGNED_OUT,
    val origin: String = "",
    val snapshot: DirectorySnapshot? = null,
    val validUntil: Long = 0,
    val entered: Boolean = false,
    val message: String = "",
)

internal interface DirectoryConnection {
    fun login(username: String, password: String)
    fun devices(): DirectorySnapshot
    fun removeDevice(target: String)
    // Local admission only: mobileapi.Connect launches the grant request asynchronously.
    fun connectDirectory(target: String): Long
    fun logout()
    fun close()
}

internal data class DirectoryAttempt<C : DirectoryConnection>(val client: C, val id: Long)

internal enum class DirectoryActionProblem(val hint: String) {
    SESSION(DirectoryMessage.EXPIRED),
    BLOCKED(DirectoryMessage.BLOCKED),
    BUSY(DirectoryMessage.REMOVE_BUSY),
    LIMITED("操作过于频繁，请稍后刷新设备。"),
    STALE(DirectoryMessage.REMOVE_STALE),
    UNKNOWN(DirectoryMessage.REMOVE_UNKNOWN),
}

internal class DirectoryActionFailure(val problem: DirectoryActionProblem) : RuntimeException()

// An explicit origin (not a URL path, embedded credential or redirect target). The Go
// client independently enforces HTTPS, verifies the certificate and rejects redirects.
internal fun accountOrigin(raw: String): String? {
    val uri = try { URI(raw.trim()) } catch (_: Exception) { return null }
    val host = uri.host?.lowercase(Locale.ROOT) ?: return null
    if (!uri.scheme.equals("https", true) || uri.rawUserInfo != null || uri.rawQuery != null ||
        uri.rawFragment != null || uri.rawPath !in listOf("", "/") || '%' in uri.rawAuthority ||
        uri.rawAuthority.endsWith(':') || uri.port !in -1..65535 || uri.port == 0) return null
    return try {
        URI("https", null, host, if (uri.port == 443) -1 else uri.port, null, null, null).toASCIIString()
    } catch (_: Exception) { null }
}

internal object DirectoryMessage {
    const val ORIGIN = "请输入 HTTPS 服务源地址，只包含域名和可选端口。"
    const val CREDENTIALS = "账号或密码不正确。请检查后重新登录。"
    const val EXPIRED = "登录已失效，请重新登录。"
    const val BLOCKED = "服务端限制了本次访问。请联系服务管理员。"
    const val STORAGE = "无法读取或保存本机安装标识。请检查设备安全存储后重试。"
    const val INVALID_SNAPSHOT = "账号服务未返回有效的设备目录。请重新登录。"
    const val REFRESH = "未能验证设备状态。请检查网络和 HTTPS 服务，再点刷新。"
    const val LOGIN = "登录未完成。请核对 HTTPS 服务地址、证书和网络后重试。"
    const val TICKET = "进入请求已失效。请返回账号设备，刷新后重新选择在线电脑。"
    const val CONNECT = "未能发起桌面授权请求。请返回目录刷新后重试。"
    const val REMOTE_LOGOUT = "本机已退出，但服务端撤销未确认。必要时请从其他已授权设备移除该登录。"
    const val REMOVING = "正在让设备退出登录…"
    const val REMOVE_BUSY = "账号操作尚未完成，请稍后刷新设备。"
    const val REMOVE_STALE = "设备目录已变化或过期，请刷新设备。"
    const val REMOVE_UNKNOWN = "未能确认设备是否退出。请刷新设备核对；不会自动重试。"
    const val REMOVED = "已让该设备退出登录。"
    const val REMOVED_PRESENT = "退出请求已处理，设备仍在列表中，请核对是否重新登录。"
    const val REMOVED_REFRESH_FAILED = "设备已退出登录，但目录刷新失败。请手动刷新核对。"

    // Never relay an arbitrary exception, URL, credential or HTTP response to the UI/log.
    fun safe(error: Throwable, fallback: String): String = when (error.message) {
        "用户名或密码不正确" -> CREDENTIALS
        "登录已失效，请重新登录" -> EXPIRED
        "当前连接受服务端风控限制" -> BLOCKED
        "请求过于频繁，请稍后重试" -> "请求过于频繁。请稍后重试。"
        "已登录设备已达上限，请在其他设备退出登录，或从设备列表移除一台" -> "账号设备数量已达上限，请先移除不再使用的设备。"
        "请先结束当前会话" -> "请先结束当前桌面会话，再刷新目录。"
        INVALID_SNAPSHOT -> INVALID_SNAPSHOT
        STORAGE -> STORAGE
        else -> fallback
    }
}
