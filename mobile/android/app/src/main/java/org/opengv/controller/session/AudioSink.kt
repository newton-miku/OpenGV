package org.opengv.controller.session

import android.media.AudioAttributes
import android.media.AudioFormat
import android.media.AudioTrack
import org.json.JSONObject

/**
 * AudioStatus is metadata from the Go session: it says whether blocks were
 * decoded, never whether a particular device will play them. Rate and channels
 * come from the binding so the sink follows proto.AudioRate/AudioChannels
 * instead of hard-coding 48 kHz stereo on this side.
 */
internal data class AudioView(
    val enabled: Boolean, val ready: Boolean, val muted: Boolean,
    val rate: Int, val channels: Int, val blocks: Long, val dropped: Long, val queued: Int,
) {
    companion object {
        fun parse(raw: String): AudioView? = try {
            val j = JSONObject(raw)
            AudioView(
                enabled = j.optBoolean("enabled"), ready = j.optBoolean("ready"), muted = j.optBoolean("muted"),
                rate = j.optInt("rate", 48000).coerceIn(8000, 192000),
                channels = j.optInt("channels", 2).coerceIn(1, 2),
                blocks = j.optLong("blocks", 0).coerceAtLeast(0),
                dropped = j.optLong("dropped", 0).coerceAtLeast(0),
                queued = j.optInt("queued", 0).coerceAtLeast(0),
            )
        } catch (_: Exception) { null }
    }
}

/**
 * 48 kHz interleaved stereo PCM playback for the remote desktop track.
 *
 * Exactly one thread writes. write() blocks while the platform buffer is full,
 * which is the backpressure the caller needs; the Go queue already bounds a
 * stale backlog to 80 ms, so no second queue is built here.
 */
internal class AudioSink(rate: Int, channels: Int) {
    private val sampleRate = rate
    private val channelCount = channels
    private var track: AudioTrack? = null
    private var dead = false

    val playing: Boolean get() = track?.playState == AudioTrack.PLAYSTATE_PLAYING

    /** Creates and starts the track. False means this device cannot play; the caller must not pretend it can. */
    @Synchronized fun start(): Boolean {
        if (dead) return false
        if (track != null) return true
        if (sampleRate < 8000 || channelCount !in 1..2) return false
        val mask = if (channelCount == 2) AudioFormat.CHANNEL_OUT_STEREO else AudioFormat.CHANNEL_OUT_MONO
        val min = try {
            AudioTrack.getMinBufferSize(sampleRate, mask, AudioFormat.ENCODING_PCM_16BIT)
        } catch (_: Exception) { 0 }
        if (min <= 0) return false
        // At least two 10 ms blocks, never below the platform minimum.
        val bytes = maxOf(min, sampleRate * channelCount * 2 / 50)
        val built = try {
            AudioTrack.Builder()
                .setAudioAttributes(AudioAttributes.Builder()
                    .setUsage(AudioAttributes.USAGE_MEDIA)
                    .setContentType(AudioAttributes.CONTENT_TYPE_MUSIC)
                    .build())
                .setAudioFormat(AudioFormat.Builder()
                    .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
                    .setSampleRate(sampleRate)
                    .setChannelMask(mask)
                    .build())
                .setBufferSizeInBytes(bytes)
                .setTransferMode(AudioTrack.MODE_STREAM)
                .setPerformanceMode(AudioTrack.PERFORMANCE_MODE_LOW_LATENCY)
                .build()
        } catch (_: Exception) { null } ?: return false
        if (built.state != AudioTrack.STATE_INITIALIZED) { built.release(); return false }
        return try {
            built.play()
            track = built
            true
        } catch (_: IllegalStateException) {
            built.release()
            false
        }
    }

    /** False once the sink is gone or refused the block, so the pump can stop instead of spinning. */
    @Synchronized fun write(pcm: ByteArray): Boolean {
        if (pcm.isEmpty()) return true
        val t = track ?: return false
        return try { t.write(pcm, 0, pcm.size) > 0 } catch (_: Exception) { false }
    }

    @Synchronized fun pause() {
        val t = track ?: return
        try { t.pause(); t.flush() } catch (_: Exception) { /* already gone */ }
    }

    /** Session end or surface teardown: release the platform track, never keep it muted in the background. */
    @Synchronized fun release() {
        dead = true
        val t = track ?: return
        track = null
        try { t.pause(); t.flush() } catch (_: Exception) { /* already gone */ }
        try { t.release() } catch (_: Exception) { /* already gone */ }
    }
}