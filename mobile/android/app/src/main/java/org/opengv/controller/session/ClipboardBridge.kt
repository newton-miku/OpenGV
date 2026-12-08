package org.opengv.controller.session

import android.app.Activity
import android.content.ClipData
import android.content.ClipboardManager
import org.json.JSONObject

/** ClipboardStatus as the Go session reports it: opt-in switch, queue and counters. */
internal data class ClipView(
    val enabled: Boolean, val pending: Int, val sent: Long, val received: Long,
    val rejected: Long, val limit: Int,
) {
    companion object {
        fun parse(raw: String): ClipView? = try {
            val j = JSONObject(raw)
            ClipView(
                enabled = j.optBoolean("enabled"),
                pending = j.optInt("pending", 0).coerceAtLeast(0),
                sent = j.optLong("sent", 0).coerceAtLeast(0),
                received = j.optLong("received", 0).coerceAtLeast(0),
                rejected = j.optLong("rejected", 0).coerceAtLeast(0),
                limit = j.optInt("limit", 0).coerceAtLeast(0),
            )
        } catch (_: Exception) { null }
    }
}

/**
 * 系统剪贴板读写的唯一入口。
 *
 * Android 10 起只有持有焦点的应用能读写剪贴板；本类不做任何规避，焦点不在本应用时
 * read() 返回 null、write() 返回 false，让控制中心如实显示「写入受限」而不是假装成功。
 * 只在用户打开同步后才注册监听：复制事件驱动发送，不做每秒轮询读取。
 */
internal class ClipboardBridge(private val activity: Activity) {
    private val manager: ClipboardManager? = try {
        activity.getSystemService(ClipboardManager::class.java)
    } catch (_: Exception) { null }

    /** Android 10+ 的前台限制就发生在这里：没有窗口焦点就没有剪贴板权限。 */
    fun focused(): Boolean = manager != null && activity.hasWindowFocus() && !activity.isFinishing && !activity.isDestroyed

    fun read(): String? {
        if (!focused()) return null
        return try {
            val clip = manager?.primaryClip
            if (clip == null || clip.itemCount == 0) null
            else clip.getItemAt(0).text?.toString()?.take(MAX_TEXT)
        } catch (_: Exception) { null }
    }

    /** True only when the platform really accepted the text. */
    fun write(text: String): Boolean {
        if (text.isEmpty() || !focused()) return false
        return try {
            manager?.setPrimaryClip(ClipData.newPlainText(LABEL, text.take(MAX_TEXT)))
            true
        } catch (_: Exception) { false }
    }

    fun listen(listener: ClipboardManager.OnPrimaryClipChangedListener) {
        try { manager?.addPrimaryClipChangedListener(listener) } catch (_: Exception) { /* never claimed */ }
    }

    fun unlisten(listener: ClipboardManager.OnPrimaryClipChangedListener) {
        try { manager?.removePrimaryClipChangedListener(listener) } catch (_: Exception) { /* never registered */ }
    }

    companion object {
        /** mobilelive.MaxClipboardBytes is 1 MiB of UTF-8 text; one char is at most 4 bytes here. */
        const val MAX_TEXT = 1 shl 18
        private const val LABEL = "远程剪贴板"
    }
}