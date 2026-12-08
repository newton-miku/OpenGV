package org.opengv.controller.session

import java.util.ArrayDeque

internal data class ControlEdge(val kind: String, val first: Long, val second: Long)

/** Keep edges in order. Only consecutive moves for the same grant may be replaced. */
internal class EdgeBuffer(private val limit: Int = 96) {
    private val events = ArrayDeque<ControlEdge>()
    fun offer(edge: ControlEdge): Boolean {
        if (edge.kind == "move" && events.peekLast()?.kind == "move") events.removeLast()
        if (events.size >= limit) return false // Caller MUST revoke the whole grant, releasing held inputs.
        events.addLast(edge); return true
    }
    fun pop(): ControlEdge? = events.pollFirst()
    fun clear() = events.clear()
    fun any() = events.isNotEmpty()
}

/** Independent of peer claims: control needs a current presentation AND a fresh local user decision. */
internal class ControlGate {
    var epoch = 0L; private set
    var presented = false; private set
    var accepted = false; private set
    var switching = false; private set
    private var peerEnabled = false
    val eligible get() = epoch > 0 && presented && !switching
    val inputAllowed get() = eligible && accepted && peerEnabled

    fun observe(nextEpoch: Long, visible: Boolean, enabled: Boolean) {
        if (nextEpoch != epoch) { accepted = false; switching = false }
        if (!visible || (peerEnabled && !enabled)) accepted = false
        epoch = nextEpoch; presented = visible; peerEnabled = enabled
    }
    fun acknowledge(grantEpoch: Long, ok: Boolean) { accepted = ok && eligible && grantEpoch == epoch }
    fun lock() { accepted = false }
    fun switchRequested() { switching = true; lock() }
    fun switchRejected(oldEpoch: Long) { if (oldEpoch == epoch) switching = false }
}

/** Step labels and exit reasons are local strings. Never pass marker, token, endpoint or raw service text to the UI. */
internal object SessionText {
    const val FAILED = "连接未能建立"
    fun hint(state: String, message: String): String {
        if (state == "failed") return when (message) {
            "对方已拒绝本次协助" -> "对方已拒绝本次协助"
            "请求已过期或对方已离线" -> "请求已过期或对方已离线"
            "授权已撤销或无法继续验证" -> "授权已撤销或无法继续验证"
            "无法建立桌面网络连接，请检查网络与中继服务" -> "无法建立桌面网络连接，请检查网络与中继服务"
            "设备不可用或未开启远程协助" -> "设备不可用或未开启远程协助"
            "等待对端超时" -> "等待对端超时"
            else -> FAILED
        }
        return when (message) {
            "等待对方确认或验证…" -> "等待对方确认或验证"
            "授权处理中，正在协商网络连接…" -> "正在协商安全连接"
            else -> "正在请求连接授权"
        }
    }
}
