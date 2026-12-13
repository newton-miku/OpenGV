package com.opengv.controller.session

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
