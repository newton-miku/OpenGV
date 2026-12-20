package com.opengv.controller.account

// Offline JVM check: compile with data/AccountDirectory{Records,Policy,Http}.kt,
// data/AccountQr{Login,Preview}.kt and kotlinx-coroutines-core-jvm. No broker or Android.
import java.time.Instant
import java.util.Base64
import java.util.ArrayDeque
import java.util.concurrent.CountDownLatch
import java.util.concurrent.RejectedExecutionException
import java.util.concurrent.TimeUnit
import kotlin.concurrent.thread

private fun check(ok: Boolean, message: String) {
    if (!ok) throw AssertionError(message)
}

private fun sample(size: Int, seed: Int) =
    Base64.getUrlEncoder().withoutPadding().encodeToString(ByteArray(size) { (seed + it).toByte() })

private const val ORIGIN = "https://unit.invalid:9443"
private val id = sample(16, 3)
private val payload = "OpenGV:qr-login:v1:$id"
private val bearer = sample(32, 1)
private val review = sample(32, 7)

private class Rig {
    val jobs = ArrayDeque<() -> Unit>()
    var live = true
    var fresh = true
    var expirations = 0
    var now = 1_000_000L
    val calls = mutableListOf<Pair<QrAction, String>>()
    var duringRequest: () -> Unit = {}
    var response: QrReply = QrReply(emptyMap(), 0)
    val session = QrLoginSession(ORIGIN) { origin, token, action, request, proof ->
        check(origin == ORIGIN && token == bearer && request == id, "only configured origin and original login")
        check(proof == (if (action == QrAction.INSPECT) null else review), "bind decision to inspected request")
        calls += action to request
        duringRequest()
        response
    }.apply { install(bearer) }
    fun open(background: (() -> Unit) -> Unit = { jobs.addLast(it) }) = session.open(
        background = background,
        current = { live },
        now = { now },
        canInspect = { fresh },
        sessionExpired = { expirations++ },
    )
    val flow = open()
    val input = flow.step.value as QrStep.Input

    fun drain() {
        while (jobs.isNotEmpty()) jobs.removeFirst().invoke()
    }

    fun capture(from: QrStep.Input = input): QrStep.Camera {
        flow.capture(from)
        return flow.step.value as QrStep.Camera
    }

    fun inspect(): QrStep.Target {
        response = inspectResponse()
        flow.inspect(input, payload)
        drain()
        return flow.step.value as QrStep.Target
    }

    fun verified(): QrStep.Target {
        flow.verify(inspect(), true)
        return flow.step.value as QrStep.Target
    }

    fun failed(problem: QrProblem) {
        check((flow.step.value as QrStep.Failed).problem == problem, "unexpected problem")
    }
}

private fun inspectResponse(name: String = "书房电脑", left: Long = 120_000L): QrReply {
    return QrReply(
        mapOf(
            "deviceName" to name,
            "expiresAt" to Instant.ofEpochMilli(2_000_000L + left).toString(),
            "reviewToken" to review,
        ),
        2_000_000L,
    )
}

