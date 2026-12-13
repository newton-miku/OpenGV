package com.opengv.controller.data

/** One saved desktop. The password never lives here; see [SecretBox]. */
data class Device(
    val id: String,
    val name: String,
    val address: String,
    val note: String = "",
    val lastUsedAt: Long = 0L,
)

/**
 * 中文输入法会把 `.` 和 `:` 打成全角，地址里出现全角标点就无法解析。
 * 这里统一把常见全角标点折回半角并去掉空白，只影响显示与解析，不改变用户输入的其他字符。
 */
fun normalizeAddress(raw: String): String {
    val sb = StringBuilder(raw.length)
    for (ch in raw) {
        when (ch) {
            '\u3002', '\uFF0E', '\uFF61' -> sb.append('.')
            '\uFF1A' -> sb.append(':')
            '\uFF0D', '\u2010', '\u2011', '\u2013' -> sb.append('-')
            '\u3000' -> Unit
            else -> if (!ch.isWhitespace()) sb.append(ch)
        }
    }
    return sb.toString()
}

/** Presentation preflight only. Go revalidates the address and performs consent on every real session. */
fun isDesktopAddress(raw: String): Boolean {
    val target = normalizeAddress(raw)
    val host = target.substringBefore(':')
    val parts = host.split('.')
    if (parts.size != 4) return false
    val octets = parts.map { part ->
        if (part.isEmpty() || part.length > 3 || (part.length > 1 && part[0] == '0') ||
            !part.all { it in '0'..'9' }) return false
        part.toIntOrNull()?.takeIf { it <= 255 } ?: return false
    }
    if (':' in target) {
        val port = target.substringAfter(':')
        if (port.isEmpty() || !port.all { it in '0'..'9' } || port.toIntOrNull() !in 1..65535) return false
    }
    return octets[0] == 10 || octets[0] == 127 ||
        (octets[0] == 192 && octets[1] == 168) || (octets[0] == 172 && octets[1] in 16..31)
}

data class AppSettings(
    val tier: Int = 0,
    val showStats: Boolean = true,
    val keepScreenOn: Boolean = true,
    val bitrate: Int = 0,
    val saveMode: Int = 0,
    val smartMouse: Boolean = false,
    val simulateMouse: Boolean = false,
    val immersiveMouse: Boolean = false,
    val sensitivity: Int = 1,
    val autoHideBar: Int = 1,
    val avoidCutout: Boolean = true,
    val autoUnlock: Boolean = false,
    val fingerprint: Boolean = false,
    val fullKeyboard: Boolean = false,
    val hangup: Boolean = false,
    val relay: Boolean = false,
)
