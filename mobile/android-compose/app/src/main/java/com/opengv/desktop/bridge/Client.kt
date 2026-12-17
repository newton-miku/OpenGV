package com.opengv.desktop.bridge

import android.media.AudioAttributes
import android.media.AudioFormat
import android.media.AudioTrack
import mobileapi.Client as ApiClient
import mobileapi.Frame
import org.json.JSONObject
import java.util.concurrent.Executors

data class DisplaySnapshot(
    val epoch: Long,
    val presented: Boolean,
    val switchSupported: Boolean,
    val activeDisplay: Int,
    val displays: List<Pair<Int, String>>,
    val captureFPS10: Int,
    val encodeFPS10: Int,
)

/**
 * One desktop session on top of the mobileapi binding.
 *
 * The binding hands out a single frame at a time and only authorizes input once
 * the phone reports that frame as presented, so this class owns the whole receipt
 * chain: pump frames, acknowledge the queued picture, and turn the screen's
 * pointer and keyboard edges into wire input after the host accepted control.
 */
class Client private constructor(
    private val listener: Listener,
    private val api: ApiClient?,
    private val attempt: Long,
    val generation: Int,
    private val ownsApi: Boolean,
) {
    @Volatile private var running = true
    @Volatile private var epoch = 0L
    @Volatile private var presented = false
    @Volatile private var inputGrant = InputGrant()
    @Volatile private var confirmedGrant: InputGrant? = null
    @Volatile private var textInput = false
    @Volatile private var gameTag = ""
    @Volatile private var relativeEpoch = 0L
    private var target = qualityTarget(0, 0, false)
    @Volatile private var qualitySent = false
    @Volatile private var dropped = 0

    // 被控端上报的画质事实（状态快照里的字段）；界面据此显示实际生效的帧率与码率。
    @Volatile private var qSupported = false
    @Volatile private var qPending = false
    @Volatile private var qPeerMaxFps = 0
    @Volatile private var qPeerHz = 0
    @Volatile private var qAppliedKbps = 0
    @Volatile private var qAppliedFps = 0
    @Volatile private var qRequestedKbps = 0
    @Volatile private var qRequestedFps = 0

    private val outbox = InputOutbox(isCurrent = ::currentInput)
    // Background workers only. A down already past its grant check must finish
    // before native disable releases held input and the same epoch can reopen.
    private val inputWire = Any()
    private val control = Executors.newSingleThreadExecutor { r ->
        Thread(r, "ogv-control").apply { isDaemon = true }
    }

    private var pump: Thread? = null
    private var sender: Thread? = null
    @Volatile private var audioOn = false
    private var audioTrack: AudioTrack? = null
    private var audioThread: Thread? = null

    companion object {
        private const val KIND_MOVE = "move"
        private const val KIND_BUTTON = "button"
        private const val KIND_WHEEL = "wheel"
        private const val KIND_KEY = "key"

        private const val VK_SHIFT = 0x10L
        private const val VK_CTRL = 0x11L
        private const val VK_ALT = 0x12L
        private const val VK_WIN = 0x5BL

        private const val SAMPLE_RATE = 48000

        internal fun synthetic(listener: Listener, generation: Int) =
            Client(listener, null, 0L, generation, false)

        internal fun live(
            listener: Listener,
            api: ApiClient,
            attempt: Long,
            generation: Int,
            ownsApi: Boolean,
        ) = Client(listener, api, attempt, generation, ownsApi)
    }

    internal fun start(tier: Long) {
        target = qualityTarget(tier, 0, false)
        if (api == null) return
        pump = Thread({ pumpLoop() }, "ogv-pump").apply { isDaemon = true; start() }
        sender = Thread({ senderLoop() }, "ogv-input").apply { isDaemon = true; start() }
    }

    /** Demo source: the caller feeds complete access units. */
    fun feedSynthetic(gen: Long?, au: ByteArray?) {
        if (au == null || au.isEmpty()) return
        listener.onFrame(this, gen ?: generation.toLong(), 0, 0, true, au)
    }

    // Reject only the exact outstanding offer; release of held input can block.
    fun rejectFrame(e: Long, pts: Long) {
        val a = api ?: return
        try {
            control.execute { if (running) a.rejectFrame(attempt, e, pts) }
        } catch (_: java.util.concurrent.RejectedExecutionException) {
            // The session is already closing.
        }
    }

    /** The surface went away: stop sending input until the screen asks again. */
    fun invalidate(reason: String?) {
        setControl(false)
    }

    // Real link receipts are bound to the offered epoch and PTS, not to a poll interval.
    fun queued(e: Long, pts: Long): Boolean = running && (api?.submitted(attempt, e, pts) ?: true)
    fun rendered(e: Long, pts: Long): Boolean = running && (api?.rendered(attempt, e, pts) ?: true)

    /** Read the host's live screen list and switch receipt from the same epoch snapshot. */
    fun displaySnapshot(): DisplaySnapshot? {
        return try {
            val a = api ?: return null
            val o = JSONObject(a.status(attempt))
            val raw = o.optJSONArray("displays") ?: return null
            val screens = (0 until raw.length()).mapNotNull { i ->
                val display = raw.optJSONObject(i) ?: return@mapNotNull null
                val index = display.optInt("index", -1)
                if (index < 0) null else index to display.optString("label", "显示屏 ${index + 1}")
            }
            DisplaySnapshot(
                epoch = o.optLong("epoch", 0L),
                presented = o.optBoolean("presented", false),
                switchSupported = o.optBoolean("switchSupported", false),
                activeDisplay = o.optInt("activeDisplay", -1),
                displays = screens,
                captureFPS10 = if (o.optBoolean("videoRatesV1")) o.optInt("captureFPS10", 0) else -1,
                encodeFPS10 = if (o.optBoolean("videoRatesV1")) o.optInt("encodeFPS10", 0) else -1,
            )
        } catch (_: Throwable) { null }
    }

    /** Switching is host-authorized and epoch-bound; never trust a stale row tap. */
    fun switchDisplay(index: Int, expectedEpoch: Long, completed: (Boolean) -> Unit = {}) {
        val a = api
        val e = expectedEpoch
        if (a == null || index < 0 || e <= 0L || !running) { completed(false); return }
        try {
            control.execute {
                val ok = try { running && a.switchDisplay(attempt, e, index.toLong()) }
                    catch (t: Throwable) {
                        android.util.Log.w("OgvBridge", "switchDisplay threw: " + t.message)
                        false
                    }
                completed(ok && running)
            }
        } catch (_: java.util.concurrent.RejectedExecutionException) { completed(false) }
    }

    fun setControl(on: Boolean, completed: (Boolean) -> Unit = {}) {
        if (!on) {
            // Stop local offers first. Native SetInput(false) releases already written downs.
            inputGrant = InputGrant()
            outbox.clear()
        }
        val a = api
        if (a == null) { completed(running); return }
        val e = epoch
        if (e <= 0L || !running) {
            android.util.Log.i("OgvBridge", "setControl on=" + on + " rejected epoch=" + e + " running=" + running)
            completed(false); return
        }
        val grant = inputGrant
        try {
            control.execute {
                val ok = try {
                    synchronized(inputWire) { running && a.setInput(attempt, e, on) }
                } catch (_: Exception) { false }
                // A late enable receipt only updates its own grant. A status snapshot
                // alone cannot reopen input while SetInput(false) waits for the wire.
                if (on && ok) grant.epoch = e
                android.util.Log.i("OgvBridge", "setControl on=" + on + " epoch=" + e + " ok=" + ok + " epochNow=" + epoch + " presented=" + presented + " running=" + running)
                completed(ok && running && epoch == e && (!on || inputGrant === grant))
            }
        } catch (_: java.util.concurrent.RejectedExecutionException) {
            completed(false)
        }
    }

    // One FIFO for Unicode commits, key releases and subsequent Enter presses.
    fun sendText(expectedEpoch: Long, text: String, complete: (Boolean) -> Unit) {
        val grant = inputGrant
        if (api == null || !currentInput(expectedEpoch, grant) || !textInput ||
            text.isEmpty() || text.length > 4096 ||
            text.toByteArray().size > 4096 || !Charsets.UTF_8.newEncoder().canEncode(text) ||
            !outbox.offer(Edge("text", 0, 0, expectedEpoch, TextCommit(text, complete), grant))) {
            complete(false)
        }
    }

    fun supportsText() = textInput

    /** Local playback of the host's 48 kHz stereo stream; off until the user asks. */
    fun setAudio(on: Boolean) {
        val a = api ?: return
        val e = epoch
        if (e <= 0L) return
        control.execute {
            val ok = try {
                a.setAudio(attempt, e, on)
            } catch (t: Throwable) {
                android.util.Log.w("OgvBridge", "setAudio threw: " + t.message)
                false
            }
            android.util.Log.i("OgvBridge", "setAudio on=$on epoch=$e ok=$ok")
            if (ok && on) startAudioPump(a) else stopAudioPump()
        }
    }

    fun setAudioMuted(muted: Boolean) {
        val a = api ?: return
        val e = epoch
        if (e <= 0L) return
        control.execute {
            val ok = try {
                a.setAudioMuted(attempt, e, muted)
            } catch (t: Throwable) {
                android.util.Log.w("OgvBridge", "setAudioMuted threw: " + t.message)
                false
            }
            android.util.Log.i("OgvBridge", "setAudioMuted muted=$muted epoch=$e ok=$ok")
        }
    }

    /** 被控端实际应用的画质；空串表示这次会话还没拿到画质事实。 */
    fun qualityReady() = qSupported && !qPending && qualitySent && qAppliedFps > 0

    fun supportsQuality() = qSupported

    fun qualityStatus(): String {
        if (!qSupported && qAppliedFps == 0 && qPeerHz == 0) return ""
        return "{\"supported\":" + qSupported + ",\"pending\":" + qPending +
            ",\"peerMaxFps\":" + qPeerMaxFps + ",\"peerHz\":" + qPeerHz +
            ",\"appliedKbps\":" + qAppliedKbps + ",\"appliedFps\":" + qAppliedFps +
            ",\"requestedKbps\":" + qRequestedKbps + ",\"requestedFps\":" + qRequestedFps + "}"
    }

    fun audioStatus(): String = try {
        api?.audioStatus(attempt) ?: ""
    } catch (_: Throwable) {
        ""
    }

    internal fun clipboardReady(e: Long) =
        api != null && running && e > 0L && epoch == e && presented

    // Both switches run on the main looper. The native call only changes local
    // state, so off can invalidate a send currently waiting on the wire lock.
    internal fun enableClipboard(request: ClipboardRequest): Boolean = try {
        running && clipboardReady(request.epoch) && !request.cancelled &&
            api?.setClipboardSync(attempt, request.epoch, true) == true
    } catch (_: Throwable) { false }

    internal fun revokeClipboard(): Boolean = try {
        api?.setClipboardSync(attempt, 0L, false) == true
    } catch (_: Throwable) { false }

    internal fun sendClipboard(request: ClipboardRequest, text: String) {
        val a = api ?: return
        if (!clipboardReady(request.epoch) || !request.offer(text)) return
        try {
            control.execute {
                val latest = request.take() ?: return@execute
                // Encode off the UI thread and recheck the grant/byte ceiling at delivery.
                val status = clipboardStatus()
                if (!request.matches(status) || !status.accepts(latest)) return@execute
                if (!clipboardReady(request.epoch) || request.cancelled) return@execute
                try {
                    a.sendClipboardForGrant(attempt, request.epoch, request.grant, latest)
                } catch (_: Throwable) {
                    // Never retry a copy or log its contents.
                }
            }
        } catch (_: java.util.concurrent.RejectedExecutionException) {
            request.cancel()
        }
    }

    internal fun nextClipboard(request: ClipboardRequest): String = try {
        if (running && !request.cancelled)
            api?.nextClipboardForGrant(attempt, request.epoch, request.grant).orEmpty() else ""
    } catch (_: Throwable) {
        ""
    }

    internal fun clipboardStatus(): ClipboardStatus {
        val a = api ?: return ClipboardStatus()
        if (!running) return ClipboardStatus()
        return try {
            val o = JSONObject(a.clipboardStatus(attempt))
            ClipboardStatus(
                o.opt("available") as? Boolean, o.opt("enabled") as? Boolean,
                o.opt("limit") as? Int ?: 0, o.optLong("sent", 0L),
                o.optLong("received", 0L), o.optLong("rejected", 0L),
                epoch = o.optLong("epoch", 0L), grant = o.optLong("grant", 0L),
            )
        } catch (_: Throwable) { ClipboardStatus() }
    }

    @Synchronized
    fun configureQuality(tier: Long, mbps: Int, saver: Boolean) {
        target = qualityTarget(tier, mbps, saver)
        qualitySent = false
        qualityRevision++
        qualityAttempts = 0
        qualityRetryAt = 0L
    }

    fun currentGame(e: Long) = if (gameScene(e)) gameTag else ""

    fun gameScene(e: Long) = relativeEpoch == e && currentInput(e, inputGrant)

    fun relativeMove(e: Long, dx: Long, dy: Long) {
        if (gameScene(e)) offer("relative", dx, dy, e)
    }

    fun mouseMove(x: Long, y: Long) = offer(KIND_MOVE, x, y)

    fun mouseButton(button: Long, down: Boolean) {
        if (button !in 1L..3L) return
        offer(KIND_BUTTON, button, if (down) 1L else 0L)
    }

    fun wheel(step: Long) {
        if (step == 0L) return
        val delta = (step * 120L).coerceIn(-12000L, 12000L)
        offer(KIND_WHEEL, delta, 0L)
    }

    /** modifiers is a [Mods] flag mask; legacy virtual-key masks are mapped first. */
    fun key(code: Long, modifiers: Long, down: Boolean) {
        if (code < 1L || code > 255L) return
        val e = epoch
        val grant = inputGrant
        val mods = modifierList(Mods.normalize(modifiers.toInt()).toLong())
        if (down) {
            for (m in mods) offer(KIND_KEY, m, 1L, e, grant)
            offer(KIND_KEY, code, 1L, e, grant)
        } else {
            offer(KIND_KEY, code, 0L, e, grant)
            for (m in mods.asReversed()) offer(KIND_KEY, m, 0L, e, grant)
        }
    }

    fun close() {
        running = false
        outbox.clear()
        val a = api
        if (a != null) {
            try {
                a.disconnectAsync(attempt)
            } catch (_: Throwable) {
            }
            if (ownsApi) {
                try {
                    a.close()
                } catch (_: Throwable) {
                }
            }
        }
        stopAudioPump()
        control.shutdownNow()
    }

    private fun modifierList(flags: Long): List<Long> {
        val out = ArrayList<Long>(4)
        if (flags and Mods.CTRL.toLong() != 0L) out.add(VK_CTRL)
        if (flags and Mods.ALT.toLong() != 0L) out.add(VK_ALT)
        if (flags and Mods.SHIFT.toLong() != 0L) out.add(VK_SHIFT)
        if (flags and Mods.WIN.toLong() != 0L) out.add(VK_WIN)
        return out
    }

    private fun currentInput(edge: Edge) = currentInput(edge.epoch, edge.grant)

    private fun currentInput(e: Long, grant: InputGrant?) =
        running && presented && e > 0L && e == epoch && grant === confirmedGrant && grant === inputGrant

    private fun offer(kind: String, p1: Long, p2: Long, targetEpoch: Long = epoch, grant: InputGrant = inputGrant) {
        if (api == null || !running) return
        val edge = Edge(kind, p1, p2, targetEpoch, grant = grant)
        if (!outbox.offer(edge) && currentInput(edge)) {
            dropped++
            if (dropped == 1 || dropped % 200 == 0) {
                android.util.Log.w("OgvBridge", "input queue full, dropped=$dropped kind=" + edge.kind)
            }
        }
    }

    private fun senderLoop() {
        val a = api ?: return
        while (running) {
            val edge = try {
                outbox.poll()
            } catch (_: InterruptedException) {
                null
            } ?: continue
            val commit = edge.text
            val ok = try {
                synchronized(inputWire) {
                    when {
                        !currentInput(edge) -> false
                        commit != null -> textInput && a.sendText(attempt, edge.epoch, commit.value)
                        else -> a.input(attempt, edge.epoch, edge.kind, edge.p1, edge.p2)
                    }
                }
            } catch (_: Throwable) { false }
            if (commit != null) commit.complete(ok)
        }
    }

    private fun pumpLoop() {
        val a = api ?: return
        var lastState = -1L
        var lastDetail: String? = null
        var lastReason = ""
        var lastEpoch = -1L
        var lastPresented = false
        var lastInput = false
        while (running) {
            // Associate the status with the grant that was active BEFORE the poll.
            val grant = inputGrant
            val grantedEpoch = grant.epoch
            val raw = try {
                a.status(attempt)
            } catch (_: Throwable) {
                null
            }
            val o = if (raw == null) null else try {
                JSONObject(raw)
            } catch (_: Throwable) {
                null
            }
            if (o == null) {
                sleepQuiet(40)
                continue
            }
            val phase = o.optString("phase")
            val nextEpoch = o.optLong("epoch", 0L)
            val nextPresented = o.optBoolean("presented", false)
            val inputEnabled = o.optBoolean("inputEnabled", false)
            val confirmed = grant.takeIf {
                inputEnabled && nextPresented && nextEpoch > 0 && nextEpoch == grantedEpoch
            }
            if (epoch != nextEpoch || (confirmedGrant != null && confirmedGrant !== confirmed)) {
                // Go releases held input on a display or decode reset. Reservations
                // and unsent commits must not survive into the next grant.
                confirmedGrant = null
                outbox.clear()
            }
            epoch = nextEpoch
            presented = nextPresented
            confirmedGrant = confirmed
            textInput = o.optBoolean("textInputV1", false)
            gameTag = o.optString("gameTag", "")
            relativeEpoch = if (o.optBoolean("relativeMouse", false)) epoch else 0L
            qSupported = o.optBoolean("qualitySupported", false)
            qPending = o.optBoolean("qualityPending", false)
            qPeerMaxFps = o.optInt("peerMaxFps", 0)
            qPeerHz = o.optInt("peerHz", 0)
            qRequestedKbps = o.optInt("requestedKbps", 0)
            qRequestedFps = o.optInt("requestedFps", 0)
            val appliedKbps = o.optInt("appliedKbps", 0)
            val appliedFps = o.optInt("appliedFps", 0)
            if (appliedKbps != qAppliedKbps || appliedFps != qAppliedFps) {
                android.util.Log.i(
                    "OgvBridge",
                    "quality applied kbps=" + appliedKbps + " fps=" + appliedFps +
                        " requested=" + qRequestedKbps + "/" + qRequestedFps +
                        " peerHz=" + qPeerHz + " peerMaxFps=" + qPeerMaxFps,
                )
            }
            qAppliedKbps = appliedKbps
            qAppliedFps = appliedFps
            if (epoch != lastEpoch || presented != lastPresented || inputEnabled != lastInput) {
                android.util.Log.i("OgvBridge", "status epoch=" + epoch + " presented=" + presented + " input=" + inputEnabled + " state=" + o.optString("state"))
                lastEpoch = epoch; lastPresented = presented; lastInput = inputEnabled
            }
            val mapped = when (o.optString("state")) {
                "streaming" -> Bridge.STATE_STREAMING
                "failed" -> Bridge.STATE_FAILED
                "closed" -> Bridge.STATE_CLOSED
                "connecting" -> if (isWaiting(phase)) {
                    Bridge.STATE_WAITING_CONSENT
                } else {
                    Bridge.STATE_DIALING
                }
                else -> Bridge.STATE_DIALING
            }
            val detail = o.optString("message").ifBlank { null }
            val reason = o.optString("reason")
            if (mapped != lastState || detail != lastDetail || lastReason != reason) {
                lastState = mapped
                lastDetail = detail
                lastReason = reason
                listener.onState(mapped, detail, reason)
            }
            if (mapped == Bridge.STATE_STREAMING) {
                var pulled = 0
                while (running && pulled < 8) {
                    val f = try {
                        a.nextFrame(attempt)
                    } catch (_: Throwable) {
                        null
                    } ?: break
                    deliver(a, f)
                    pulled++
                }
                if (presented) pushQuality()
                if (pulled == 0) sleepQuiet(4)
            } else if (mapped == Bridge.STATE_FAILED || mapped == Bridge.STATE_CLOSED) {
                running = false
                outbox.clear()
            } else {
                sleepQuiet(60)
            }
        }
    }

    private fun isWaiting(phase: String): Boolean {
        if (phase.isEmpty()) return false
        return phase.contains("wait", true) || phase.contains("consent", true)
    }

    private fun deliver(a: ApiClient, f: Frame) {
        val data = try {
            f.data()
        } catch (_: Throwable) {
            null
        } ?: return
        if (data.isEmpty()) return
        val sps = try {
            f.sps()
        } catch (_: Throwable) {
            null
        }
        val pps = try {
            f.pps()
        } catch (_: Throwable) {
            null
        }
        val key = try {
            f.key()
        } catch (_: Throwable) {
            false
        }
        val au = if (key && sps != null && sps.isNotEmpty() && pps != null && pps.isNotEmpty()) {
            val out = ByteArray(sps.size + pps.size + data.size)
            System.arraycopy(sps, 0, out, 0, sps.size)
            System.arraycopy(pps, 0, out, sps.size, pps.size)
            System.arraycopy(data, 0, out, sps.size + pps.size, data.size)
            out
        } else {
            data
        }
        val e = try {
            f.epoch()
        } catch (_: Throwable) {
            epoch
        }
        val pts = try {
            f.timeUs()
        } catch (_: Throwable) {
            0L
        }
        if (e <= 0L || pts <= 0L || !running) return
        listener.onFrame(this, generation.toLong(), e, pts, key, au)
    }

    private var qualityRevision = 0L
    private var qualityAttempts = 0
    private var qualityRetryAt = 0L

    @Synchronized
    private fun pushQuality() {
        val a = api ?: return
        if (qualitySent || !presented || epoch <= 0L || !qSupported || qPending ||
            android.os.SystemClock.elapsedRealtime() < qualityRetryAt) return
        val (k, f) = target
        val e = epoch
        qualitySent = true
        val revision = qualityRevision
        try {
            control.execute {
                synchronized(this) {
                    if (revision != qualityRevision || !running) return@execute
                }
                val ok = try {
                    a.requestQuality(attempt, e, k.toLong(), f.toLong(), 0L)
                } catch (t: Throwable) {
                    android.util.Log.w("OgvBridge", "requestQuality threw: " + t.message)
                    false
                }
                if (!ok) synchronized(this) {
                    if (qualityRevision == revision && ++qualityAttempts < 3) {
                        qualityRetryAt = android.os.SystemClock.elapsedRealtime() + 750L
                        qualitySent = false
                    }
                }
                android.util.Log.i("OgvBridge", "requestQuality kbps=$k fps=$f epoch=$e ok=$ok")
            }
        } catch (_: java.util.concurrent.RejectedExecutionException) {
            // Session closed after the final presentation status was received.
        }
    }

    private fun startAudioPump(a: ApiClient) {
        if (audioThread != null) return
        val min = AudioTrack.getMinBufferSize(
            SAMPLE_RATE,
            AudioFormat.CHANNEL_OUT_STEREO,
            AudioFormat.ENCODING_PCM_16BIT,
        )
        val track = AudioTrack.Builder()
            .setAudioAttributes(
                AudioAttributes.Builder()
                    .setUsage(AudioAttributes.USAGE_MEDIA)
                    .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION)
                    .build(),
            )
            .setAudioFormat(
                AudioFormat.Builder()
                    .setSampleRate(SAMPLE_RATE)
                    .setChannelMask(AudioFormat.CHANNEL_OUT_STEREO)
                    .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
                    .build(),
            )
            .setBufferSizeInBytes(maxOf(min, SAMPLE_RATE * 4 / 5))
            .setTransferMode(AudioTrack.MODE_STREAM)
            .build()
        audioOn = true
        audioTrack = track
        try {
            track.play()
        } catch (t: Throwable) {
            android.util.Log.w("OgvBridge", "audio play failed: " + t.message)
        }
        audioThread = Thread({
            while (running && audioOn) {
                val pcm = try {
                    a.nextAudioPCM(attempt)
                } catch (_: Throwable) {
                    null
                }
                if (pcm == null || pcm.isEmpty()) {
                    sleepQuiet(10)
                    continue
                }
                try {
                    track.write(pcm, 0, pcm.size)
                } catch (_: Throwable) {
                }
            }
        }, "ogv-audio").apply { isDaemon = true; start() }
    }

    private fun stopAudioPump() {
        audioOn = false
        val t = audioThread
        audioThread = null
        try {
            t?.join(300)
        } catch (_: InterruptedException) {
        }
        val track = audioTrack
        audioTrack = null
        try {
            track?.stop()
        } catch (_: Throwable) {
        }
        track?.release()
    }

    private fun sleepQuiet(ms: Long) {
        try {
            Thread.sleep(ms)
        } catch (_: InterruptedException) {
        }
    }
}
