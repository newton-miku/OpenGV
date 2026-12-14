package com.opengv.controller.session

import java.util.Locale
import kotlin.math.roundToInt

data class StreamSample(
    val receivedFps: Int,
    val presentedFps: Int,
    val videoKbps: Int,
    val totalBytes: Long,
    val localMs: Int?,
    val submittedFps: Int,
    val decodedFps: Int,
) {
    val rate: String get() = if (videoKbps < 1000) "$videoKbps kbps"
        else String.format(Locale.US, "%.2f Mbps", videoKbps / 1000.0)
    val traffic: String get() = String.format(Locale.US, "%.2f MB", totalBytes / 1_000_000.0)
}

/** Main-thread counters. A screen/decoder change resets rates, not session traffic. */
internal class StreamMeter {
    private var start = -1L
    private var bytes = 0L
    private var total = 0L
    private var received = 0
    private var submitted = 0
    private var decoded = 0
    private var presented = 0
    private var delayMs = 0L

    fun reset(now: Long) {
        start = now
        received = 0
        submitted = 0
        decoded = 0
        presented = 0
        delayMs = 0
        bytes = 0
    }

    fun receive(size: Int) {
        received++
        bytes += size
        total += size
    }

    fun submit() { submitted++ }
    fun decode() { decoded++ }

    fun present(elapsedMs: Long) {
        presented++
        delayMs += elapsedMs.coerceAtLeast(0L)
    }

    fun sample(now: Long): StreamSample? {
        val elapsed = now - start
        if (start < 0 || elapsed < 1000) return null
        val result = StreamSample(
            (received * 1000.0 / elapsed).roundToInt(),
            (presented * 1000.0 / elapsed).roundToInt(),
            (bytes * 8.0 / elapsed).roundToInt(),
            total,
            if (presented > 0) (delayMs.toDouble() / presented).roundToInt() else null,
            (submitted * 1000.0 / elapsed).roundToInt(),
            (decoded * 1000.0 / elapsed).roundToInt(),
        )
        reset(now)
        return result
    }
}

/** A manual choice wins for this session only. Unknown networks keep the current policy. */
internal class SaverPolicy(private val mode: Int) {
    private var manual: Boolean? = null
    private var previous: Boolean? = null
    fun overrideForSession(enabled: Boolean) { manual = enabled }
    fun decide(cellular: Boolean, metered: Boolean, known: Boolean): Boolean {
        manual?.let { return it }
        if (known) previous = when (mode) {
            1 -> cellular
            2 -> metered
            else -> false
        }
        return previous ?: false
    }
}

/** One decision per sampling window. Low-motion desktops are not evidence of congestion. */
internal class PresentationPolicy {
    private var slow = 0
    private var stable = 0
    private var settling = 0

    fun reset() {
        slow = 0
        stable = 0
        settling = 2
    }

    fun next(sample: StreamSample, current: Int, ceiling: Int, eligible: Boolean): Int {
        if (!eligible) {
            reset()
            return current
        }
        if (settling > 0) {
            settling--
            return current
        }
        val received = sample.receivedFps
        val shown = sample.presentedFps
        val delay = sample.localMs
        val busy = received >= 15 && (shown * 4 < received * 3 || (delay != null && delay >= 85))
        val smooth = received >= 15 && shown * 10 >= received * 9 && delay != null && delay <= 40
        slow = if (busy && current > 0) slow + 1 else 0
        stable = if (smooth && current < ceiling) stable + 1 else 0
        val target = when {
            slow >= 3 -> current - 1
            stable >= 15 -> current + 1
            else -> return current
        }
        reset()
        return target
    }
}