private fun inputAndDecision() {
    check(qrRequestId(payload) == id, "canonical request id")
    for (i in 0..payload.length) {
        val typed = QrInput(payload.take(i))
        check(!typed.invalid && typed.value == payload.take(i) && typed.complete == (i == payload.length),
            "only complete canonical payload enables inspection")
    }
    check(QrInput(payload).toString().contains(payload).not(), "input cannot print payload")
    val draft = QrInput(payload.dropLast(1))
    val typo = QrInput(draft.value + "B", draft)
    check(typo.invalid && !typo.complete && typo.value == draft.value, "one typo preserves only the partial draft")
    check(QrInput(typo.value + payload.last(), typo).complete, "corrected last character enables review")
    check(QrInput(payload + "x", QrInput(payload)).value.isEmpty(), "a bad edit clears a completed code")
    check(QrInput(payload + "x", draft).value.isEmpty(), "a bad paste must not yield a truncated code")
    for (bad in listOf("", "012345", id, "https://unit.invalid/$payload", " $payload", "$payload\n",
        "$payload=", "$payload?origin=https://other.invalid", payload.dropLast(1) + "B",
        payload.replace("v1", "v2"), payload.replace("OpenGV", "opengv"), "OpenGV:qr-login:v1:$bearer",
        "$payload\u0000", "$payload\r\n", payload + "A".repeat(20000), payload.dropLast(1) + "\u202e")) {
        val r = Rig()
        val rejected = QrInput(bad)
        check(rejected.value.isEmpty() && !rejected.complete, "no rejected text or truncated paste")
        r.flow.inspect(r.input, bad)
        check(r.jobs.isEmpty(), "invalid QR causes no I/O")
        r.failed(QrProblem.INVALID)
    }

    val rig = Rig()
    check(rig.flow.step.value is QrStep.Input && rig.jobs.isEmpty(), "opening is inert")
    rig.flow.inspect(rig.input, payload)
    check(rig.flow.step.value is QrStep.Working && rig.jobs.size == 1, "inspect is explicit and async")
    rig.response = inspectResponse()
    rig.drain()
    val target = rig.flow.step.value as QrStep.Target
    check(target.name == "书房电脑" && rig.calls == listOf(QrAction.INSPECT to id), "target shown after inspect")
    rig.flow.inspect(rig.input, payload)
    rig.flow.decide(QrStep.Target(target.name, target.until), approve = true)
    rig.flow.decide(target, approve = true)
    check(rig.jobs.isEmpty(), "cannot approve without checking, repeat inspection or use foreign target")
    rig.flow.verify(target, true)
    val checked = rig.flow.step.value as QrStep.Target
    rig.flow.verify(checked, false)
    val unchecked = rig.flow.step.value as QrStep.Target
    rig.flow.decide(checked, true)
    rig.flow.decide(QrStep.Target(target.name, target.until, true), true)
    check(rig.jobs.isEmpty() && !unchecked.verified, "unchecking invalidates stale callbacks, no forged consent")
    rig.flow.verify(unchecked, true)
    val confirmed = rig.flow.step.value as QrStep.Target
    check(confirmed.until == target.until, "verification never extends TTL")
    rig.flow.decide(confirmed, approve = true)
    rig.flow.decide(confirmed, approve = false)
    check(rig.jobs.size == 1, "double tap queues one decision")
    rig.response = QrReply(mapOf("code" to "012345"), 0)
    rig.drain()
    val approved = rig.flow.step.value as QrStep.Approved
    check(approved.code == "012345" && approved.name == target.name, "leading-zero code shown")
    check(rig.calls.last().first == QrAction.APPROVE, "approve is explicit")
    rig.flow.decide(target, approve = false)
    check(rig.calls.size == 2 && rig.jobs.isEmpty(), "decision cannot replay")
    check(!approved.toString().contains(approved.code) && !target.toString().contains(target.name),
        "default display omits code and name")
    rig.now = approved.until
    rig.flow.expire()
    rig.failed(QrProblem.GONE)

    val reject = Rig()
    reject.response = inspectResponse("会议室")
    reject.flow.inspect(reject.input, payload)
    reject.drain()
    val rejectTarget = reject.flow.step.value as QrStep.Target
    reject.response = QrReply(emptyMap(), 0)
    reject.flow.decide(rejectTarget, approve = false)
    reject.drain()
    check(reject.flow.step.value === QrStep.Rejected, "reject is terminal")
    check(reject.calls.map { it.first } == listOf(QrAction.INSPECT, QrAction.REJECT), "reject wire order")
}

// Windows go-qrcode.Medium output for the deterministic sample(16, 3) above.
// 29 modules per row, most significant module first, quiet zone excluded.
private val desktopQr = """
    1fdc367f 1046ca41 1746285d 17547d5d 1756d65d 1053de41 1fd5557f 00114b00
    117caaf9 1abb9471 0efab555 17253c19 1bf49b8e 160fe675 08d460ad 19037e5b
    0ede0084 122bdd77 04ecf905 012b6c90 1ff9c3f3 001b5518 1fd8f355 104fad19
    1750a3f1 1748d20d 17492a2b 104ecfbb 1fdbe952
""".trim().split(Regex("\\s+")).map { it.toInt(16) }

