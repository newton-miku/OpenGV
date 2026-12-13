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

    fun reset(device: Int? = null) {
        for ((owner, code) in keys.keys.toList().asReversed()) {
            if (device == null || owner == device) release(owner, code)
        }
    }
}
