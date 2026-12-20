package com.opengv.controller.account

import java.time.Instant
import java.util.Base64
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicReference
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow

private const val QR_PREFIX = "OpenGV:qr-login:v1:"
private const val QR_TTL_MS = 120_000L
internal val qrPayloadLength = QR_PREFIX.length + 22
private val idChars = Regex("[A-Za-z0-9_-]*")

// Permit partial keyboard input, but don't retain arbitrary clipboard contents, URLs
// or even a valid code followed by extra data. Submission always re-parses the whole code.
internal fun qrInputCandidate(text: String): Boolean = when {
    text.length >= qrPayloadLength -> qrRequestId(text) != null
    text.length <= QR_PREFIX.length -> QR_PREFIX.startsWith(text)
    else -> text.startsWith(QR_PREFIX) && idChars.matches(text.substring(QR_PREFIX.length))
}

// A single mistyped character need not erase a long, incomplete manual draft.
// Never retain a truncated paste, a previously complete code or the rejected text.
internal class QrInput(text: String = "", previous: QrInput? = null) {
    private val accepted = qrInputCandidate(text)
    val invalid: Boolean = !accepted
    val value: String = when {
        accepted -> text
        previous != null && !previous.complete && text.length == previous.value.length + 1 &&
            text.startsWith(previous.value) -> previous.value
        else -> ""
    }
    val complete: Boolean = accepted && value.length == qrPayloadLength
}

// Scanner text is not a URI. Even trailing whitespace and non-canonical pad bits are invalid.
internal fun qrRequestId(text: String): String? {
    if (text.length != qrPayloadLength || !text.startsWith(QR_PREFIX)) return null
    return text.substring(QR_PREFIX.length).takeIf { rawBase64Url(it, 16) }
}

private fun rawBase64Url(value: String, size: Int): Boolean {
    if (value.length != (size * 8 + 5) / 6) return false
    val raw = try { Base64.getUrlDecoder().decode(value) } catch (_: IllegalArgumentException) { return false }
    return raw.size == size && Base64.getUrlEncoder().withoutPadding().encodeToString(raw) == value
}

// Same printable categories as the broker. No bidi overrides, newlines or private-use characters.
private val printableName = Regex("""[\p{L}\p{M}\p{N}\p{P}\p{S} ]+""")
private fun validQrName(name: String) =
    name.toByteArray(Charsets.UTF_8).size in 1..128 && name == name.trim() &&
        '\ufffd' !in name && printableName.matches(name)

internal enum class QrAction(val path: String) { INSPECT("inspect"), APPROVE("approve"), REJECT("reject") }

internal enum class QrProblem(val hint: String) {
    INVALID("识别码格式不正确。请导入电脑二维码中的完整 OpenGV 识别码。"),
    SESSION(DirectoryMessage.EXPIRED),
    BLOCKED(DirectoryMessage.BLOCKED),
    REFRESH("设备目录已过期。请返回刷新设备，再导入识别码。"),
    UNAVAILABLE("此服务未开放扫码登录，请在电脑上使用密码登录。"),
    LIMIT("已达登录设备上限，请先退出不再使用的设备。"),
    GONE("申请已失效或已处理，请在电脑上重新获取二维码。"),
    BUSY("操作过于频繁，请稍后再试。"),
    UNKNOWN("未能确认结果。请在电脑上取消本次申请，检查网络后重新获取二维码。"),
}

internal class QrFailure(val problem: QrProblem) : Exception()

internal fun qrHttpFailure(status: Int) = QrFailure(when (status) {
    400 -> QrProblem.INVALID
    401 -> QrProblem.SESSION
    403 -> QrProblem.BLOCKED
    404, 405 -> QrProblem.UNAVAILABLE
    409 -> QrProblem.LIMIT
    410 -> QrProblem.GONE
    429 -> QrProblem.BUSY
    else -> QrProblem.UNKNOWN
})

// Plain classes rather than data classes: no generated toString/copy for sensitive values.
internal class QrReply(val fields: Map<String, String>, val serverMillis: Long)

internal enum class QrScanIssue { NO_CAMERA, UNREADABLE }

internal sealed class QrStep {
    class Input(val scanned: String = "", val issue: QrScanIssue? = null) : QrStep()
    class Camera : QrStep()
    class Decoding : QrStep()
    class Working(val reading: Boolean) : QrStep()
    class Target(val name: String, val until: Long, val verified: Boolean = false) : QrStep()
    class Approved(val name: String, val until: Long, val code: String) : QrStep()
    object Rejected : QrStep()
    class Failed(val problem: QrProblem) : QrStep()
    object Closed : QrStep()
}

