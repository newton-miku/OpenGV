package com.opengv.controller.session

/** Decisions use the Go failure classification, never localized text or mere online presence. */
enum class Recovery { RETURN_TO_DEVICES, UPDATE_CODE, RETRY, CLOSE }

object ConnectionFeedback {
    @JvmStatic fun recovery(directory: Boolean, reason: String): Recovery = when {
        directory -> Recovery.RETURN_TO_DEVICES
        reason == "auth" -> Recovery.UPDATE_CODE
        reason in setOf("refused", "denied", "revoked", "canceled", "incompatible", "invalid") -> Recovery.CLOSE
        else -> Recovery.RETRY
    }

    @JvmStatic fun validLocalCode(value: String): Boolean = value.isNotEmpty() &&
        value.toByteArray(Charsets.UTF_8).size <= 63 && value.none { it.isISOControl() }
}

/** Android timestamps are decoder-local. A missing, dropped or stale frame has no receipt. */
internal class PresentationLedger(private val limit: Int = 64) {
    private val submitted = LinkedHashMap<Long, () -> Boolean>()
    fun queued(stamp: Long, delivered: () -> Boolean) {
        submitted[stamp] = delivered
        if (submitted.size > limit) submitted.remove(submitted.keys.first())
    }
    fun confirm(stamp: Long): Boolean {
        val match = submitted.remove(stamp) ?: return false
        if (!match()) return false
        submitted.keys.removeAll { it < stamp }
        return true
    }
    fun clear() = submitted.clear()
}
