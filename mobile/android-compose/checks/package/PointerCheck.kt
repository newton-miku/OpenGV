import com.opengv.controller.session.HeldKeys
import com.opengv.controller.session.HeldMouseButtons
import com.opengv.controller.session.SaverPolicy
import com.opengv.controller.session.StreamMeter
import com.opengv.controller.session.StreamSample
import com.opengv.controller.session.hostRateLabel
import com.opengv.controller.session.PresentationPolicy
import com.opengv.desktop.bridge.qualityTarget
import com.opengv.desktop.bridge.QualityTarget
import com.opengv.controller.session.PhysicalMouse
import com.opengv.controller.session.RelativeMotion
import com.opengv.desktop.bridge.Edge
import com.opengv.desktop.bridge.InputOutbox

private fun checkPresentationWindows() {
    fun window(
        received: Int, shown: Int = received, late: Int = 0, ms: Long = 160, elapsed: Long = 1000,
    ): StreamSample {
        val meter = StreamMeter()
        meter.reset(0)
        repeat(received) { meter.receive(1000) }
        repeat(shown) {
            meter.submit()
            meter.decode()
            meter.present(if (it < late) ms else 12)
        }
        return checkNotNull(meter.sample(elapsed))
    }

    val clear = window(30)
    val loss = window(60, shown = 24)
    val spike = window(60, late = 1, ms = 6000)
    val tail = window(60, late = 4)
    val still = window(20, late = 2, elapsed = 1500)
    check(spike.localMs == 112 && spike.p95Ms == 12)
    check(tail.localMs == 22 && tail.p95Ms == 160)
    check(still.receivedFps == 13 && still.p95Ms == 160)

    // Feed each decision back as the active tier, as SessionActivity does.
    val policy = PresentationPolicy()
    var active = 2
    fun feed(sample: StreamSample, count: Int = 1, expect: Int = active, eligible: Boolean = true) {
        repeat(count) {
            val next = policy.next(sample, active, 2, eligible)
            check(next == expect) { "Window ${it + 1}/$count: $active -> $next, expected $expect; $sample" }
            active = next
        }
    }

    policy.reset()
    feed(window(4, shown = 1, late = 1), 30)
    feed(still, 10) // A stretched window can have a valid P95 even at low FPS.
    feed(loss, 2)
    feed(spike) // One old callback can inflate the mean without affecting P95.
    feed(clear)
    feed(loss, 2)
    feed(tail) // One bad tail cannot complete a short run of frame loss.
    feed(loss, 2)
    feed(window(0))
    feed(loss, 2)
    feed(loss, expect = 1)
    feed(window(4), 30) // A motionless desktop cannot prove recovery either.
    feed(clear, 14)
    feed(window(60, late = 4, ms = 100), 20) // Low mean, but not smooth.
    feed(tail, 4)
    feed(tail, 10, eligible = false)
    feed(tail, 6) // Two settling windows, then four independent tail warnings.
    feed(tail, expect = 0)
    feed(loss, 20)

    feed(clear, 14)
    feed(window(0))
    feed(clear, 14)
    feed(clear, 20, eligible = false)
    feed(clear, 2)
    feed(window(18), 14) // No P95 with fewer than 20 presentations.
    feed(window(18), expect = 1)
    feed(clear, 16)
    feed(clear, expect = 2)

    // Repeated failed upgrades: require 30 decision windows between attempts at tier 2,
    // whether qualityReady becomes true before the next sample or stays pending.
    for (pending in listOf(0, 3, 1)) {
        feed(loss, pending, eligible = false)
        feed(loss, 4)
        feed(loss, expect = 1)
        feed(clear, pending, eligible = false)
        feed(clear, 28) // Two settling windows, then 26 good ones after three bad ones.
        feed(clear, expect = 2)
    }

    // Explicit resets forget the previous upgrade. A high mean still works without P95.
    policy.reset()
    val delayed = window(18, late = 18)
    feed(delayed, 4)
    feed(delayed, expect = 1)
    feed(clear, 16)
    feed(clear, expect = 2)

    // Zero presentations with active input is a stall, not an idle desktop.
    val stalled = window(30, shown = 0)
    feed(stalled, 4)
    feed(stalled, expect = 1)
    feed(stalled, 4)
    feed(window(30, late = 30), expect = 0) // Both mean and P95 confirm continuing pressure.
}

