package com.opengv.controller.session

/** Multiple devices or the two Shift keys may own the same remote key. */
internal class HeldKeys(private val send: (Int, Boolean) -> Unit) {
    private val keys = linkedMapOf<Pair<Int, Int>, Int>()

    fun press(device: Int, code: Int, vk: Int) {
        val id = device to code
        if (id in keys) return
        val first = vk !in keys.values
        keys[id] = vk
        if (first) send(vk, true)
    }

    fun release(device: Int, code: Int): Boolean {
        val vk = keys.remove(device to code) ?: return false
        if (vk !in keys.values) send(vk, false)
        return true
    }

    // Negative owners are reserved for overlay buttons. Shared modifiers
    // stay down while another mapped button or physical keyboard owns them.
    fun mapped(id: Int, vk: Int, flags: Int, down: Boolean) {
        if (id <= 0 || vk !in 1..255) return
        val owner = -id
        if (!down) {
            reset(owner)
            return
        }
        if (flags and 1 != 0) press(owner, 1, 0x11)
        if (flags and 2 != 0) press(owner, 2, 0x12)
        if (flags and 4 != 0) press(owner, 4, 0x10)
        if (flags and 8 != 0) press(owner, 8, 0x5B)
        press(owner, 0, vk)
    }

    fun reset(device: Int? = null) {
        for ((owner, code) in keys.keys.toList().asReversed()) {
            if (device == null || owner == device) release(owner, code)
        }
    }
}

/** Eight-way WASD. Break old directions before making new ones. */
internal class StickDirections(private val emit: (Int, Boolean) -> Unit) {
    private val codes = intArrayOf(87, 65, 83, 68)
    private var mask = 0

    fun update(x: Float, y: Float) {
        var next = 0
        if (x * x + y * y >= .09f) {
            val ax = kotlin.math.abs(x)
            val ay = kotlin.math.abs(y)
            if (ay > ax * .4142f) next = if (y < 0) 1 else 4
            if (ax > ay * .4142f) next = next or (if (x < 0) 2 else 8)
        }
        if (next == mask) return
        val old = mask
        mask = next
        for (i in codes.indices) if ((old and next.inv()) and (1 shl i) != 0) emit(codes[i], false)
        for (i in codes.indices) if ((next and old.inv()) and (1 shl i) != 0) emit(codes[i], true)
    }
}
