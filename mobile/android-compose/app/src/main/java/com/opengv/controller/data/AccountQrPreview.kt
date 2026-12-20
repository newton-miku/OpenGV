package com.opengv.controller.account

import kotlin.math.abs
import kotlin.math.hypot

internal val QR_PREVIEW_SIZE = 64..768

// A deliberately narrow reader for the Windows login image (go-qrcode, version 3,
// level M). No general barcode / URL handling. An unsupported or unclear image
// must fall back to reshooting or typing, not a guessed or partially read ID.
private const val SIDE = 29
private const val FINDER_SPAN = 22.0 // module centres 3 and 25
private const val DATA_BYTES = 44
private const val BLOCK_BYTES = 70
private val mediumFormats = intArrayOf(0x5412, 0x5125, 0x5e7c, 0x5b4b, 0x45f9, 0x40ce, 0x4f97, 0x4aa0)

internal fun qrFromPreview(width: Int, height: Int, pixels: IntArray): String? {
    if (width !in QR_PREVIEW_SIZE || height !in QR_PREVIEW_SIZE || pixels.size != width * height) return null
    val gray = IntArray(pixels.size)
    val histogram = IntArray(256)
    for (i in pixels.indices) {
        val c = pixels[i]
        val level = ((c shr 16 and 255) + 2 * (c shr 8 and 255) + (c and 255)) / 4
        gray[i] = level
        histogram[level]++
    }
    // Ignore isolated highlights/shadows outside the screen.
    fun percentile(range: IntProgression): Int {
        var skip = pixels.size / 16
        for (level in range) {
            skip -= histogram[level]
            if (skip < 0) return level
        }
        return range.last
    }
    val dark = percentile(0..255)
    val light = percentile(255 downTo 0)
    if (light - dark < 48) return null
    val binary = BooleanArray(gray.size) { gray[it] < (light + dark) / 2 }
    val marks = finders(binary, width, height)
    if (marks.size !in 3..8) return null
    var found: String? = null
    for (a in marks) for (b in marks) for (c in marks) {
        if (a === b || b === c || a === c) continue
        val xx = b.x - a.x
        val xy = b.y - a.y
        val yx = c.x - a.x
        val yy = c.y - a.y
        // The two legs meet at the top-left finder, in clockwise image order.
        if (xx * yy <= xy * yx) continue
        val dx = hypot(xx, xy)
        val dy = hypot(yx, yy)
        if (dx / dy !in 0.7..1.43 || abs(xx * yx + xy * yy) > 0.3 * dx * dy) continue
        if (dx / ((a.unit + b.unit) / 2) !in 14.0..29.0 ||
            dy / ((a.unit + c.unit) / 2) !in 14.0..29.0) continue
        val value = sampleGrid(binary, width, height, a, xx, xy, yx, yy) ?: continue
        if (found != null) return null // ambiguous frame
        found = value
    }
    return found
}

private class Finder(var x: Double, var y: Double, val unit: Double, var hits: Int = 1)

// Both axes must have the black-white-black-white-black 1:1:3:1:1 finder pattern.
private fun finderUnit(runs: IntArray): Double? {
    val unit = runs.sum() / 7.0
    if (unit < 1.8) return null
    for (i in runs.indices) {
        val expected = if (i == 2) 3 * unit else unit
        if (abs(runs[i] - expected) > expected * 0.55) return null
    }
    return unit
}

private fun finders(image: BooleanArray, w: Int, h: Int): List<Finder> {
    val marks = mutableListOf<Finder>()
    val row = IntArray(5)
    val col = IntArray(5)
    for (y in 0 until h) {
        row.fill(0)
        var x = 0
        while (x < w) {
            val start = x
            val black = image[y * w + x]
            while (x < w && image[y * w + x] == black) x++
            for (i in 0..3) row[i] = row[i + 1]
            row[4] = x - start
            if (!black) continue
            val unit = finderUnit(row) ?: continue
            val cx = start - row[3] - row[2] / 2.0
            fun dark(v: Int) = image[v * w + cx.toInt()]
            var top = y
            var bottom = y + 1
            while (top > 0 && dark(top - 1)) top--
            while (bottom < h && dark(bottom)) bottom++
            val cy = (top + bottom) / 2.0
            col[2] = bottom - top
            for (i in 1..2) {
                val prevTop = top
                val prevBottom = bottom
                while (top > 0 && dark(top - 1) == (i == 2)) top--
                while (bottom < h && dark(bottom) == (i == 2)) bottom++
                col[2 - i] = prevTop - top
                col[2 + i] = bottom - prevBottom
            }
            val vertical = finderUnit(col) ?: continue
            if (vertical / unit !in 0.7..1.43) continue
            val mark = marks.find { abs(it.x - cx) < unit && abs(it.y - cy) < vertical }
            if (mark == null) {
                if (marks.size >= 48) return emptyList()
                marks += Finder(cx, cy, (unit + vertical) / 2)
            } else {
                mark.hits++
                mark.x += (cx - mark.x) / mark.hits
                mark.y += (cy - mark.y) / mark.hits
            }
        }
    }
    return marks.filter { it.hits >= it.unit }
}

