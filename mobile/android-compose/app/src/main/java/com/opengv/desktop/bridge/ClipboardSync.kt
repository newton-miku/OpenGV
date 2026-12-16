package com.opengv.desktop.bridge

/** Missing/malformed fields (including an older binding without available) never grant access. */
internal class ClipboardStatus(
    available: Boolean? = null,
    enabled: Boolean? = null,
    val limit: Int = 0,
    val sent: Long = 0,
    val received: Long = 0,
    val rejected: Long = 0,
) {
    val available = available == true && enabled != null && (limit == 8192 || limit == 1_048_576)
    val enabled = enabled == true

    fun accepts(text: String): Boolean {
        if (!available || !enabled || text.isEmpty() || text.length > limit || '\u0000' in text) return false
        return try {
            text.encodeToByteArray(throwOnInvalidSequence = true).size <= limit
        } catch (_: java.nio.charset.CharacterCodingException) {
            false
        }
    }
}

/** One switch operation. Never reuse a listener, timestamp or queued text across grants. */
internal class ClipboardRequest(val on: Boolean, val epoch: Long) {
    @Volatile var cancelled = false
        private set
    private var lastChange = Long.MAX_VALUE
    private var pending: String? = null

    // The bridge checks the live attempt separately. Off must work even with no picture/status.
    fun canApply(ready: Boolean, status: ClipboardStatus?): Boolean =
        !on || (!cancelled && epoch > 0 && ready && status?.available == true && !status.enabled)

    // Main looper: classification and late notifications can refer to an older primary clip.
    fun confirm(accepted: Boolean, status: ClipboardStatus, now: Long): Boolean {
        if (!on || cancelled || epoch <= 0 || lastChange != Long.MAX_VALUE ||
            !accepted || !status.available || !status.enabled) return false
        lastChange = now
        return true
    }

    fun newCopy(timestamp: Long): Boolean {
        if (cancelled || timestamp <= lastChange) return false
        lastChange = timestamp
        return true
    }

    // Only one control task per slot. Its closure holds this request, not the clipboard text.
    @Synchronized fun offer(text: String): Boolean {
        if (cancelled || lastChange == Long.MAX_VALUE) return false
        val schedule = pending == null
        pending = text
        return schedule
    }

    @Synchronized fun take(): String? = pending.also { pending = null }

    @Synchronized fun cancel() {
        cancelled = true
        pending = null
    }
}