private fun checkMouseSources() {
    val edges = mutableListOf<Int>()
    val buttons = HeldMouseButtons { button, down -> edges += if (down) button else -button }
    for (button in 1..2) {
        // A tap on the picture must not end a hold on the floating button.
        buttons.floating(button, true)
        buttons.gesture(button.toLong(), true)
        buttons.gesture(button.toLong(), false)
        check(edges == listOf(button))
        buttons.floating(button, false)
        check(edges == listOf(button, -button))
        edges.clear()

        // Reversing the order must also preserve a gesture drag.
        buttons.gesture(button.toLong(), true)
        buttons.floating(button, true)
        buttons.floating(button, false)
        check(edges == listOf(button))
        buttons.gesture(button.toLong(), false)
        check(edges == listOf(button, -button))
        edges.clear()
    }

    buttons.floating(1, true)
    buttons.mapped(-2, 1, false) // Invalid mapping IDs cannot release a floating button.
    check(edges == listOf(1))
    buttons.physical(1L, true)
    buttons.mapped(1, 1, true)
    buttons.floating(1, false)
    buttons.physical(1L, false)
    check(edges == listOf(1))
    buttons.mapped(1, 1, false)
    check(edges == listOf(1, -1))
    edges.clear()

    // Editor entry resets all holds. Later cancellation callbacks are harmless.
    buttons.floating(3, true)
    buttons.physical(3L, true)
    buttons.reset()
    buttons.floating(3, false)
    buttons.physical(3L, false)
    check(edges == listOf(3, -3))
}