// A plane through the three finders has two remaining perspective parameters.
// Try a bounded set around a straight-on shot; a grid must pass the format,
// complete block parity and exact payload checks before it can be returned.
private val scales = DoubleArray(13) { 1.0 + (if (it % 2 == 0) it / 2 else -(it + 1) / 2) * 0.02 }

private fun sampleGrid(
    image: BooleanArray, w: Int, h: Int, a: Finder, xx: Double, xy: Double, yx: Double, yy: Double,
): String? {
    val grid = BooleanArray(SIDE * SIDE)
    for (sx in scales) next@ for (sy in scales) {
        for (row in 0 until SIDE) for (col in 0 until SIDE) {
            val u = (col - 3) * sx
            val v = (row - 3) * sy
            val divisor = FINDER_SPAN - (col - 3) - (row - 3) + u + v
            val x = (a.x + (xx * u + yx * v) / divisor).toInt()
            val y = (a.y + (xy * u + yy * v) / divisor).toInt()
            if (x !in 0 until w || y !in 0 until h) continue@next
            grid[row * SIDE + col] = image[y * w + x]
        }
        readGrid(grid)?.let { return it }
    }
    return null
}

private fun masked(mask: Int, x: Int, y: Int): Boolean = when (mask) {
    0 -> (x + y) % 2 == 0
    1 -> y % 2 == 0
    2 -> x % 3 == 0
    3 -> (x + y) % 3 == 0
    4 -> (y / 2 + x / 3) % 2 == 0
    5 -> x * y % 6 == 0
    6 -> (x * y % 2 + x * y % 3) % 2 == 0
    else -> ((x + y) % 2 + x * y % 3) % 2 == 0
}

private fun readGrid(grid: BooleanArray): String? {
    fun dark(x: Int, y: Int) = grid[y * SIDE + x]
    var format = 0
    for (i in 0..14) {
        val set = if (i < 8) dark(28 - i, 8) else dark(8, 14 + i)
        if (set) format = format or (1 shl i)
    }
    val mask = mediumFormats.indexOf(format)
    if (mask < 0) return null
    val block = IntArray(BLOCK_BYTES)
    var bits = 0
    var right = SIDE - 1
    var up = true
    while (right > 0) {
        if (right == 6) right-- // vertical timing column
        for (row in 0 until SIDE) for (x in right downTo right - 1) {
            val y = if (up) SIDE - 1 - row else row
            // Timing row, finder/format regions and the alignment pattern.
            if (y == 6 || x <= 8 && (y <= 8 || y >= 21) || x >= 21 && y <= 8 ||
                x in 20..24 && y in 20..24) continue
            val bit = if (dark(x, y) != masked(mask, x, y)) 1 else 0
            block[bits / 8] = (block[bits / 8] shl 1) or bit
            if (++bits == BLOCK_BYTES * 8) return if (validParity(block)) readPayload(block) else null
        }
        up = !up
        right -= 2
    }
    return null
}

// Version 3-M has a single block of 44 data and 26 parity codewords. Verify
// the entire block against the QR generator roots, never accept a partial ID.
private fun validParity(block: IntArray): Boolean {
    for (power in 0 until BLOCK_BYTES - DATA_BYTES) {
        var sum = 0
        for (value in block) {
            repeat(power) { sum = (sum shl 1) xor (if (sum >= 128) 0x11d else 0) }
            sum = sum xor value
        }
        if (sum != 0) return false
    }
    return true
}

private const val ALPHANUMERIC = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ $%*+-./:"

// go-qrcode can coalesce segments or switch to numeric/alphanumeric mode
// within the ID. Consume the whole stream, not a prefix from a larger QR.
private fun readPayload(bytes: IntArray): String? {
    var offset = 0
    fun take(n: Int): Int {
        if (offset + n > DATA_BYTES * 8) return -1
        var value = 0
        repeat(n) {
            value = (value shl 1) or ((bytes[offset / 8] shr (7 - offset % 8)) and 1)
            offset++
        }
        return value
    }
    val text = StringBuilder(qrPayloadLength)
    while (true) {
        val mode = take(4)
        var left = when (mode) {
            0 -> break
            1 -> take(10)
            2 -> take(9)
            4 -> take(8)
            else -> return null
        }
        if (left !in 1..(qrPayloadLength - text.length)) return null
        while (left > 0) when (mode) {
            4 -> {
                val ch = take(8)
                if (ch !in 0..127) return null
                text.append(ch.toChar())
                left--
            }
            2 -> {
                val pair = left > 1
                val v = take(if (pair) 11 else 6)
                if (v < 0 || v >= (if (pair) 45 * 45 else 45)) return null
                if (pair) text.append(ALPHANUMERIC[v / 45])
                text.append(ALPHANUMERIC[v % 45])
                left -= if (pair) 2 else 1
            }
            1 -> {
                val digits = minOf(3, left)
                val v = take(3 * digits + 1)
                if (v < 0 || v.toString().length > digits) return null
                text.append(v.toString().padStart(digits, '0'))
                left -= digits
            }
        }
    }
    return text.toString().takeIf { qrRequestId(it) != null }
}
