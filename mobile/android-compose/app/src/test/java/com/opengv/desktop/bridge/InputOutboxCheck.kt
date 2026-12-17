package com.opengv.desktop.bridge

// Standalone JVM check. Compile with InputOutbox.kt, then run InputOutboxCheckKt.
private val w = Edge("key", 87, 1, 1)
private val a = Edge("key", 65, 1, 1)
private val left = Edge("button", 1, 1, 1)
private fun Edge.up() = copy(p2 = 0)

private fun releasedAfterPoll() {
    val q = InputOutbox(2)
    check(q.offer(w) && q.poll() == w)
    check(q.offer(a) && q.offer(a.up()))
    check(!q.offer(left) && !q.offer(left.up()))
    check(!q.offer(w.up().copy(epoch = 2)))
    check(q.offer(w.up()))
    check(!q.offer(w.up()) && !q.offer(w))
    check(List(3) { q.poll() } == listOf(a, a.up(), w.up()))
    check(q.offer(w) && q.offer(w.up()))
    check(q.poll() == w && q.poll() == w.up())
}

private fun rapidRepress() {
    val q = InputOutbox(3)
    check(q.offer(w) && q.offer(w.up()) && q.offer(w))
    check(q.offer(w.up()) && !q.offer(w.up()))
    check(List(4) { q.poll() } == listOf(w, w.up(), w, w.up()))
}

private fun releaseOrder() {
    val q = InputOutbox(5)
    val ctrl = Edge("key", 17, 1, 1)
    val delta = Edge("relative", 5, 0, 1)
    val move = Edge("move", 73, 12, 1)
    val replies = mutableListOf<Boolean>()
    val text = Edge("text", 0, 0, 1, TextCommit("hello") { replies += it })
    check(q.offer(ctrl) && q.offer(w) && q.offer(delta) && q.offer(left) && q.offer(move))
    check(q.offer(move.copy(p1 = 99)))
    check(q.offer(left.up()) && q.offer(w.up()) && q.offer(ctrl.up()))
    val expected = listOf(ctrl, w, delta, left, move.copy(p1 = 99), left.up(), w.up(), ctrl.up())
    check(List(expected.size) { q.poll() } == expected)

    check(q.offer(w) && q.offer(text) && q.offer(a) && q.offer(a.up()) && q.offer(delta))
    check(q.offer(delta) && q.offer(w.up()))
    check(q.poll() == w && replies.isEmpty())
    q.poll()!!.text!!.complete(true)
    check(List(4) { q.poll() } == listOf(a, a.up(), delta.copy(p1 = 10), w.up()))
    check(replies == listOf(true))
}

private fun boundedReservations() {
    val q = InputOutbox(1)
    val downs = (1L..255L).map { w.copy(p1 = it) } + (1L..3L).map { left.copy(p1 = it) }
    for (edge in downs) check(q.offer(edge) && q.poll() == edge)
    // No unbounded growth across epochs, even if the sender drains every down.
    check(!q.offer(w.copy(epoch = 2)))
    check(q.offer(w)) // duplicate down does not buy a second release
    for (edge in downs) check(q.offer(edge.up()))
    repeat(10_000) { check(!q.offer(w.up()) && !q.offer(w)) }
    check(q.poll() == w)
    for (edge in downs) check(q.poll() == edge.up())
    check(q.poll() == null)
}

private fun clearAndRearm() {
    val old = InputGrant()
    val fresh = InputGrant()
    var active: InputGrant? = old
    val q = InputOutbox(1) { it.grant === active }
    val replies = mutableListOf<Boolean>()
    val text = Edge("text", 0, 0, 1, TextCommit("cancel") { replies += it }, old)
    val held = w.copy(grant = old)
    check(q.offer(held) && q.poll() == held)
    check(q.offer(text))
    active = null
    q.clear()
    q.clear()
    check(!q.offer(held) && !q.offer(text))
    active = old
    val button = left.copy(grant = old)
    check(q.offer(button) && !q.offer(held.up()) && q.offer(button.up()))
    check(q.poll() == button && q.poll() == button.up())
    active = fresh
    val next = w.copy(grant = fresh)
    check(q.offer(next) && !q.offer(held.up()) && q.offer(next.up()))
    check(q.poll() == next && q.poll() == next.up())
    check(replies == listOf(false))

    val motion = InputOutbox(2)
    for (kind in listOf("move", "relative")) {
        val first = Edge(kind, 3, 4, 1, grant = old)
        val second = first.copy(grant = fresh)
        check(motion.offer(first) && motion.offer(second))
        check(motion.poll() == first && motion.poll() == second)
    }
}

fun main() {
    releasedAfterPoll()
    rapidRepress()
    releaseOrder()
    boundedReservations()
    clearAndRearm()
    println("Input outbox release checks passed")
}