// One instance per native login. The UI never gets the account bearer or review credential.
internal class QrLoginSession(
    private val origin: String,
    private val post: (String, String, QrAction, String, String?) -> QrReply,
) {
    @Volatile private var bearer: String? = null
    private var retired = false
    private val sending = AtomicBoolean()
    private val active = AtomicReference<QrLoginFlow?>()

    private inline fun <T> serialized(busy: () -> Exception, action: () -> T): T {
        if (!sending.compareAndSet(false, true)) throw busy()
        try {
            return action()
        } finally {
            sending.set(false)
        }
    }

    // Also exclude a review awaiting user confirmation and a dismissed request still in flight.
    fun <T> directoryRequest(request: (String, String) -> T): T =
        serialized({ DirectoryActionFailure(DirectoryActionProblem.BUSY) }) {
            if (active.get() != null) throw DirectoryActionFailure(DirectoryActionProblem.BUSY)
            val token = bearer ?: throw DirectoryActionFailure(DirectoryActionProblem.SESSION)
            request(origin, token)
        }

    @Synchronized fun install(token: String) {
        check(!retired && bearer == null && rawBase64Url(token, 32) && accountOrigin(origin) == origin)
        bearer = token
    }

    fun clear() {
        val previous = synchronized(this) {
            retired = true
            bearer = null
            active.getAndSet(null)
        }
        previous?.close()
    }

    fun open(
        background: (() -> Unit) -> Unit,
        current: () -> Boolean,
        now: () -> Long,
        canInspect: () -> Boolean = { true },
        sessionExpired: () -> Unit = {},
    ): QrLoginFlow {
        lateinit var flow: QrLoginFlow
        flow = QrLoginFlow(
            background, { active.get() === flow && current() }, now,
            onClose = { active.compareAndSet(flow, null) },
            sessionExpired = sessionExpired,
        ) { action, id, review ->
            // A dismissed request can still be in the transport. Never overlap or replay it.
            serialized({ QrFailure(QrProblem.BUSY) }) {
                val token = bearer ?: throw QrFailure(QrProblem.SESSION)
                if (action == QrAction.INSPECT && !canInspect()) throw QrFailure(QrProblem.REFRESH)
                if (active.get() !== flow || !current()) throw QrFailure(QrProblem.GONE)
                val reply = post(origin, token, action, id, review)
                check(reply.fields["reviewToken"] != token && token !in reply.fields["deviceName"].orEmpty())
                reply
            }
        }
        // Do not hold the session lock while notifying a flow or calling directory policy.
        val eligible = current()
        val previous = synchronized(this) {
            if (eligible && bearer != null) active.getAndSet(flow) else flow
        }
        previous?.close()
        return flow
    }
}

