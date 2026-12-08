package org.opengv.controller.session

import android.os.Handler
import android.os.SystemClock
import mobileapi.Client

/** Single media looper: polling is nonblocking; decoder callbacks, lease teardown and status observations are serialized. */
internal class SessionMedia(
    private val client: Client, private val attempt: Long, private val lane: Handler,
    private val alive: () -> Boolean, private val update: (SessionViewState) -> Unit, private val exit: (String) -> Unit,
) {
    private var decoder: LiveDecoder? = null; private var output: OutputSurface? = null
    private var remote: SessionStatus? = null; private var previous: SessionViewState? = null
    private var failed = false; private var statusAt = 0L; private var deadline = 0L; private var waitingEpoch = -1L
    private fun active() = alive() && !failed
    fun refresh() { lane.post { if (active()) { statusAt = 0; schedule(0) } } }
    fun attach(sink: OutputSurface) {
        lane.post {
            if (!active()) { sink.finish(); return@post }
            output = sink
            decoder = LiveDecoder(lane, sink.surface, ::active, {
                client.nextFrame(attempt)?.let { frame ->
                    Picture(frame.epoch(), frame.timeUs(), frame.width(), frame.height(), frame.key(),
                        frame.data(), frame.sps(), frame.pps())
                }
            }, { e, pts -> client.submitted(attempt, e, pts) }, { e, pts -> client.rendered(attempt, e, pts) },
                { statusAt = 0; schedule(0) }, { end(VIDEO_FAILED) })
            statusAt = 0; schedule(0)
        }
    }
    private val poll = Runnable {
        if (active()) try { tick() } catch (_: Exception) { end(VIDEO_FAILED) } catch (_: LinkageError) { end(VIDEO_FAILED) }
    }
    private fun schedule(delay: Long) { lane.removeCallbacks(poll); if (active()) lane.postDelayed(poll, delay) }
    private fun tick() {
        val now = SystemClock.elapsedRealtime()
        if (now >= statusAt) { remote = SessionStatus.parse(client.status(attempt)); statusAt = now + 120 }
        val s = checkNotNull(remote)
        when (s.state) {
            "failed" -> { end(s.hint); return }
            "closed" -> { end(ENDED); return }
        }
        val d = decoder
        if (s.state == "streaming") {
            if (s.epoch > (d?.epoch ?: 0L)) d?.invalidate(s.epoch)
            d?.pump()
            if (d?.stalled(SystemClock.elapsedRealtime()) == true) { end(VIDEO_FAILED); return }
        }
        val view = SessionViewState(s, d?.epoch ?: 0L, d?.shown ?: false, d?.config?.width ?: 0, d?.config?.height ?: 0)
        if (s.state == "streaming" && !view.visible) {
            val e = maxOf(s.epoch, view.mediaEpoch)
            if (waitingEpoch != e) { waitingEpoch = e; deadline = now + 25_000 }
            if (now >= deadline) { end(VIDEO_FAILED); return }
        } else { waitingEpoch = -1; deadline = 0 }
        if (view != previous) { previous = view; update(view) }
        // If the transport rotated between Status and NextFrame, never roll back to the cached epoch.
        if (view.mediaEpoch > s.epoch) statusAt = 0
        schedule(if (s.state == "streaming" && d != null) 12 else 120)
    }
    private fun end(reason: String) {
        if (!active()) return
        failed = true; lane.removeCallbacks(poll); exit(reason)
    }
    fun close(done: () -> Unit) {
        lane.post {
            try { lane.removeCallbacks(poll); decoder?.invalidate(0) } catch (_: Exception) { /* best effort release */ }
            finally {
                decoder = null
                try { output?.finish() } catch (_: Exception) { /* already retired by the platform */ }
                finally { output = null; done() }
            }
        }
    }
    companion object {
        const val ENDED = "连接已结束"
        const val VIDEO_FAILED = "桌面画面不可用"
    }
}
