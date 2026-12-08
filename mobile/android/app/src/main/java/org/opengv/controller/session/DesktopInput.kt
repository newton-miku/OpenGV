package org.opengv.controller.session

import android.os.Handler
import android.os.Looper
import android.view.KeyEvent
import android.view.MotionEvent
import kotlin.math.abs
import kotlin.math.hypot
import kotlin.math.roundToLong

/**
 * The single gesture → [ControlEdge] road of a session. [InputMode] decides what a
 * touch means; buttons, keys and release bookkeeping are shared, so a mode switch
 * can never leave a pressed key or a held button behind.
 */
internal class DesktopInput(
    private val viewport: DesktopViewport, private val enabled: () -> Boolean,
    private val send: (ControlEdge) -> Boolean,
    /** 画面上的按下先问一句悬浮菜单：返回 true 表示这次按下只用于唤出，不转发给被控端。 */
    private val presence: (edge: Boolean) -> Boolean = { false },
) {
    /** Process-wide, so a rotation or a new attempt keeps the semantics the user chose. */
    var mode: InputMode = InputPreference.mode
        private set

    private var pointer = -1; private var button = 0L
    // 唤出悬浮菜单的那次按下连带整组手指事件一起吞掉，免得后面的 MOVE 变成一次意外拖动。
    private var swallowed = false
    private val heldKeys = LinkedHashSet<Int>()

    // Pointer mode: the virtual cursor in the wire's 0..65535 space, plus drag bookkeeping.
    private var cursorX = InputPreference.cursorX; private var cursorY = InputPreference.cursorY
    private var lastX = 0f; private var lastY = 0f; private var lastAt = 0L
    private var travel = 0f; private var twoFinger = false
    private var wheelAccum = 0f; private var wheelY = 0f; private var wheelMoved = false

    // Direct/tablet press bookkeeping.
    private var pressArmed = false; private var longFired = false
    private var downX = 0f; private var downY = 0f
    private var sentX = Float.NaN; private var sentY = Float.NaN

    // Direct mode pinch zoom, applied to the viewport view itself so the mapping stays untouched.
    private var zoom = 1f; private var pinchSpan = 1f; private var pinchZoom = 1f
    private var pinchMidX = 0f; private var pinchMidY = 0f

    private val ui = Handler(Looper.getMainLooper())
    private val longPress = Runnable {
        if (!pressArmed) return@Runnable
        pressArmed = false; longFired = true
        click(RIGHT) // The finger stays down: the release must not turn this into a left click.
    }

    init {
        viewport.setOnTouchListener { _, e -> touch(e) }
        viewport.setOnGenericMotionListener { _, e -> generic(e) }
        viewport.setOnKeyListener { _, k, e -> key(k, e) }
        viewport.setOnFocusChangeListener { _, focused -> if (!focused) releaseHeld() }
    }

    /** Switch semantics. Re-applying the current mode is a no-op and never re-emits edges. */
    fun setMode(next: InputMode): InputMode {
        if (next == mode) return mode
        releaseHeld() // A held button or key belongs to the old semantics; never carry it over.
        mode = next
        InputPreference.mode = next
        resetZoom()
        return mode
    }

    // The native grant invalidation releases held buttons/keys. Don't emit stale releases into another epoch.
    fun abandon() {
        ui.removeCallbacks(longPress); pressArmed = false; longFired = false
        pointer = -1; button = 0; heldKeys.clear()
        travel = 0f; twoFinger = false; wheelAccum = 0f; wheelMoved = false
        sentX = Float.NaN; sentY = Float.NaN
        swallowed = false
    }

    fun releaseHeld() {
        if (enabled()) {
            if (button != 0L) edge("button", button, false)
            heldKeys.toList().forEach { edge("key", it.toLong(), false) }
        }
        abandon()
    }

    private fun edge(kind: String, v: Long, down: Boolean) = send(ControlEdge(kind, v, if (down) 1L else 0L))

    private fun click(code: Long) {
        if (send(ControlEdge("button", code, 1L))) send(ControlEdge("button", code, 0L))
    }

    /** Absolute point → wire move; also keeps pointer mode's virtual cursor honest. */
    private fun absolute(x: Float, y: Float, captured: Boolean): Boolean {
        val p = viewport.point(x, y, captured) ?: return false
        InputPreference.cursorX = p.x.toFloat(); InputPreference.cursorY = p.y.toFloat()
        return send(ControlEdge("move", p.x, p.y))
    }

    private fun density() = viewport.resources.displayMetrics.density
    private fun slop() = 10f * density()
    private fun pressSlop() = 14f * density()
    /** 平板触控 only: sub-pixel steps are sent, smaller jitter is dropped. */
    private fun fineStep() = 0.6f * density()

    private fun touch(e: MotionEvent): Boolean {
        if (swallowed) {
            if (e.actionMasked == MotionEvent.ACTION_UP || e.actionMasked == MotionEvent.ACTION_CANCEL) swallowed = false
            return true
        }
        if (e.actionMasked == MotionEvent.ACTION_DOWN && presence(edgeStart(e))) {
            abandon() // 这次按下只用来唤出菜单：按住的东西先清干净，别留下半截状态。
            swallowed = true
            return true
        }
        if (!enabled()) { abandon(); return false }
        return when (mode) {
            InputMode.POINTER -> pointerTouch(e)
            InputMode.DIRECT -> if (e.pointerCount >= 2) pinch(e) else absoluteTouch(e, false)
            InputMode.TABLET -> absoluteTouch(e, true)
        }
    }

    /** 左侧与底部各 24dp 是唤出悬浮菜单的边带：贴边的按下不该同时点到被控端。 */
    private fun edgeStart(e: MotionEvent): Boolean {
        val band = 24f * density()
        return e.x <= band || e.y >= viewport.height - band
    }

    /** 指针模式: the screen is a trackpad. Nothing here addresses a remote point directly. */
    private fun pointerTouch(e: MotionEvent): Boolean {
        when (e.actionMasked) {
            MotionEvent.ACTION_DOWN -> {
                releaseHeldPointer()
                viewport.requestFocus()
                pointer = e.getPointerId(0)
                lastX = e.x; lastY = e.y; lastAt = e.eventTime
                travel = 0f; twoFinger = false; wheelAccum = 0f; wheelMoved = false
                return true
            }
            MotionEvent.ACTION_POINTER_DOWN -> {
                twoFinger = true; wheelAccum = 0f; wheelMoved = false; wheelY = middleY(e)
                return true
            }
            MotionEvent.ACTION_MOVE -> {
                if (pointer == -1) return false
                if (twoFinger) {
                    val y = middleY(e)
                    scroll(y - wheelY); wheelY = y
                    return true
                }
                val i = e.findPointerIndex(pointer)
                if (i < 0) { releaseHeldPointer(); return false }
                val x = e.getX(i); val y = e.getY(i)
                val dx = x - lastX; val dy = y - lastY
                val dt = (e.eventTime - lastAt).coerceAtLeast(1L)
                lastX = x; lastY = y; lastAt = e.eventTime
                if (dx == 0f && dy == 0f) return true
                travel += hypot(dx, dy)
                if (travel >= slop()) glide(dx, dy, dt)
                return true
            }
            MotionEvent.ACTION_POINTER_UP -> {
                if (e.getPointerId(e.actionIndex) == pointer) {
                    val other = if (e.actionIndex == 0) 1 else 0
                    pointer = e.getPointerId(other)
                    lastX = e.getX(other); lastY = e.getY(other); lastAt = e.eventTime
                }
                return true
            }
            MotionEvent.ACTION_UP -> {
                val tap = !twoFinger && travel < slop()
                val nudge = twoFinger && !wheelMoved && travel < slop()
                releaseHeldPointer()
                twoFinger = false
                if (tap) click(LEFT) else if (nudge) send(ControlEdge("wheel", -WHEEL_NOTCH, 0L))
                return true
            }
            MotionEvent.ACTION_CANCEL -> { releaseHeldPointer(); twoFinger = false; return true }
            else -> return pointer != -1
        }
    }

    /**
     * One pointer-mode step: the drag is scaled by the mode's sensitivity and by a
     * speed-dependent gain, so short precise moves stay slow and fast flicks cross
     * the screen. The result is clamped to the wire's absolute space.
     */
    private fun glide(dx: Float, dy: Float, dtMs: Long) {
        val w = viewport.width.coerceAtLeast(1).toFloat()
        val h = viewport.height.coerceAtLeast(1).toFloat()
        val speed = hypot(dx, dy) / dtMs.toFloat() // px per ms
        val accelerate = 1f + (speed * 0.45f).coerceIn(0f, 1.4f)
        val scale = mode.sensitivity * accelerate
        cursorX = (cursorX + dx / w * 65535f * scale).coerceIn(0f, 65535f)
        cursorY = (cursorY + dy / h * 65535f * scale).coerceIn(0f, 65535f)
        InputPreference.cursorX = cursorX; InputPreference.cursorY = cursorY
        send(ControlEdge("move", cursorX.roundToLong(), cursorY.roundToLong()))
    }

    /** Two-finger vertical drag → wheel notches; fingers down scroll the content up. */
    private fun scroll(dy: Float) {
        if (!dy.isFinite() || dy == 0f) return
        if (abs(dy) > 2f) wheelMoved = true
        wheelAccum += dy
        val step = (viewport.height.coerceAtLeast(1) / 8f).coerceAtLeast(24f)
        while (abs(wheelAccum) >= step) {
            val down = wheelAccum > 0f
            send(ControlEdge("wheel", if (down) -WHEEL_NOTCH else WHEEL_NOTCH, 0L))
            wheelAccum -= if (down) step else -step
        }
    }

    /**
     * 直接触摸 and 平板触控: the touch point *is* the remote point. Tap is a left
     * click, long press right-clicks in place, a drag only moves the pointer (a
     * press-drag would turn every scroll gesture into a selection). [fine] adds
     * sub-pixel moves and a jitter dead zone for large panels.
     */
    private fun absoluteTouch(e: MotionEvent, fine: Boolean): Boolean {
        when (e.actionMasked) {
            MotionEvent.ACTION_DOWN -> {
                releaseHeldPointer()
                viewport.requestFocus()
                pointer = e.getPointerId(0)
                downX = e.x; downY = e.y; travel = 0f; longFired = false
                sentX = e.x; sentY = e.y
                if (!absolute(e.x, e.y, false)) { pointer = -1; return false } // Letterbox tap has no remote effect.
                pressArmed = true
                ui.postDelayed(longPress, LONG_PRESS_MS)
                return true
            }
            MotionEvent.ACTION_MOVE -> {
                if (pointer == -1) return false
                val i = e.findPointerIndex(pointer)
                if (i < 0) { cancelPress(); releaseHeldPointer(); return true }
                val x = e.getX(i); val y = e.getY(i)
                val d = hypot(x - downX, y - downY)
                if (d > travel) travel = d
                if (pressArmed && travel > pressSlop()) cancelPress()
                if (fine && travel >= slop() && abs(x - sentX) < fineStep() && abs(y - sentY) < fineStep()) return true
                sentX = x; sentY = y
                absolute(x, y, true)
                return true
            }
            MotionEvent.ACTION_UP, MotionEvent.ACTION_POINTER_UP -> {
                if (pointer == -1) return false
                if (pointer == e.getPointerId(e.actionIndex)) {
                    cancelPress()
                    val tap = travel < slop() && !longFired
                    val landed = absolute(e.getX(e.actionIndex), e.getY(e.actionIndex), true)
                    if (tap && landed) click(LEFT)
                    releaseHeldPointer()
                    if (e.actionMasked == MotionEvent.ACTION_UP) viewport.performClick()
                }
                return true
            }
            MotionEvent.ACTION_POINTER_DOWN -> return true // A second finger never re-targets an absolute gesture.
            MotionEvent.ACTION_CANCEL -> { cancelPress(); releaseHeldPointer(); return true }
            else -> return pointer != -1
        }
    }

    /** 直接触摸 two fingers: pinching scales and pans the local view, never the pointer. */
    private fun pinch(e: MotionEvent): Boolean {
        when (e.actionMasked) {
            MotionEvent.ACTION_POINTER_DOWN -> {
                cancelPress(); releaseHeldPointer()
                pointer = PINCH
                pinchSpan = span(e).coerceAtLeast(1f)
                pinchZoom = zoom
                pinchMidX = middleX(e); pinchMidY = middleY(e)
                viewport.pivotX = pinchMidX; viewport.pivotY = pinchMidY
                return true
            }
            MotionEvent.ACTION_MOVE -> {
                if (pointer != PINCH) return false
                zoom = (pinchZoom * (span(e) / pinchSpan)).coerceIn(MIN_ZOOM, MAX_ZOOM)
                viewport.scaleX = zoom; viewport.scaleY = zoom
                viewport.translationX = middleX(e) - pinchMidX
                viewport.translationY = middleY(e) - pinchMidY
                return true
            }
            MotionEvent.ACTION_POINTER_UP -> {
                pointer = -1
                if (zoom <= 1.02f) resetZoom()
                return true
            }
            else -> { pointer = -1; return true }
        }
    }

    private fun resetZoom() {
        zoom = 1f
        viewport.scaleX = 1f; viewport.scaleY = 1f
        viewport.translationX = 0f; viewport.translationY = 0f
    }

    private fun cancelPress() { pressArmed = false; ui.removeCallbacks(longPress) }

    private fun releaseHeldPointer() {
        if (button != 0L) edge("button", button, false)
        pointer = -1; button = 0L
    }

    private fun middleX(e: MotionEvent): Float = if (e.pointerCount < 2) e.x else (e.getX(0) + e.getX(1)) / 2f
    private fun middleY(e: MotionEvent): Float = if (e.pointerCount < 2) e.y else (e.getY(0) + e.getY(1)) / 2f
    private fun span(e: MotionEvent): Float {
        if (e.pointerCount < 2) return 0f
        return hypot(e.getX(0) - e.getX(1), e.getY(0) - e.getY(1))
    }

    private fun generic(e: MotionEvent): Boolean {
        if (!enabled()) return false
        if (e.actionMasked == MotionEvent.ACTION_HOVER_MOVE) return absolute(e.x, e.y, false)
        if (e.actionMasked != MotionEvent.ACTION_SCROLL) return false
        val axis = e.getAxisValue(MotionEvent.AXIS_VSCROLL)
        if (!axis.isFinite() || axis == 0f || !absolute(e.x, e.y, false)) return false
        val steps = abs(axis).roundToLong().coerceIn(1L, 10L)
        return send(ControlEdge("wheel", if (axis > 0) 120L * steps else -120L * steps, 0L))
    }

    private fun key(code: Int, e: KeyEvent): Boolean {
        if (!enabled()) return false
        val vk = RemoteKeys.vk(code) ?: return false
        when (e.action) {
            KeyEvent.ACTION_DOWN -> if (e.repeatCount == 0 && vk !in heldKeys && edge("key", vk.toLong(), true)) heldKeys.add(vk)
            KeyEvent.ACTION_UP -> if (heldKeys.remove(vk)) edge("key", vk.toLong(), false)
            else -> return false
        }
        return true
    }

    private companion object {
        const val LEFT = 1L
        const val RIGHT = 2L
        const val WHEEL_NOTCH = 120L
        const val LONG_PRESS_MS = 420L
        const val MIN_ZOOM = 1f
        const val MAX_ZOOM = 3f
        const val PINCH = -2
    }
}