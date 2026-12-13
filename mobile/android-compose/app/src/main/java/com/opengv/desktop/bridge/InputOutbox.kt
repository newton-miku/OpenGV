package com.opengv.desktop.bridge

import java.util.concurrent.TimeUnit
import java.util.concurrent.locks.ReentrantLock
import kotlin.concurrent.withLock

internal data class Edge(val kind: String, val p1: Long, val p2: Long, val epoch: Long)

/** Only adjacent absolute positions are interchangeable. A button or wheel
 * event must always follow the location at which it was generated. */
internal class InputOutbox(private val capacity: Int = 512) {
    private val lock = ReentrantLock()
    private val ready = lock.newCondition()
    private val pending = ArrayDeque<Edge>()

    fun offer(edge: Edge): Boolean = lock.withLock {
        val last = pending.lastOrNull()
        if (edge.kind == "move" && last?.kind == "move" && last.epoch == edge.epoch) {
            pending.removeLast()
        } else if (pending.size >= capacity) {
            // A release must not get stuck behind a flood of scroll/motion.
            if (edge.p2 != 0L || (edge.kind != "button" && edge.kind != "key")) return false
            val discard = pending.indexOfLast { it.kind == "wheel" || it.kind == "move" }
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

    fun clear() = lock.withLock { pending.clear() }
}
