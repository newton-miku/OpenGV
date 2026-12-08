package org.opengv.controller.home

import java.net.URI
import java.security.SecureRandom
import java.util.Base64
import java.util.Locale

/** Account and desktop-request rules shared by the native UI and its offline JVM tests. */
internal object AccountPolicy {
    private val usernamePattern = Regex("[a-z0-9._@-]{3,64}")
    private val devicePattern = Regex("[1-9][0-9]{8}")
    private val encoder = Base64.getUrlEncoder().withoutPadding()
    private val random = SecureRandom()

    // An origin, not a URL prefix. Reject even empty query/fragment/userinfo and encoded components.
    fun origin(text: String): String? {
        val value = text.trim()
        if (value.length !in 1..2048 || value.any { it.code !in 33..126 || it == '%' || it == '\\' }) return null
        val uri = try { URI(value).parseServerAuthority() } catch (_: Exception) { return null }
        if (!uri.scheme.equals("https", ignoreCase = true) || uri.rawUserInfo != null ||
            uri.rawQuery != null || uri.rawFragment != null || uri.rawPath !in listOf("", "/")) return null
        val host = uri.host?.lowercase(Locale.ROOT) ?: return null
        if (host.isEmpty() || host.endsWith('.') || host.length > 253) return null
        val port = uri.port
        if (port != -1 && port !in 1..65535) return null
        val authority = if (port < 0) host else "$host:$port"
        if (!authority.equals(uri.rawAuthority, ignoreCase = true)) return null
        return "https://" + (if (port == 443) host else authority)
    }

    // A form suggestion only. Restoring a saved login must never try a token against a fallback origin.
    const val DEFAULT_ORIGIN = "https://opengv.ddxnb.cn"
    fun loginOrigin(draft: String?, previous: String?): String =
        draft?.let(::origin) ?: previous?.let(::origin) ?: DEFAULT_ORIGIN

    fun username(text: String): String? = text.trim().lowercase(Locale.ROOT).takeIf { usernamePattern.matches(it) }
    fun deviceId(text: String): Boolean = devicePattern.matches(text)
    private fun utf8Bytes(text: String, max: Int): Int {
        var bytes = 0; var i = 0
        while (i < text.length && bytes <= max) {
            val c = text[i++]
            bytes += when {
                c.code <= 0x7f -> 1; c.code <= 0x7ff -> 2
                c.isHighSurrogate() -> if (i < text.length && text[i++].isLowSurrogate()) 4 else return -1
                c.isLowSurrogate() -> return -1; else -> 3
            }
        }
        return bytes
    }
    fun password(text: String): Boolean = utf8Bytes(text, 128) in 8..128
    fun partnerPassword(text: String): Boolean = utf8Bytes(text, 128) in 1..128 && text.none { it.isISOControl() }

    /** The host's password field is bounded on the wire (63 bytes); reject earlier than the handshake. */
    fun lanPassword(text: String): Boolean = utf8Bytes(text, 63) in 1..63 && text.none { it.isISOControl() }
    // A LAN endpoint is an address, not a URL: letters/digits/hex and dots, one optional port.
    private val lanPattern = Regex("""(?:[0-9A-Za-z_.\-]+|\[[0-9A-Fa-f:.]+\])(?::[0-9]{1,5})?""")
    fun lanAddress(text: String): String? {
        val value = text.trim()
        if (value.length !in 1..255 || value.any { it.code < 33 || it.code > 126 }) return null
        if (!lanPattern.matches(value)) return null
        return value
    }

    fun deviceName(raw: String): String {
        val name = raw.trim().filterNot { it.isISOControl() || Character.getType(it) == Character.FORMAT.toInt() }
        return name.takeIf { it.isNotBlank() && it.toByteArray(Charsets.UTF_8).size <= 128 } ?: "Android 手机"
    }

    fun freshSecret(): String = ByteArray(32).let { bytes ->
        try { random.nextBytes(bytes); encoder.encodeToString(bytes) } finally { bytes.fill(0) }
    }

    fun validSecret(value: String): Boolean {
        if (value.length != 43) return false
        val bytes = try { Base64.getUrlDecoder().decode(value) } catch (_: IllegalArgumentException) { return false }
        return try { bytes.size == 32 && encoder.encodeToString(bytes) == value } finally { bytes.fill(0) }
    }

    const val EXPIRED = "登录已失效，请重新登录"
    const val BLOCKED = "当前连接受服务端风控限制"
    const val SERVICE = "账户服务暂不可用，请检查网络或服务地址后重试。"
    const val STORAGE = "无法读取或保存本机的安全登录信息，请检查系统锁屏和存储状态。"
    private val known = setOf(EXPIRED, BLOCKED, "用户名或密码不正确", "请求过于频繁，请稍后重试",
        "已登录设备已达上限，请在其他设备退出登录，或从设备列表移除一台", "这台设备已被移除或不属于当前账户",
        "桌面邀请不可用，或对方未开启公网接收", "桌面邀请当前阶段不支持此操作", "本机设备信息无效")

    // Unknown binding/server/exception text can include request data. Never surface it.
    fun message(raw: String?, fallback: String = SERVICE): String = known.firstOrNull { it == raw } ?: fallback
    fun exit(raw: String): String = when (raw) {
        "连接已结束", "桌面画面不可用", "对方已拒绝本次协助", "请求已过期或对方已离线",
        "授权已撤销或无法继续验证", "无法建立桌面网络连接，请检查网络与中继服务",
        "设备不可用或未开启远程协助", "等待对端超时" -> raw
        else -> "连接未能建立"
    }
}

/** Only an attached foreground generation may own a native client or publish asynchronous work. */
internal class ForegroundLease<C : Any> {
    private var generation = 0L
    private var open = false
    private var client: C? = null
    @Synchronized fun resume(): Long { check(!open && client == null); open = true; return ++generation }
    @Synchronized fun current(ticket: Long): Boolean = open && generation == ticket
    @Synchronized fun bind(ticket: Long, candidate: C): Boolean {
        if (!current(ticket) || client != null) return false
        client = candidate; return true
    }
    @Synchronized fun get(ticket: Long): C? = if (current(ticket)) client else null
    // Login can lose its Activity while AndroidKeyStore is encrypting. Linearize only the final local write with pause().
    @Synchronized fun commitCurrent(ticket: Long, write: () -> Unit): Boolean {
        if (!current(ticket) || client == null) return false
        write(); return true
    }
    @Synchronized fun detach(ticket: Long): C? = if (current(ticket)) client.also { client = null } else null
    @Synchronized fun pause(): C? { open = false; return client.also { client = null } }
}