fun main() {
    checkMouseSources()
    val directions = mutableListOf<Int>()
    val stick = com.opengv.controller.session.StickDirections { vk, pressed ->
        directions += if (pressed) vk else -vk
    }
    stick.update(.1f, .1f)
    check(directions.isEmpty())
    stick.update(0f, -1f)
    stick.update(1f, -1f)
    stick.update(1f, -1f)
    stick.update(-1f, 1f)
    stick.update(0f, 0f)
    check(directions == listOf(87, 68, -87, -68, 65, 83, -65, -83))
    val edges = mutableListOf<Int>()
    val keys = HeldKeys { vk, down -> edges += if (down) vk else -vk }
    keys.press(1, 59, 16)
    keys.press(1, 59, 16)
    keys.press(2, 60, 16)
    keys.press(1, 29, 65)
    keys.reset(1)
    check(edges == listOf(16, 65, -65))
    check(!keys.release(1, 29))
    keys.press(2, 30, 66)
    keys.reset()
    keys.reset()
    check(edges == listOf(16, 65, -65, 66, -66, -16))
    edges.clear()
    keys.press(3, 59, 16)
    keys.mapped(1, 87, 4, true)
    keys.mapped(2, 68, 0, true)
    keys.mapped(1, 87, 4, false)
    keys.mapped(3, 27, 5, true)
    keys.release(3, 59)
    keys.mapped(3, 27, 5, false)
    keys.reset()
    keys.mapped(2, 68, 0, false)
    check(edges == listOf(16, 87, 68, -87, 17, 27, -27, -16, -17, -68))
    println("Keyboard release and device removal checks passed")
    val cellular = SaverPolicy(1)
    check(!cellular.decide(false, true, true))
    check(cellular.decide(true, false, true))
    check(cellular.decide(false, false, false))
    check(!cellular.decide(false, false, true))
    val metered = SaverPolicy(2)
    check(metered.decide(false, true, true))
    metered.overrideForSession(false)
    check(!metered.decide(true, true, true))
    cellular.overrideForSession(true)
    check(cellular.decide(false, false, true) && cellular.decide(false, false, false))
    check(!SaverPolicy(0).decide(true, true, true))
    check(hostRateLabel(1439, 600) == "143.9 / 60.0 FPS")
    check(hostRateLabel(0, 0) == "0.0 / 0.0 FPS")
    check(hostRateLabel(-1, 0) == null && hostRateLabel(10, 10001) == null)
    val tails = StreamMeter()
    tails.reset(0)
    repeat(20) { tails.present((20 - it).toLong()) }
    check(tails.sample(1000)?.p95Ms == 19)
    repeat(19) { tails.present(100) }
    check(tails.sample(2000)?.p95Ms == null)
    repeat(512) { tails.present(99) }
    repeat(512) { tails.present(6) }
    check(tails.sample(3000)?.p95Ms == 6)
    val meter = StreamMeter()
    meter.reset(200)
    repeat(60) { meter.receive(2500) }
    repeat(57) { meter.submit() }
    repeat(54) { meter.decode() }
    repeat(48) { meter.present(12) }
    check(meter.sample(1199) == null)
    val sample = checkNotNull(meter.sample(1400))
    check(sample.receivedFps == 50 && sample.presentedFps == 40 && sample.localMs == 12)
    check(sample.videoKbps == 1000 && sample.rate == "1.00 Mbps")
    check(sample.submittedFps == 48 && sample.decodedFps == 45)
    val policy = PresentationPolicy()
    val lag = sample.copy(presentedFps = 20)
    val clear = sample.copy(presentedFps = 50)
    repeat(2) { check(policy.next(lag, 2, 2, true) == 2) }
    check(policy.next(clear, 2, 2, true) == 2)
    repeat(2) { check(policy.next(lag, 2, 2, true) == 2) }
    check(policy.next(lag, 2, 2, true) == 1)
    repeat(16) { check(policy.next(clear, 1, 2, true) == 1) }
    check(policy.next(clear, 1, 2, true) == 2)
    repeat(30) { check(policy.next(lag.copy(receivedFps = 4, presentedFps = 1), 2, 2, true) == 2) }
    repeat(30) { check(policy.next(lag, 2, 2, false) == 2) }
    repeat(4) { check(policy.next(clear.copy(localMs = 96), 1, 1, true) == 1) }
    check(policy.next(clear.copy(localMs = 96), 1, 1, true) == 0)
    repeat(25) { check(policy.next(lag, 0, 1, true) == 0) }
    repeat(15) { policy.next(clear, 1, 1, true).also { check(it == 1) } }
    meter.receive(3000)
    meter.reset(1700)
    val idle = checkNotNull(meter.sample(2700))
    check(idle.presentedFps == 0 && idle.localMs == null && idle.receivedFps == 0)
    check(idle.totalBytes == 153000L && idle.videoKbps == 0)
    check(qualityTarget(2, 0, false) == QualityTarget(45000, 144))
    check(qualityTarget(1, 4, true) == QualityTarget(1000, 15))
    check(qualityTarget(1, 4, false) == QualityTarget(4000, 60))
    check(qualityTarget(0, 0, false) == QualityTarget(2000, 30))
    checkPresentationWindows()
    println("Stream meter and quality checks passed")
    val seen = mutableListOf<Long>()
    val mouse = PhysicalMouse { button, down -> seen += if (down) button else -button }
    mouse.update(1, true)
    mouse.update(1, true) // duplicate Android button event
    mouse.update(3, true)
    mouse.update(2, false)
    mouse.update(6, true)
    mouse.reset()
    mouse.reset()
    mouse.update(1, false) // stale drag after losing focus
    mouse.update(8, true) // navigation button, not a host click
    check(seen == listOf(1L, 2L, -1L, 3L, -2L, -3L))
    check(mouse.scroll(.5f) == 0L && mouse.scroll(.75f) == 1L)
    check(mouse.scroll(Float.NaN) == 0L && mouse.scroll(-1.25f) == -1L)
    check(mouse.scroll(.75f) == 0L)
    mouse.reset()
    check(mouse.scroll(.5f) == 0L)

    val deltas = mutableListOf<Pair<Long, Long>>()
    val rel = RelativeMotion { x, y -> deltas += x to y }
    repeat(8) { rel.add(0.25f, -0.25f) }
    rel.add(Float.NaN, 4f)
    rel.add(0.75f, 0f)
    rel.reset()
    rel.add(0.5f, 0f)
    check(deltas == listOf(1L to -1L, 1L to -1L))
    val q = InputOutbox(4)
    fun move(x: Long, epoch: Long = 1) = Edge("move", x, x, epoch)
    val down = Edge("button", 1, 1, 1)
    val up = down.copy(p2 = 0)
    fun delta(x: Long, epoch: Long = 1) = Edge("relative", x, -x, epoch)
    repeat(10000) { check(q.offer(delta(1))) }
    check(q.offer(down) && q.offer(delta(-2)) && q.offer(delta(3)) && q.offer(up))
    check(List(4) { q.poll() } == listOf(delta(10000), down, delta(1), up))
    check(q.offer(delta(32767)) && q.offer(delta(1)) && q.offer(delta(2, 2)))
    check(List(3) { q.poll() } == listOf(delta(32767), delta(1), delta(2, 2)))
    check(q.offer(delta(7)) && q.offer(delta(-7)) && q.offer(up))
    check(q.poll() == up)
    repeat(10000) { check(q.offer(move(it.toLong()))) }
    check(q.offer(down))
    check(q.offer(move(21)) && q.offer(move(22)) && q.offer(up))
    check(listOf(q.poll(), q.poll(), q.poll(), q.poll()) == listOf(move(9999), down, move(22), up))
    check(q.offer(move(1)) && q.offer(move(2, 2)))
    check(q.poll() == move(1) && q.poll() == move(2, 2))
    check(q.offer(down))
    val wheel = Edge("wheel", 120, 0, 1)
    repeat(3) { check(q.offer(wheel)) }
    check(!q.offer(move(10)))
    check(q.offer(up))
    check(listOf(q.poll(), q.poll(), q.poll(), q.poll()) == listOf(down, wheel, wheel, up))
    check(q.offer(down))
    q.clear()
    check(q.poll() == null)
    println("Pointer and input queue checks passed")
}
