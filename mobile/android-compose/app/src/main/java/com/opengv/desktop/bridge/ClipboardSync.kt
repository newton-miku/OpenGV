package com.opengv.desktop.bridge

/** Missing/malformed fields (including an older binding without available) never grant access. */
internal class ClipboardStatus(
    available: Boolean? = null,
    enabled: Boolean? = null,
    val limit: Int = 0,
    val sent: Long = 0,
    val received: Long = 0,
    val rejected: Long = 0,
    val epoch: Long = 0,
    val grant: Long = 0,
) {
    val available = available == true && enabled != null && epoch > 0 &&
        (if (enabled) grant > 0 else grant == 0L) && (limit == 8192 || limit == 1_048_576)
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

/** One opt-in. Never reuse a listener, timestamp or queued text across grants. */
internal class ClipboardRequest(val epoch: Long) {
    @Volatile var cancelled = false
        private set
    var grant = 0L
        private set
    private var lastChange = Long.MAX_VALUE
    private var futureChange = Long.MIN_VALUE
    private var pending: String? = null

    fun canEnable(ready: Boolean, status: ClipboardStatus): Boolean =
        !cancelled && grant == 0L && ready && status.available && status.epoch == epoch && !status.enabled

    // Main looper: classification and late notifications can refer to an older primary clip.
    fun confirm(accepted: Boolean, status: ClipboardStatus, now: Long): Boolean {
        if (cancelled || grant != 0L || !accepted || !status.available ||
            !status.enabled || status.epoch != epoch) return false
        grant = status.grant
        lastChange = now
        return true
    }

    fun matches(status: ClipboardStatus): Boolean =
        !cancelled && status.available && status.enabled && status.epoch == epoch && status.grant == grant

    // Build the platform object before the final check, without holding a
    // monitor across encoding, a native call or the platform write.
    fun <T> deliver(
        status: ClipboardStatus,
        text: String,
        prepare: (String) -> T,
        current: () -> ClipboardStatus?,
        write: (T) -> Unit,
    ) {
        if (!matches(status) || !status.accepts(text)) return
        val data = prepare(text)
        if (matches(current() ?: return)) write(data)
    }

    fun newCopy(timestamp: Long, now: Long): Boolean {
        if (cancelled || timestamp <= lastChange || timestamp == futureChange) return false
        if (timestamp > now) {
            // Clock rollback: a later classification callback can repeat this
            // exact timestamp after the clock catches up. Don't advance the floor.
            futureChange = timestamp
            return false
        }
        lastChange = timestamp
        return true
    }

    // Only one control task per slot. Its closure holds this request, not the clipboard text.
    @Synchronized fun offer(text: String): Boolean {
        if (cancelled || grant == 0L) return false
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
