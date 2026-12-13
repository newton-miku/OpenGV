package com.opengv.controller.session

import android.graphics.RectF
import kotlin.math.min
import kotlin.math.roundToInt

/**
 * Maps a touch inside the letterboxed video content onto the host desktop.
 * Touches on the black bars return null and must never reach the host.
 */
object TouchMapper {

    fun contentRect(viewW: Int, viewH: Int, videoW: Int, videoH: Int): RectF? {
        if (viewW <= 0 || viewH <= 0 || videoW <= 0 || videoH <= 0) return null
        val scale = min(viewW.toFloat() / videoW, viewH.toFloat() / videoH)
        val w = videoW * scale
        val h = videoH * scale
        val left = (viewW - w) / 2f
        val top = (viewH - h) / 2f
        return RectF(left, top, left + w, top + h)
    }

    /** Absolute host coordinates in the 0..65535 range the wire accepts. */
    fun toAbsolute(rect: RectF, x: Float, y: Float): Pair<Int, Int>? {
        if (!rect.contains(x, y)) return null
        val nx = ((x - rect.left) / rect.width()).coerceIn(0f, 1f)
        val ny = ((y - rect.top) / rect.height()).coerceIn(0f, 1f)
        return Pair((nx * 65535f).roundToInt(), (ny * 65535f).roundToInt())
    }
}
