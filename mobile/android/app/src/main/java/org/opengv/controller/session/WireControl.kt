package org.opengv.controller.session

import android.os.Handler
import mobileapi.Client

/** Only this looper sends controls. JNI/network writes never block the Activity or MediaCodec callbacks. */
internal class WireControl(
    private val client: Client, private val attempt: Long, private val io: Handler, private val ui: Handler,
    private val open: () -> Boolean, private val rejected: (Long) -> Unit,
) {
    private val edges = EdgeBuffer()
    private var revision = 0L; private var epoch = 0L
    private var permit = false; private var scheduled = false

    @Synchronized private fun barrier(e: Long): Long {
        epoch = e; permit = false; edges.clear(); scheduled = false
        return ++revision
    }
    @Synchronized private fun current(token: Long) = open() && revision == token
    @Synchronized private fun allow(token: Long, value: Boolean) { if (current(token)) permit = value }
    private inline fun call(block: () -> Boolean): Boolean = try { block() }
        catch (_: Exception) { false } catch (_: LinkageError) { false }

    fun consent(e: Long, enabled: Boolean, done: (Boolean) -> Unit) {
        val token = barrier(e)
        io.post {
            if (!current(token)) return@post
            val ok = call { client.setInput(attempt, e, enabled) }
            allow(token, ok && enabled)
            answer(token) { done(ok) }
        }
    }

    fun switch(e: Long, index: Long, done: (Boolean) -> Unit) {
        val token = barrier(e)
        io.post {
            if (!current(token)) return@post
            // Even an unsuccessful switch leaves the user's local control off. Go releases held controls.
            call { client.setInput(attempt, e, false) }
            val ok = current(token) && call { client.switchDisplay(attempt, e, index) }
            answer(token) { done(ok) }
        }
    }

    fun abandon(e: Long) { barrier(e) } // Called on wire epoch change; Go has already revoked the old grant.

    /**
     * Quality is not an input edge: it must not clear the control grant, and it is sent once,
     * not queued. The receipt arrives asynchronously through the status fields.
     */
    fun quality(e: Long, kbps: Long, fps: Long, color: Long, done: (Boolean) -> Unit) {
        val token = synchronized(this) { revision }
        io.post {
            if (!current(token)) { ui.post { done(false) }; return@post }
            val ok = call { client.requestQuality(attempt, e, kbps, fps, color) }
            answer(token) { done(ok) }
        }
    }

    /**
     * Text is one message, not an input edge: it must not touch the edge buffer. It does need the
     * same grant as the keyboard plus the epoch that grant belongs to, so a revoked session never
     * types into the host behind the user's back.
     */
    fun text(e: Long, value: String, done: (Boolean) -> Unit) {
        val token = synchronized(this) { if (open() && permit && e == epoch) revision else -1L }
        if (token < 0L) { ui.post { done(false) }; return }
        io.post {
            if (!current(token)) { ui.post { done(false) }; return@post }
            val ok = call { client.sendText(attempt, e, value) }
            answer(token) { done(ok) }
        }
    }

    @Synchronized fun send(e: Long, edge: ControlEdge): Boolean {
        if (!open() || !permit || e != epoch) return false
        if (!edges.offer(edge)) { revoke(e, revision); return false }
        if (!scheduled) schedule(e, revision)
        return true
    }
    @Synchronized private fun schedule(e: Long, token: Long) {
        scheduled = true
        io.post {
            var count = 0
            while (count++ < 8) {
                val edge = synchronized(this) { if (current(token)) edges.pop() else null } ?: break
                if (!current(token)) return@post
                if (!call { client.input(attempt, e, edge.kind, edge.first, edge.second) }) {
                    revoke(e, token); return@post
                }
            }
            synchronized(this) {
                if (current(token)) { scheduled = false; if (edges.any()) schedule(e, token) }
            }
        }
    }
    @Synchronized private fun revoke(e: Long, failedToken: Long) {
        if (!current(failedToken)) return
        val token = barrier(e)
        io.post {
            if (current(token)) { call { client.setInput(attempt, e, false) }; answer(token) { rejected(e) } }
        }
    }
    private fun answer(token: Long, cb: () -> Unit) { ui.post { if (current(token)) cb() } }

    fun close(done: () -> Unit) {
        barrier(0)
        io.post {
            try { call { client.disconnect(attempt); true } } finally { done() }
        }
    }
}
