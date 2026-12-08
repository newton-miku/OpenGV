package org.opengv.controller.session

/** 用户在原因卡片上能做的下一步。应用自己从不替用户选。 */
internal enum class FailureAction { RETRY, AUTHORIZE, BACK }

/** 一次明确由用户点按发起的新尝试；密码只随这次请求走，不落盘。 */
data class ReconnectRequest(val target: String, val method: String, val credential: String = "")

/** 一次尝试结束时的现场：原因、阶段、目标与授权方式都来自 Go 的状态快照。 */
internal data class SessionFailure(
    val reason: String,
    val phase: String,
    val hint: String,
    val target: String,
    val method: String,
) {
    companion object {
        fun of(status: SessionStatus): SessionFailure = SessionFailure(
            reason = status.reason.ifEmpty { ReconnectPolicy.INTERRUPTED },
            phase = status.phase,
            hint = status.hint,
            target = status.target,
            method = status.method,
        )
    }
}

/** 原因卡片：一句结论、一段现场说明、一个主操作。 */
internal class FailureCard(
    val title: String,
    val detail: String,
    val action: FailureAction,
    val primary: String?,
    val reason: String,
)

/**
 * 失败原因到用户动作的唯一映射。
 * 短暂网络问题给「重连」，拒绝/过期/撤销必须重新走授权，占用与无效请求只给「返回设备列表」：
 * 被撤销的授权绝不能被包装成可重试，短暂失败也不会被说成永久拒绝。
 */
internal object ReconnectPolicy {
    const val INTERRUPTED = "interrupted"
    const val METHOD_PASSWORD = "password"

    /** 必须落在 AccountPolicy.exit 的白名单里，否则会被替换成通用文案。 */
    const val BACK_TO_DEVICES = "连接未能建立"

    fun needsCredential(method: String) = method == METHOD_PASSWORD

    /** 阶段是「走到哪一步」的证据，不从失败文案里猜。 */
    fun phase(phase: String): String = when (phase) {
        "waiting" -> "已发出请求，正在等待对方确认或输入验证码"
        "connecting" -> "已获授权，正在协商直连或中继"
        "media" -> "网络已通，正在完成媒体握手"
        else -> "正在请求授权"
    }

    fun card(reason: String, phase: String, hint: String, target: String, method: String): FailureCard {
        val title = title(reason)
        val action = action(reason)
        val primary = when (action) {
            FailureAction.RETRY -> "重新连接"
            FailureAction.AUTHORIZE -> if (needsCredential(method)) "重新输入密码" else "重新请求授权"
            FailureAction.BACK -> null
        }
        return FailureCard(title, detail(title, phase, hint, target, action, method), action, primary, reason)
    }

    private fun title(reason: String): String = when (reason) {
        "network" -> "网络不通，桌面没有连上"
        "timeout" -> "等待对方超时"
        "interrupted" -> "会话被中断"
        "busy" -> "对方设备正忙"
        "service" -> "账户服务暂时不可用"
        "unavailable" -> "对方设备当前不可用"
        "denied" -> "对方拒绝了本次请求"
        "expired" -> "本次授权已过期"
        "revoked" -> "本次授权已被撤销"
        "changed" -> "对方桌面已被其他会话占用"
        "invalid" -> "连接请求无效"
        "canceled" -> "连接已取消"
        else -> "连接未能建立"
    }

    private fun action(reason: String): FailureAction = when (reason) {
        "denied", "expired", "revoked" -> FailureAction.AUTHORIZE
        "changed", "invalid", "canceled" -> FailureAction.BACK
        else -> FailureAction.RETRY
    }

    private fun detail(title: String, phase: String, hint: String, target: String, action: FailureAction,
                       method: String): String {
        val next = when (action) {
            FailureAction.RETRY -> "可以重试：重试会重新发起一次授权，不会沿用这次的授权。"
            FailureAction.AUTHORIZE -> if (needsCredential(method))
                "需要对方重新放行，重试时要重新输入验证码或设备密码。"
            else "需要对方重新授权，重试会重新发送一次请求。"
            FailureAction.BACK -> "这次尝试已经结束；回到设备列表可以重新发起。"
        }
        val where = if (target.isEmpty()) "" else "目标设备 $target。"
        val shown = if (hint.isEmpty() || hint == title) "" else hint + "。"
        return phase(phase) + "。" + where + shown + next
    }
}
