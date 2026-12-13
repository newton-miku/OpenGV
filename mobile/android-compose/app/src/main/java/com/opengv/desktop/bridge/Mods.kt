package com.opengv.desktop.bridge

/**
 * Modifier bits carried alongside a key event.
 *
 * These are flags, not Windows virtual-key codes: OR-ing VK codes cannot work,
 * because VK_LWIN (0x5B) already contains the low bits of VK_CONTROL, VK_MENU
 * and VK_SHIFT. A "Win+D" mask therefore read back as Ctrl+Alt+Shift+Win+D.
 */
object Mods {
    const val CTRL = 0x01
    const val ALT = 0x02
    const val SHIFT = 0x04
    const val WIN = 0x08

    /** Maps the virtual-key masks stored in older key layouts onto flags. */
    fun normalize(raw: Int): Int = when (raw) {
        0x10 -> SHIFT
        0x11 -> CTRL
        0x12 -> ALT
        0x13 -> CTRL or ALT
        0x5B, 0x5C -> WIN
        else -> raw and 0x0F
    }
}