private fun previewReader() {
    fun frame(turns: Int = 0, damaged: Boolean = false, tilted: Boolean = false): IntArray {
        // An off-centre 3px/module QR in a rectangular thumbnail, not a cropped grid.
        return IntArray(160 * 120) { i ->
            val px = i % 160
            val py = i / 160
            var x = (px - 22 + if (tilted) py / 20 else 0) / 3 - 4
            var y = (py - 4) / 3 - 4
            repeat(turns) {
                val old = x
                x = 28 - y
                y = old
            }
            val dark = x in 0..28 && y in 0..28 && desktopQr[y] and (1 shl (28 - x)) != 0
            if (dark xor (damaged && x == 28 && y == 28)) 0xff252722.toInt() else 0xffedeeee.toInt()
        }
    }
    for (turns in 0..3) {
        check(qrFromPreview(160, 120, frame(turns)) == payload, "read Windows QR at quarter turn $turns")
    }
    check(qrFromPreview(160, 120, frame(tilted = true)) == payload, "read a slightly skewed preview")
    check(qrFromPreview(160, 120, frame(damaged = true)) == null, "never guess a damaged request ID")
    val image = frame()
    val pair = IntArray(320 * 120) { image[it / 320 * 160 + it % 160] }
    check(qrFromPreview(320, 120, pair) == null, "ambiguous frame rejected")
    check(qrFromPreview(64, 64, IntArray(64 * 64)) == null, "blank frame")
    check(qrFromPreview(160, 121, image) == null && qrFromPreview(769, 64, IntArray(769 * 64)) == null,
        "bound dimensions before decoding")
}

// The input is generated by checks/qr-vectors.go, not by the login service.
// ImageIO is only for this desktop JVM test, not a dependency of the APK.
private fun desktopVectors() {
    repeat(256) { index ->
        val (expected, encoded) = readln().split(' ')
        val png = Base64.getDecoder().decode(encoded)
        val image = javax.imageio.ImageIO.read(png.inputStream())
        check(image.width == 148 && image.height == 148, "desktop QR geometry")
        val source = image.getRGB(0, 0, 148, 148, null, 0, 148)
        fun verify(turns: Int, tilted: Boolean) {
            val size = if (tilted) 111 else 148
            val w = size + 32
            val h = size + 8
            val pixels = IntArray(w * h) { i ->
                var x = i % w - 17 + if (tilted) i / w / 20 else 0
                var y = i / w - 4
                if (x !in 0 until size || y !in 0 until size) return@IntArray -1
                repeat(turns) {
                    val previous = x
                    x = size - 1 - y
                    y = previous
                }
                source[(y * 148 / size) * 148 + x * 148 / size]
            }
            check(qrFromPreview(w, h, pixels) == expected, "desktop QR $index rotation=$turns tilt=$tilted")
        }
        repeat(4) { verify(it, false) }
        verify(index % 4, true)
    }
    println("PASS: 256 desktop QR images, four rotations and a skewed thumbnail each.")
}

private fun cameraLifecycle() {
    val r = Rig()
    val first = r.capture()
    r.flow.pause()
    r.flow.pause()
    check(r.flow.step.value === first, "empty handoff survives camera pause and stop")
    r.flow.photo(first, null)
    val cancelled = r.flow.step.value as QrStep.Input
    check(cancelled.issue == null && cancelled.scanned.isEmpty(), "cancel is not an error")
    val second = r.capture(cancelled)
    r.flow.photo(first) { error("stale camera callback") }
    check(r.jobs.isEmpty() && r.flow.step.value === second, "old capture cannot fill new attempt")
    r.flow.cameraUnavailable(second)
    val manual = r.flow.step.value as QrStep.Input
    check(manual.issue == QrScanIssue.NO_CAMERA, "system camera unavailable offers manual input")
    for (bad in listOf<() -> String?>({ null }, { "https://unit.invalid/$payload" }, { error(bearer) })) {
        r.flow.photo(r.capture(r.flow.step.value as QrStep.Input), bad)
        r.drain()
        val retry = r.flow.step.value as QrStep.Input
        check(retry.issue == QrScanIssue.UNREADABLE && retry.scanned.isEmpty(), "only a canonical QR can fill")
    }
    val photo = r.capture(r.flow.step.value as QrStep.Input)
    r.flow.photo(photo) { payload }
    r.flow.photo(photo) { error("duplicate result") }
    check(r.jobs.size == 1 && r.flow.step.value is QrStep.Decoding, "one background decode")
    r.drain()
    val scanned = r.flow.step.value as QrStep.Input
    check(scanned.scanned == payload && payload !in scanned.toString() && r.calls.isEmpty(), "scan only fills")
    r.flow.inspect(r.input, payload)
    check(r.jobs.isEmpty(), "earlier input cannot submit scan")
    r.response = inspectResponse()
    r.flow.inspect(scanned, scanned.scanned)
    r.drain()
    check(r.flow.step.value is QrStep.Target && r.calls.size == 1, "explicit inspection still required")
    r.flow.pause()
    check(r.flow.step.value === QrStep.Closed, "review cleared on pause")

    val decoding = Rig()
    decoding.flow.photo(decoding.capture()) { decoding.flow.pause(); payload }
    decoding.drain()
    check(decoding.flow.step.value === QrStep.Closed && decoding.calls.isEmpty(), "discard late decode")
    val signedOut = Rig()
    val pending = signedOut.capture()
    signedOut.session.clear()
    signedOut.flow.photo(pending) { payload }
    check(signedOut.flow.step.value === QrStep.Closed && signedOut.jobs.isEmpty(), "retired camera is inert")
}

