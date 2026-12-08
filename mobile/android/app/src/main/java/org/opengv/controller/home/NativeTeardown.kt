package org.opengv.controller.home

import java.util.concurrent.Executor

/** The UI retires its lease synchronously; a native flush may wait for the old peer. */
internal class NativeTeardown<C : Any>(
    private val io: Executor,
    private val closeClient: (C) -> Unit,
    private val disconnectAttempt: (C, Long) -> Unit,
) {
    fun pause(lease: ForegroundLease<C>) {
        val retired = lease.pause() ?: return
        dispatch { closeClient(retired) }
    }

    fun disconnect(client: C, attempt: Long) {
        dispatch { disconnectAttempt(client, attempt) }
    }

    private fun dispatch(action: () -> Unit) {
        io.execute { try { action() } catch (_: Exception) { /* Already detached; never retry on a newer client. */ } }
    }
}