// One dialog, one inspection, at most one decision. No reads or automatic retries on open.
// Only transitions hold this lock. Background work rechecks the same account/page generation
// both before dispatch and before publishing (including immediately after a local sign-out).
internal class QrLoginFlow(
    private val background: (() -> Unit) -> Unit,
    private val current: () -> Boolean,
    private val now: () -> Long,
    private val onClose: () -> Unit,
    private val sessionExpired: () -> Unit,
    private val request: (QrAction, String, String?) -> QrReply,
) {
    private val mutable = MutableStateFlow<QrStep>(QrStep.Input())
    val step: StateFlow<QrStep> = mutable
    private class Review(val id: String, val token: String)
    private var review: Review? = null

    @Synchronized fun capture(shown: QrStep.Input) {
        if (live(shown)) mutable.value = QrStep.Camera()
    }

    // Only the empty camera hand-off may survive a pause. Its result never submits
    // an inspection, and cannot be delivered to a different attempt or a later login.
    @Synchronized fun pause() {
        if (mutable.value !is QrStep.Camera) close()
    }

    @Synchronized fun cameraUnavailable(shown: QrStep.Camera) {
        if (live(shown)) mutable.value = QrStep.Input(issue = QrScanIssue.NO_CAMERA)
    }

    @Synchronized fun photo(shown: QrStep.Camera, decode: (() -> String?)?) {
        if (!live(shown)) return
        if (decode == null) {
            mutable.value = QrStep.Input() // user cancelled
            return
        }
        val work = QrStep.Decoding()
        enqueue(work) {
            val text = try { decode() } catch (_: Exception) { null }
            synchronized(this) {
                if (live(work)) {
                    mutable.value = if (text != null && qrRequestId(text) != null) QrStep.Input(text)
                        else QrStep.Input(issue = QrScanIssue.UNREADABLE)
                }
            }
        }
    }

    @Synchronized fun inspect(shown: QrStep.Input, text: String) {
        if (!live(shown)) return
        val id = qrRequestId(text) ?: return fail(QrProblem.INVALID)
        dispatch(QrAction.INSPECT, id, null, null)
    }

    // Checking and unchecking both mint a new display identity. A click delivered for
    // a previously checked target cannot approve after it was unchecked or replaced.
    @Synchronized fun verify(shown: QrStep.Target, checked: Boolean) {
        if (!live(shown) || checked == shown.verified) return
        if (now() >= shown.until) return fail(QrProblem.GONE)
        mutable.value = QrStep.Target(shown.name, shown.until, checked)
    }

    @Synchronized fun decide(shown: QrStep.Target, approve: Boolean) {
        val grant = review ?: return
        if (!live(shown) || (approve && !shown.verified)) return
        review = null
        if (now() >= shown.until) return fail(QrProblem.GONE)
        dispatch(if (approve) QrAction.APPROVE else QrAction.REJECT, grant.id, grant.token, shown)
    }

    private fun dispatch(action: QrAction, id: String, token: String?, target: QrStep.Target?) {
        val work = QrStep.Working(action == QrAction.INSPECT)
        enqueue(work) {
            val start = now()
            if (target != null && start >= target.until) throw QrFailure(QrProblem.GONE)
            val reply = request(action, id, token)
            synchronized(this) {
                if (!live(work)) return@enqueue
                val fields = reply.fields
                when (action) {
                    QrAction.INSPECT -> presentTarget(id, reply, start)
                    QrAction.APPROVE -> {
                        val code = fields.getValue("code")
                        check(fields.size == 1 && code.length == 6 && code.all { it in '0'..'9' })
                        if (target == null || now() >= target.until) throw QrFailure(QrProblem.GONE)
                        mutable.value = QrStep.Approved(target.name, target.until, code)
                    }
                    QrAction.REJECT -> {
                        check(fields.isEmpty())
                        mutable.value = QrStep.Rejected
                    }
                }
            }
        }
    }

    private fun enqueue(work: QrStep, run: () -> Unit) {
        mutable.value = work
        try {
            background {
                if (!live(work)) return@background
                try {
                    run()
                } catch (e: Exception) {
                    val problem = (e as? QrFailure)?.problem ?: QrProblem.UNKNOWN
                    synchronized(this) {
                        if (!live(work)) return@background
                        fail(problem)
                    }
                    if (problem == QrProblem.SESSION) sessionExpired()
                }
            }
        } catch (_: java.util.concurrent.RejectedExecutionException) {
            if (live(work)) fail(QrProblem.BUSY)
        }
    }

    private fun presentTarget(id: String, reply: QrReply, start: Long) {
        val fields = reply.fields
        check(fields.keys == setOf("deviceName", "expiresAt", "reviewToken"))
        val name = fields.getValue("deviceName")
        val credential = fields.getValue("reviewToken")
        check(validQrName(name) && rawBase64Url(credential, 32) && credential !in name)
        // HTTP Date has second precision. Start at send time and allow for rounding;
        // neither approval nor a wall clock change can extend the deadline.
        val expires = Instant.parse(fields.getValue("expiresAt")).toEpochMilli()
        val left = Math.subtractExact(expires, reply.serverMillis)
        if (left !in 1001..QR_TTL_MS + 1000) throw QrFailure(QrProblem.GONE)
        val until = start + left - 1000
        if (now() >= until) throw QrFailure(QrProblem.GONE)
        review = Review(id, credential)
        mutable.value = QrStep.Target(name, until)
    }

    @Synchronized private fun live(expected: QrStep): Boolean {
        if (mutable.value !== expected) return false
        if (current()) return true
        close()
        return false
    }

    @Synchronized fun expire() {
        val until = when (val shown = mutable.value) {
            is QrStep.Target -> shown.until
            is QrStep.Approved -> shown.until
            else -> return
        }
        if (now() >= until) fail(QrProblem.GONE)
    }

    private fun fail(problem: QrProblem) {
        review = null
        mutable.value = QrStep.Failed(problem)
    }

    @Synchronized fun close() {
        if (mutable.value === QrStep.Closed) return
        review = null
        mutable.value = QrStep.Closed
        onClose()
    }
}
