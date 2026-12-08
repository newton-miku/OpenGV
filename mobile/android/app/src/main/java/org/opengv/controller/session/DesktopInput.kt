package org.opengv.controller.session

import android.view.KeyEvent
import android.view.MotionEvent
import kotlin.math.abs
import kotlin.math.roundToLong

internal class DesktopInput(
    private val viewport: DesktopViewport, private val enabled: () -> Boolean,
    private val send: (ControlEdge) -> Boolean,
) {
    private var pointer = -1; private var button = 0L
    private val heldKeys = LinkedHashSet<Int>()
    init {
        viewport.setOnTouchListener { _, e -> touch(e) }
        viewport.setOnGenericMotionListener { _, e -> generic(e) }
        viewport.setOnKeyListener { _, k, e -> key(k, e) }
        viewport.setOnFocusChangeListener { _, focused -> if (!focused) releaseHeld() }
    }
    // The native grant invalidation releases held buttons/keys. Don't emit stale releases into another epoch.
    fun abandon() { pointer = -1; button = 0; heldKeys.clear() }
    fun releaseHeld() {
        if (enabled()) {
            if (button != 0L) edge("button", button, false)
            heldKeys.toList().forEach { edge("key", it.toLong(), false) }
        }
        abandon()
    }
    private fun edge(kind: String, v: Long, down: Boolean) = send(ControlEdge(kind, v, if (down) 1 else 0))
    private fun move(x: Float, y: Float, captured: Boolean): Boolean {
        val point = viewport.point(x, y, captured) ?: return false
        return send(ControlEdge("move", point.x, point.y))
    }
    private fun touch(e: MotionEvent): Boolean {
        if (!enabled()) { abandon(); return false }
        when (e.actionMasked) {
            MotionEvent.ACTION_DOWN -> {
                releaseHeldPointer()
                if (!move(e.x, e.y, false)) return false // Letterbox tap has no remote effect.
                viewport.requestFocus()
                val chosen = when {
                    e.buttonState and MotionEvent.BUTTON_SECONDARY != 0 -> 2L // Windows wire: right = 2.
                    e.buttonState and MotionEvent.BUTTON_TERTIARY != 0 -> 3L
                    else -> 1L
                }
                if (edge("button", chosen, true)) { pointer = e.getPointerId(0); button = chosen }
                return true
            }
            MotionEvent.ACTION_MOVE -> {
                if (pointer == -1) return false
                val i = e.findPointerIndex(pointer)
                if (i >= 0) move(e.getX(i), e.getY(i), true) else releaseHeldPointer()
                return true
            }
            MotionEvent.ACTION_UP, MotionEvent.ACTION_POINTER_UP -> {
                if (pointer == -1) return false
                if (pointer == e.getPointerId(e.actionIndex)) {
                    move(e.getX(e.actionIndex), e.getY(e.actionIndex), true); releaseHeldPointer()
                    if (e.actionMasked == MotionEvent.ACTION_UP) viewport.performClick()
                }
                return true
            }
            MotionEvent.ACTION_CANCEL -> { releaseHeldPointer(); return true }
            else -> return pointer != -1
        }
    }
    private fun releaseHeldPointer() {
        if (button != 0L) edge("button", button, false)
        pointer = -1; button = 0L
    }
    private fun generic(e: MotionEvent): Boolean {
        if (!enabled()) return false
        if (e.actionMasked == MotionEvent.ACTION_HOVER_MOVE) return move(e.x, e.y, false)
        if (e.actionMasked != MotionEvent.ACTION_SCROLL) return false
        val axis = e.getAxisValue(MotionEvent.AXIS_VSCROLL)
        if (!axis.isFinite() || axis == 0f || !move(e.x, e.y, false)) return false
        val steps = abs(axis).roundToLong().coerceIn(1L, 10L)
        return send(ControlEdge("wheel", if (axis > 0) 120 * steps else -120 * steps, 0))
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
}
