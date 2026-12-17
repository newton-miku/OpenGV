package com.opengv.desktop.bridge

import java.util.concurrent.TimeUnit
import java.util.concurrent.locks.ReentrantLock
import kotlin.concurrent.withLock

internal class TextCommit(val value: String, val complete: (Boolean) -> Unit)

// A disable replaces the grant even when the next enable uses the same display epoch.
internal class InputGrant {
    @Volatile var epoch = 0L
}

internal data class Edge(
    val kind: String, val p1: Long, val p2: Long, val epoch: Long,
    val text: TextCommit? = null, val grant: InputGrant? = null,
)

/**
 * One FIFO, including releases. Normal offers stop at [capacity]. Each accepted
 * key/button down reserves one matching up, even after the sender polls it.
 * Only those ups can extend the FIFO, by at most 255 VKs and 3 mouse buttons.
 */
internal class InputOutbox(
    private val capacity: Int = 512,
    private val isCurrent: (Edge) -> Boolean = { true },
) {
    private companion object {
        const val MAX_HELD = 255 + 3 // mobilelive.heldInput, shared across input devices
    }

    private val lock = ReentrantLock()
    private val ready = lock.newCondition()
    private val pending = ArrayDeque<Edge>()
    private val reservedUps = HashSet<Edge>()

    fun offer(edge: Edge): Boolean = lock.withLock {
        // Recheck the local gate under the same lock as clear(), including after text encoding.
        if (!isCurrent(edge)) return false
        val last = pending.lastOrNull()?.takeIf { it.epoch == edge.epoch && it.grant === edge.grant }
        if (edge.kind == "relative" && last?.kind == "relative") {
            val x = last.p1 + edge.p1
            val y = last.p2 + edge.p2
            if (x in -32767L..32767L && y in -32767L..32767L) {
                pending.removeLast()
                if (x != 0L || y != 0L) pending.addLast(edge.copy(p1 = x, p2 = y))
                return true
            }
        }
        val keyOrButton = edge.kind == "key" || edge.kind == "button"
        val reserved = keyOrButton && edge.p2 == 0L && reservedUps.remove(edge)
        if (edge.kind == "move" && last?.kind == "move") {
            pending.removeLast()
        } else if (pending.size >= capacity) {
            if (!reserved) return false
            // Keep the scroll flood policy without deleting a drag position or relative delta.
            if (last?.kind == "wheel") pending.removeLast()
        }
        if (keyOrButton && edge.p2 == 1L) {
            // Exact kind, code and epoch. Duplicates share the native held bit.
            val up = edge.copy(p2 = 0L)
            if (reservedUps.size >= MAX_HELD && up !in reservedUps) return false
            reservedUps.add(up)
        }
        pending.addLast(edge)
        ready.signal()
        true
    }

    fun poll(): Edge? = lock.withLock {
        if (pending.isEmpty()) ready.await(120, TimeUnit.MILLISECONDS)
        pending.removeFirstOrNull()
    }

    fun clear() {
        val cancelled = lock.withLock {
            reservedUps.clear()
            pending.mapNotNull { it.text }.also { pending.clear() }
        }
        cancelled.forEach { it.complete(false) }
    }
}