private fun malformedAndErrors() {
    val good = inspectResponse()
    for (bad in listOf(
        good.fields + ("reviewToken" to bearer), good.fields + ("reviewToken" to "short"),
        good.fields - "deviceName", good.fields + ("origin" to "https://other.invalid"),
        good.fields + ("expiresAt" to "bad"), good.fields + ("deviceName" to "PC\u202e"),
        good.fields + ("deviceName" to "PC\n"), good.fields + ("deviceName" to " "),
        good.fields + ("deviceName" to "台".repeat(43)), good.fields + ("deviceName" to "PC $bearer"),
        good.fields + ("deviceName" to review), good.fields + ("deviceName" to "\ud800"),
    )) {
        val r = Rig()
        r.response = QrReply(bad, good.serverMillis)
        r.flow.inspect(r.input, payload)
        r.drain()
        r.failed(QrProblem.UNKNOWN)
    }
    for (code in listOf("12345", "1234567", "１２３４５６", "01234a", "123456\n")) {
        val r = Rig()
        r.flow.decide(r.verified(), true)
        r.response = QrReply(mapOf("code" to code), 0)
        r.drain()
        r.failed(QrProblem.UNKNOWN)
    }
    for ((status, problem) in listOf(
        400 to QrProblem.INVALID, 401 to QrProblem.SESSION, 403 to QrProblem.BLOCKED, 404 to QrProblem.UNAVAILABLE,
        409 to QrProblem.LIMIT,
        405 to QrProblem.UNAVAILABLE, 410 to QrProblem.GONE, 429 to QrProblem.BUSY,
        307 to QrProblem.UNKNOWN, 500 to QrProblem.UNKNOWN, 0 to QrProblem.UNKNOWN,
    )) {
        val r = Rig()
        r.duringRequest = { if (status == 0) error(bearer) else throw qrHttpFailure(status) }
        r.flow.inspect(r.input, payload)
        r.drain()
        r.failed(problem)
        check(r.expirations == (if (status == 401) 1 else 0), "only a current 401 retires login")
        check(bearer !in problem.hint && r.calls.size == 1, "no error echoes or retries")
    }
}

private fun expiryAndRetirement() {
    for (left in listOf(-1000L, 500L, 121_001L)) {
        val r = Rig()
        r.response = inspectResponse(left = left)
        r.flow.inspect(r.input, payload)
        r.drain()
        r.failed(QrProblem.GONE)
    }
    for (whenExpired in 0..2) {
        val r = Rig()
        val shown = r.verified()
        check(shown.until - r.now == 119_000L, "conservative Date rounding")
        if (whenExpired == 0) r.now = shown.until
        r.flow.decide(shown, true)
        if (whenExpired == 1) r.now = shown.until
        r.duringRequest = { r.now = shown.until }
        r.response = QrReply(mapOf("code" to "000123"), 0)
        r.drain()
        r.failed(QrProblem.GONE)
        check(r.calls.size == (if (whenExpired == 2) 2 else 1), "expired action not dispatched")
    }
    for (inFlight in listOf(false, true)) {
        for (stop in 0..2) {
            val r = Rig()
            r.flow.decide(r.verified(), true)
            val end: () -> Unit = {
                when (stop) {
                    0 -> r.live = false
                    1 -> r.flow.close()
                    else -> r.session.clear()
                }
            }
            if (inFlight) r.duringRequest = end else end()
            r.response = QrReply(mapOf("code" to "012345"), 0)
            r.drain()
            check(r.flow.step.value === QrStep.Closed, "retired review must not publish")
            check(r.calls.size == (if (inFlight) 2 else 1), "no late dispatch")
            check(runCatching { r.session.install(bearer) }.isFailure, "no reuse of native login")
        }
    }
}

