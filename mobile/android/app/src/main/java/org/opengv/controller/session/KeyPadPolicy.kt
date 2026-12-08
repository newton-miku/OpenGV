package org.opengv.controller.session

/** Only these visible keys can be sent by the phone panel. They are Windows VKs, not IME text. */
internal class PadKey private constructor(val label: String, val vk: Long, val spoken: String = label) {
    val isLetter get() = vk in 0x41L..0x5AL
    fun caption(shift: Boolean) = if (shift && isLetter) label.uppercase() else label

    companion object {
        val letters = ('a'..'z').map { PadKey(it.toString(), it.uppercaseChar().code.toLong()) }
        val digits = "1234567890".map { PadKey(it.toString(), it.code.toLong()) }
        val editing = listOf(
            PadKey("空格", 0x20), PadKey("回车", 0x0D), PadKey("退格", 0x08), PadKey("删除", 0x2E),
            PadKey("Tab", 0x09, "制表键"), PadKey("Esc", 0x1B, "退出键"),
            PadKey("←", 0x25, "向左箭头"), PadKey("↑", 0x26, "向上箭头"),
            PadKey("→", 0x27, "向右箭头"), PadKey("↓", 0x28, "向下箭头"),
        )
    }
}

/** A panel belongs to one opening on one grant. Closing it is irreversible, even on the same epoch. */
internal class KeyPadPolicy(
    private val epoch: Long, private val allowed: (Long) -> Boolean,
    private val send: (Long, ControlEdge) -> Boolean,
) {
    private var open = true
    val active get() = open && allowed(epoch)
    fun close() { open = false }

    fun press(key: PadKey, shift: Boolean): Boolean {
        fun edge(vk: Long, down: Boolean) = active && send(epoch, ControlEdge("key", vk, if (down) 1 else 0))
        // Shift is local UI state: bracket this letter only, never leave a modifier down between taps.
        val upper = shift && key.isLetter
        val leftShift = 0xA0L
        val ok = (!upper || edge(leftShift, true)) && edge(key.vk, true) && edge(key.vk, false) &&
            (!upper || edge(leftShift, false))
        // The wire revokes/releases held keys on failure. Do not retry an edge on a later grant.
        if (!ok) close()
        return ok
    }
}
