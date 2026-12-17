package com.opengv.controller.session

/** Each source holds its own buttons. Only the last release goes to the host. */
internal class HeldMouseButtons(send: (Int, Boolean) -> Unit) {
    private val held = HeldKeys(send)

    fun gesture(button: Long, down: Boolean) = edge(0, button.toInt(), down)
    fun physical(button: Long, down: Boolean) = edge(1, button.toInt(), down)
    fun floating(button: Int, down: Boolean) = edge(2, button, down)
    fun mapped(id: Int, button: Int, down: Boolean) {
        if (id > 0) edge(-id, button, down)
    }

    private fun edge(owner: Int, button: Int, down: Boolean) {
        if (down) held.press(owner, button, button) else held.release(owner, button)
    }

    fun reset() = held.reset()
}

/** Android primary/secondary/tertiary masks map to wire buttons 1/2/3.
 * DOWN and BUTTON_PRESS can describe the same transition. A move never
 * starts a drag by itself, especially after returning from a local panel.
 */
internal class PhysicalMouse(private val emit: (Long, Boolean) -> Unit) {
    private var held = 0
    private var remainder = 0f

    fun update(mask: Int, allowPress: Boolean) {
        val next = mask and (if (allowPress) 7 else held)
        val changed = next xor held
        held = next
        for (i in 0..2) {
            val bit = 1 shl i
            if (changed and bit != 0) emit(i + 1L, next and bit != 0)
        }
    }

    fun scroll(delta: Float): Long {
        if (!delta.isFinite()) return 0
        val total = remainder + delta.coerceIn(-100f, 100f)
        val steps = total.toLong()
        remainder = total - steps
        return steps
    }

    fun reset() {
        update(0, false)
        remainder = 0f
    }
}

/** Preserve sub-pixel mouse motion across Android batched events. */
internal class RelativeMotion(private val emit: (Long, Long) -> Unit) {
    private var x = 0f
    private var y = 0f

    fun add(dx: Float, dy: Float) {
        if (!dx.isFinite() || !dy.isFinite()) return
        x += dx.coerceIn(-32767f, 32767f)
        y += dy.coerceIn(-32767f, 32767f)
        val ix = x.toLong().coerceIn(-32767L, 32767L)
        val iy = y.toLong().coerceIn(-32767L, 32767L)
        x -= ix.toFloat()
        y -= iy.toFloat()
        if (ix != 0L || iy != 0L) emit(ix, iy)
    }

    fun reset() {
        x = 0f
        y = 0f
    }
}