private fun reviewLifecycle() {
    val stale = Rig()
    stale.flow.inspect(stale.input, payload)
    stale.fresh = false
    stale.drain()
    stale.failed(QrProblem.REFRESH)
    check(stale.calls.isEmpty(), "recheck directory freshness when work actually starts")

    for (logout in listOf(false, true)) {
        val r = Rig()
        val target = r.verified()
        r.fresh = false
        r.now += 61_000L
        r.flow.decide(target, true)
        r.response = QrReply(mapOf("code" to "000007"), 0)
        r.drain()
        check((r.flow.step.value as QrStep.Approved).code == "000007", "inspected target keeps its own TTL")
        if (logout) r.session.clear() else r.flow.pause()
        check(r.flow.step.value === QrStep.Closed, "background or sign-out clears approval immediately")
    }

    val queued = Rig()
    queued.flow.decide(queued.verified(), true)
    val replacement = queued.open()
    queued.drain()
    check(queued.flow.step.value === QrStep.Closed && queued.calls.size == 1, "replacement drops queued approval")
    replacement.pause()
    check(replacement.step.value === QrStep.Closed, "background closes manual entry")

    val rejected = Rig().open { throw RejectedExecutionException() }
    rejected.inspect(rejected.step.value as QrStep.Input, payload)
    check((rejected.step.value as QrStep.Failed).problem == QrProblem.BUSY, "failed enqueue cannot hang")
}

private fun inFlightReplacement() {
    val r = Rig()
    val started = CountDownLatch(1)
    val release = CountDownLatch(1)
    r.duringRequest = {
        started.countDown()
        check(release.await(5, TimeUnit.SECONDS), "timed out waiting for replacement")
        throw qrHttpFailure(401)
    }
    r.flow.inspect(r.input, payload)
    val send = r.jobs.removeFirst()
    val worker = thread(isDaemon = true) { send() }
    try {
        check(started.await(5, TimeUnit.SECONDS), "inspection did not start")
        r.flow.close()
        expectDirectoryRefusal(r, DirectoryActionProblem.BUSY)
        val next = r.open()
        next.inspect(next.step.value as QrStep.Input, payload)
        r.drain()
        check((next.step.value as QrStep.Failed).problem == QrProblem.BUSY, "do not overlap active transport")
    } finally {
        release.countDown()
        worker.join(5000)
    }
    check(!worker.isAlive && r.calls.size == 1 && r.expirations == 0, "late 401 cannot retire a new review")
    r.response = inspectResponse()
    r.duringRequest = {}
    val latest = r.open()
    latest.inspect(latest.step.value as QrStep.Input, payload)
    r.drain()
    check(latest.step.value is QrStep.Target && r.calls.size == 2, "transport released without an auto-retry")
}

private fun expectDirectoryRefusal(r: Rig, expected: DirectoryActionProblem) {
    val error = runCatching {
        r.session.directoryRequest { _, _ -> throw AssertionError("unexpected device action") }
    }.exceptionOrNull()
    check((error as? DirectoryActionFailure)?.problem == expected, "directory action refused: $expected")
}

private fun remoteLogoutAndQr() {
    val target = "123456789"
    check(deviceRemovalUri(ORIGIN, target).toASCIIString() == "$ORIGIN/v1/devices/$target",
        "fixed path on the original TLS service")
    for ((origin, device) in listOf("http://unit.invalid" to target, "$ORIGIN/path" to target,
        ORIGIN to "012345678", ORIGIN to "$target/extra", ORIGIN to "$target?x")) {
        val error = runCatching { deviceRemovalUri(origin, device) }.exceptionOrNull()
        check((error as? DirectoryActionFailure)?.problem == DirectoryActionProblem.STALE, "invalid device endpoint")
    }
    checkDeviceRemovalStatus(204)
    for ((status, expected) in mapOf(
        401 to DirectoryActionProblem.SESSION, 403 to DirectoryActionProblem.BLOCKED,
        404 to DirectoryActionProblem.STALE, 429 to DirectoryActionProblem.LIMITED,
        200 to DirectoryActionProblem.UNKNOWN, 302 to DirectoryActionProblem.UNKNOWN,
        500 to DirectoryActionProblem.UNKNOWN, -1 to DirectoryActionProblem.UNKNOWN,
    )) {
        val error = runCatching { checkDeviceRemovalStatus(status) }.exceptionOrNull()
        check((error as? DirectoryActionFailure)?.problem == expected, "only 204 confirms removal")
    }
    val r = Rig()
    r.verified()
    expectDirectoryRefusal(r, DirectoryActionProblem.BUSY)
    r.flow.close()
    r.session.directoryRequest { service, token ->
        check(service == ORIGIN && token == bearer, "directory and QR share the original login")
        expectDirectoryRefusal(r, DirectoryActionProblem.BUSY)
        val overlapping = r.open()
        overlapping.inspect(overlapping.step.value as QrStep.Input, payload)
        r.drain()
        check((overlapping.step.value as QrStep.Failed).problem == QrProblem.BUSY && r.calls.size == 1,
            "no QR request during remote logout")
        overlapping.close()
    }
    r.session.clear()
    expectDirectoryRefusal(r, DirectoryActionProblem.SESSION)
}

