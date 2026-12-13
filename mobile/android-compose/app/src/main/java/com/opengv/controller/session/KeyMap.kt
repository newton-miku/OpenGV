package com.opengv.controller.session

/** Minimal Windows virtual-key mapping for the characters a phone keyboard emits. */
object KeyMap {
    const val VK_SHIFT = 0x10
    const val VK_CONTROL = 0x11
    const val VK_MENU = 0x12
    const val VK_BACK = 0x08
    const val VK_RETURN = 0x0D
    const val VK_TAB = 0x09
    const val VK_ESCAPE = 0x1B
    const val VK_LEFT = 0x25
    const val VK_UP = 0x26
    const val VK_RIGHT = 0x27
    const val VK_DOWN = 0x28

    fun vkFor(ch: Char): Int? = when (ch) {
        in 'a'..'z' -> 'A'.code + (ch - 'a')
        in 'A'..'Z' -> ch.code
        in '0'..'9' -> ch.code
        ' ' -> 0x20
        '\n' -> VK_RETURN
        '\t' -> VK_TAB
        '.' -> 0xBE
        ',' -> 0xBC
        ';' -> 0xBA
        '\'' -> 0xDE
        '/' -> 0xBF
        '\\' -> 0xDC
        '[' -> 0xDB
        ']' -> 0xDD
        '-' -> 0xBD
        '=' -> 0xBB
        '`' -> 0xC0
        else -> null
    }

    /** Characters that need Shift on a US layout. */
    fun needsShift(ch: Char): Boolean = when (ch) {
        in 'A'..'Z' -> true
        '!', '@', '#', '$', '%', '^', '&', '*', '(', ')', '_', '+', '{', '}', '|', ':', '"', '<', '>', '?', '~' -> true
        else -> false
    }

    /** Shifted punctuation maps to the same physical key. */
    fun baseForShifted(ch: Char): Char = when (ch) {
        '!' -> '1'
        '@' -> '2'
        '#' -> '3'
        '$' -> '4'
        '%' -> '5'
        '^' -> '6'
        '&' -> '7'
        '*' -> '8'
        '(' -> '9'
        ')' -> '0'
        '_' -> '-'
        '+' -> '='
        '{' -> '['
        '}' -> ']'
        '|' -> '\\'
        ':' -> ';'
        '"' -> '\''
        '<' -> ','
        '>' -> '.'
        '?' -> '/'
        '~' -> '`'
        else -> ch
    }
}
