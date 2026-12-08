package org.opengv.controller.session

import java.nio.file.Files
import java.nio.file.Path

/** No Android runtime, devices, JNI, network or codec here. Assertions are for production policy only. */
fun main(args: Array<String>) {
    val wide = checkNotNull(VideoRect.fit(1000, 1000, 1600, 900))
    check(wide == VideoRect(0, 219, 1000, 562))
    check(wide.point(500f, 218.99f, false) == null && wide.point(500f, 781f, false) == null)
    check(wide.point(0f, 219f, false) == PointerPosition(0, 0))
    check(wide.point(999f, 780f, false) == PointerPosition(65535, 65535))
    check(wide.point(-99f, 1100f, true) == PointerPosition(0, 65535))
    check(wide.point(Float.NaN, 0f, true) == null)
    val tall = checkNotNull(VideoRect.fit(801, 600, 600, 800))
    check(tall == VideoRect(175, 0, 450, 600))
    check(tall.point(174.9f, 10f, false) == null && tall.point(625f, 10f, false) == null)
    check(VideoRect.fit(0, 1, 1, 1) == null && VideoRect.fit(1, 1, 8192, 2)?.point(.5f, .5f, false) == PointerPosition(0, 0))
    println("PASS viewport: fitted pixels, letterbox rejection, captured drag, bounds, invalid values")

    val gate = ControlGate()
    gate.observe(11, false, true); gate.acknowledge(11, true); check(!gate.inputAllowed)
    gate.observe(11, true, true); check(!gate.inputAllowed); gate.acknowledge(10, true); check(!gate.inputAllowed)
    gate.acknowledge(11, true); check(gate.inputAllowed)
    gate.switchRequested(); check(!gate.eligible && !gate.inputAllowed); gate.switchRejected(10); check(!gate.eligible)
    gate.switchRejected(11); check(gate.eligible && !gate.inputAllowed)
    gate.observe(12, false, false); gate.acknowledge(11, true); check(!gate.eligible && !gate.inputAllowed)
    gate.observe(12, true, false); check(!gate.inputAllowed); gate.acknowledge(12, true); check(!gate.inputAllowed)
    gate.observe(12, true, true); check(gate.inputAllowed); gate.observe(12, true, false); check(!gate.inputAllowed)
    gate.observe(12, true, true); check(!gate.inputAllowed); gate.acknowledge(12, true); gate.observe(12, false, true)
    check(!gate.inputAllowed); gate.observe(12, true, true); check(!gate.inputAllowed)
    check(SessionText.hint("failed", "untrusted body with bearer secret") == SessionText.FAILED)
    check(SessionText.hint("failed", "授权处理中，正在协商网络连接…") == SessionText.FAILED)
    check(SessionText.hint("failed", "对方已拒绝本次协助") == "对方已拒绝本次协助")
    println("PASS consent: no remote-only enable, stale callbacks, failed switch, new epoch, revocation, loss; safe exit hints")

    val queue = EdgeBuffer(4); val down = ControlEdge("button", 1, 1); val up = ControlEdge("button", 1, 0)
    fun move(x: Long) = ControlEdge("move", x, 42)
    repeat(80) { check(queue.offer(move(it.toLong()))) }; check(queue.offer(down)); check(queue.offer(move(99))); check(queue.offer(up))
    check(!queue.offer(ControlEdge("key", 0x41, 1)))
    check(listOf(queue.pop(), queue.pop(), queue.pop(), queue.pop()) == listOf(move(79), down, move(99), up))
    check(!queue.any()); check(queue.offer(up)); queue.clear(); check(queue.pop() == null)
    println("PASS input FIFO: replace adjacent movement only, retain all ordered edges, reject overflow, clear on barrier")

    val ledger = PresentationLedger(3)
    check(!ledger.takeOutput(1) && !ledger.takeCallback(1)); ledger.queued(1); check(!ledger.takeCallback(1))
    check(ledger.takeOutput(1) && !ledger.takeOutput(1)); check(!ledger.takeCallback(1)); ledger.requested(1)
    check(!ledger.takeCallback(2)); check(ledger.takeCallback(1) && !ledger.takeCallback(1))
    (2L..5L).forEach { ledger.queued(it); ledger.requested(it) }; check(!ledger.takeOutput(2) && !ledger.takeCallback(2))
    ledger.reset(); check(!ledger.takeCallback(5) && !ledger.takeOutput(5))
    println("PASS receipts: no invented presentation, duplicate/unknown/expired PTS rejected, destruction clears receipts")

    val progress = RenderProgress(10_000)
    progress.submitted(1, 0); check(!progress.stalled(90_000)) // First-ever render has a separate epoch startup timeout.
    progress.rendered(1, 90_001); check(!progress.stalled(1_000_000)) // Idle desktop has no outstanding obligation.
    progress.submitted(2, 1_000_000); progress.submitted(3, 1_009_999); check(!progress.stalled(1_009_999))
    progress.rendered(1, 1_009_999); progress.rendered(99, 1_009_999); check(progress.stalled(1_010_000)) // Neither repeat nor unknown PTS buys time.
    progress.rendered(2, 1_010_010); check(!progress.stalled(1_020_009) && progress.stalled(1_020_010))
    progress.rendered(3, 1_020_020); check(!progress.stalled(2_000_000)); progress.submitted(4, 2_000_000)
    progress.reset(); check(!progress.stalled(3_000_000)); progress.rendered(4, 3_000_000); check(!progress.stalled(4_000_000))
    progress.submitted(5, 4_000_000); progress.submitted(6, 4_000_001); progress.rendered(5, 4_000_005)
    check(progress.stalled(4_010_005)) // Pre-first-frame pipeline backlog starts the post-render timer at the first actual callback.
    println("PASS render progress: actual submitted-but-unpresented stalls; idle desktop, duplicate/unknown callbacks and old epochs cannot fake progress")

    val sps = byteArrayOf(0, 0, 0, 1, 0x67, 0x42, 0, 0x1e, 0x22)
    val pps = byteArrayOf(0, 0, 0, 1, 0x68, 0xce.toByte())
    val data = byteArrayOf(0, 0, 0, 1, 0x65)
    fun picture(e: Long = 4, t: Long = 1, w: Long = 160, h: Long = 96, k: Boolean = true, b: ByteArray? = data,
                s: ByteArray? = sps, p: ByteArray? = pps) = Picture(e, t, w, h, k, b, s, p)
    val c = checkNotNull(picture().config)
    check(c.accepts(picture(k = false, s = null, p = null))); check(c.accepts(picture(s = sps.copyOfRange(1, sps.size))))
    check(!c.accepts(picture(w = 192)))
    check(!c.accepts(picture(s = sps.clone().also { it[it.lastIndex] = 0x12 })))
    fun reject(f: () -> Unit) { check(runCatching(f).isFailure) }
    reject { picture(e = 0) }; reject { picture(t = 0) }; reject { picture(w = 1) }; reject { picture(w = 8193) }; reject { picture(w = 8192, h = 8192) }
    reject { picture(b = null) }; reject { picture(b = byteArrayOf()) }; reject { picture(b = ByteArray(Picture.MAX_BYTES + 1)) }
    reject { picture(s = null) }; reject { picture(s = pps) }; reject { picture(s = byteArrayOf(0, 0, 0, 1)) }
    reject { picture(p = pps.clone().also { it[4] = 0xe8.toByte() }) }; reject { picture(k = false, s = sps, p = null) }
    println("PASS AVC metadata: IDR-only CSD, Annex-B normalization, caps, F bit, invalid/changed configuration")

    if (args.isNotEmpty()) {
        require(args.size == 1)
        fun hex(value: String): ByteArray? {
            if (value == "null") return null
            require(value.length % 2 == 0)
            return ByteArray(value.length / 2) { i -> value.substring(i * 2, i * 2 + 2).toInt(16).toByte() }
        }
        val stream = Files.readAllLines(Path.of(args.single())).map { row ->
            val x = row.split('\t'); check(x.size == 8)
            Picture(29, x[1].toLong(), x[2].toLong(), x[3].toLong(), x[4].toBooleanStrict(), hex(x[7]), hex(x[5]), hex(x[6]))
        }
        val settings = checkNotNull(stream.first().config)
        check(stream.size >= 8 && stream.first().key && stream.drop(1).all { !it.key && it.config == null })
        check(stream.all(settings::accepts)); check(stream.zipWithNext().all { (a, b) -> a.pts < b.pts })
        println("PASS read-only bridge trace: ${stream.size} actual AUs, ${stream.count { it.key }} IDR, ${stream.count { !it.key }} dependent, ${settings.width}x${settings.height}; packet/config policy only")
    }
    println("HOST POLICY ONLY; no JNI, MediaCodec execution, presented pixels, device, emulator or live endpoint tested.")
}