private fun directoryProfile() {
    val hidden = mapOf("uuid" to "hidden", "nicMAC" to "hidden", "lastActiveIP" to "hidden", "token" to "hidden")
    val fields = hidden + mapOf("type" to "desktop", "os" to "windows", "osVersion" to "11",
        "cpu" to "Fixture CPU", "gpu" to "Fixture GPU", "memoryMiB" to 16384, "motherboard" to "Example")
    val profile = checkNotNull(DirectoryProfile.read { key ->
        check(key !in hidden, "unexpected access to a private field")
        fields[key]
    })
    check(profile.rows == listOf("系统" to "Windows 11", "CPU" to "Fixture CPU", "显卡" to "Fixture GPU",
        "物理内存" to "16 GiB", "设备类型" to "台式机", "主板" to "Example"), "hardware display projection")
    check(DirectoryProfile.read(hidden::get) == null, "legacy and private fields stay hidden")
    val invalid = mapOf("memoryMiB" to -1, "type" to "unknown", "gpu" to "a".repeat(129),
        "os" to "invalid\ntext", "cpu" to "cpu\u202Efake")
    check(DirectoryProfile.read(invalid::get) == null, "noncanonical labels are not displayed")
    val partial = DirectoryProfile.read(mapOf("memoryMiB" to 16001L)::get)
    check(partial?.rows == listOf("物理内存" to "16001 MiB"), "partial update has no earlier hardware")
    val phone = DirectoryDevice("123456789", "Phone", true)
    val pc = DirectoryDevice("234567891", "PC", false, profile)
    check(runCatching { DirectorySnapshot("alice", phone.id, listOf(phone.copy(profile = profile), pc)) }.isFailure,
        "a shared profile is never accepted for this phone")
    val old = DirectorySnapshot("alice", phone.id, listOf(phone, pc))
    val current = DirectorySnapshot("alice", phone.id, listOf(phone, pc.copy(profile = null)))
    check(old.devices.last().profile != null && current.devices.last().profile == null, "sharing withdrawal")
}

private fun directoryBinding() {
    val page = Any()
    val jobs = ArrayDeque<() -> Unit>()
    var now = 100L
    val conn = object : DirectoryConnection {
        override fun login(username: String, password: String) {}
        override fun devices() = DirectorySnapshot("alice", "123456789", listOf(DirectoryDevice("123456789", "Phone", true)))
        override fun removeDevice(target: String) = error("unexpected remote logout")
        override fun connectDirectory(target: String): Long = error("unexpected desktop connection")
        override fun logout() {}
        override fun close() {}
    }
    val policy = AccountDirectoryPolicy<DirectoryConnection>({ jobs.addLast(it) }, {}, { now })
    policy.attach(page)
    check(policy.qrClient(page, 0) == null, "signed-out is inert")
    policy.login(page, 0, ORIGIN, "alice", "test-only") { conn }
    jobs.removeFirst().invoke()
    val v = policy.state().version
    check(policy.qrClient(page, v) === conn && policy.qrClient(Any(), v) == null, "bound to visible page")
    now = policy.state().validUntil
    check(policy.qrClient(page, v) == null, "stale directory cannot start review")
    policy.refresh(page, v)
    check(!policy.qrCurrent(page, v), "refresh ends old review")
    jobs.removeFirst().invoke()
    policy.qrSessionExpired(page, v)
    check(policy.state().phase == DirectoryPhase.READY, "late 401 cannot sign out a replacement")
    policy.qrSessionExpired(page, policy.state().version)
    jobs.removeFirst().invoke()
    check(policy.state().phase == DirectoryPhase.SIGNED_OUT, "current 401 retires authority")
}

fun main(args: Array<String>) {
    inputAndDecision()
    previewReader()
    if ("--desktop-vectors" in args) desktopVectors()
    cameraLifecycle()
    malformedAndErrors()
    expiryAndRetirement()
    reviewLifecycle()
    inFlightReplacement()
    remoteLogoutAndQr()
    directoryProfile()
    directoryBinding()
    println("PASS: account QR preview, input, review, lifecycle, concurrency, expiry and login isolation.")
}
