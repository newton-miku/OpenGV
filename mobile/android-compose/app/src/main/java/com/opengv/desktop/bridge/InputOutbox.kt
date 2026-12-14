package com.opengv.desktop.bridge

import java.util.concurrent.TimeUnit
import java.util.concurrent.locks.ReentrantLock
import kotlin.concurrent.withLock

internal class TextCommit(val value: String, val complete: (Boolean) -> Unit)
internal data class Edge(val kind: String, val p1: Long, val p2: Long, val epoch: Long, val text: TextCommit? = null)

/** Adjacent absolute positions replace each other; relative deltas add. A button or wheel
 * event must always follow the location at which it was generated. */
internal class InputOutbox(private val capacity: Int = 512) {
    private val lock = ReentrantLock()
    private val ready = lock.newCondition()
    private val pending = ArrayDeque<Edge>()

    fun offer(edge: Edge): Boolean = lock.withLock {
        val last = pending.lastOrNull()
        if (edge.kind == "relative" && last?.kind == "relative" && last.epoch == edge.epoch) {
            val x = last.p1 + edge.p1
            val y = last.p2 + edge.p2
            if (x in -32767L..32767L && y in -32767L..32767L) {
                pending.removeLast()
                if (x != 0L || y != 0L) pending.addLast(edge.copy(p1 = x, p2 = y))
                return true
            }
        }
        if (edge.kind == "move" && last?.kind == "move" && last.epoch == edge.epoch) {
            pending.removeLast()
        } else if (pending.size >= capacity) {
            // A release must not get stuck behind a flood of scroll/motion.
            if (edge.p2 != 0L || (edge.kind != "button" && edge.kind != "key")) return false
            val discard = pending.indexOfLast { it.kind == "wheel" || it.kind == "move" || it.kind == "relative" }
            if (discard < 0) return false
            pending.removeAt(discard)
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
            pending.mapNotNull { it.text }.also { pending.clear() }
        }
        cancelled.forEach { it.complete(false) }
    }
}
