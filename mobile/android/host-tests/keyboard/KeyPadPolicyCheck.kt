package org.opengv.controller.session

/** Exercises the actual panel policy with a recording sink, never native/Windows input. */
fun main() {
    val gate = ControlGate()
    val recording = mutableListOf<Pair<Long, ControlEdge>>()
    var foreground = true
    fun panel(epoch: Long = gate.epoch) = KeyPadPolicy(epoch, { foreground && it == gate.epoch && gate.inputAllowed }) { e, edge ->
        recording.add(e to edge); true
    }
    val a = PadKey.letters.first()
    gate.observe(20, true, true)
    check(!panel().press(a, false) && recording.isEmpty()) // A remote claim is not consent.
    gate.acknowledge(20, true)
    val open = panel()
    fun expect(key: PadKey, shift: Boolean, vk: Long, upper: Boolean) {
        recording.clear(); check(open.press(key, shift))
        val expected = buildList {
            if (upper) add(ControlEdge("key", 0xA0, 1))
            add(ControlEdge("key", vk, 1)); add(ControlEdge("key", vk, 0))
            if (upper) add(ControlEdge("key", 0xA0, 0))
        }
        check(recording == expected.map { 20L to it }) { "Unexpected ${key.label} stroke: $recording" }
    }
    check(PadKey.letters.map { it.label }.joinToString("") == "abcdefghijklmnopqrstuvwxyz")
    PadKey.letters.forEachIndexed { i, key ->
        check(key.caption(false) == key.label && key.caption(true) == key.label.uppercase())
        expect(key, false, 65L + i, false); expect(key, true, 65L + i, true)
    }
    check(PadKey.digits.map { it.label }.joinToString("") == "1234567890")
    PadKey.digits.forEach { expect(it, true, 48L + it.label.toInt(), false) }
    val common = mapOf("空格" to 32L, "回车" to 13L, "退格" to 8L, "删除" to 46L, "Tab" to 9L, "Esc" to 27L,
        "←" to 37L, "↑" to 38L, "→" to 39L, "↓" to 40L)
    check(PadKey.editing.associate { it.label to it.vk } == common)
    PadKey.editing.forEach { expect(it, true, common.getValue(it.label), false) }
    println("PASS keyboard: 26 lower/26 shifted letters, 10 digits, 10 editing keys; exact ordered down/up edges")

    recording.clear(); open.close()
    check(!open.press(a, false) && recording.isEmpty()) // Dismissed while the same grant is still active.
    val revoked = panel(); gate.observe(20, true, false)
    check(!revoked.press(a, false)); gate.observe(20, true, true); gate.acknowledge(20, true)
    check(!revoked.press(a, false) && recording.isEmpty()) // Same epoch, fresh grant.
    val lostFrame = panel(); gate.observe(20, false, true); check(!lostFrame.press(a, false))
    gate.observe(20, true, true); gate.acknowledge(20, true)
    val old = panel(); val switching = panel(); gate.switchRequested(); check(!switching.press(a, false))
    gate.observe(21, true, true); gate.acknowledge(21, true); check(!old.press(a, false))
    val stopped = panel(); foreground = false; check(!stopped.press(a, false))
    check(recording.isEmpty())
    println("PASS isolation: no local grant, dismiss, revoke/regrant, picture loss, switching, new epoch and stop reject callbacks")

    foreground = true
    for (failAt in 1..4) {
        var calls = 0
        val failed = KeyPadPolicy(21, { it == gate.epoch && gate.inputAllowed }) { _, _ -> ++calls != failAt }
        check(!failed.press(a, true) && calls == failAt)
        check(!failed.press(a, false) && calls == failAt) // Never continue/retry after an edge rejection.
    }
    var calls = 0
    val interrupted = KeyPadPolicy(21, { it == gate.epoch && gate.inputAllowed }) { _, _ ->
        ++calls; gate.lock(); true
    }
    check(!interrupted.press(a, true) && calls == 1)
    println("PASS failure handling: static and mid-stroke gate checks; first rejected edge stops delivery without retry")
}
