package org.opengv.controller.session

import kotlin.math.roundToLong

/** JNI returns owned byte arrays. Never keep a gomobile Frame or an input ByteBuffer in a queue. */
internal class Picture(
    val epoch: Long, val pts: Long, w: Long, h: Long, val key: Boolean,
    data: ByteArray?, sps: ByteArray?, pps: ByteArray?,
) {
    companion object { const val MAX_BYTES = 4096 * 1400 } // desktopcore.MaxFragments × proto.VideoMTU
    init {
        require(epoch > 0 && pts > 0) { "无效的视频时间戳" }
        require(w in 2..8192 && h in 2..8192 && w * h <= 4096L * 4096) { "无效的视频尺寸" }
    }
    val width = w.toInt()
    val height = h.toInt()
    val bytes = requireNotNull(data) { "视频帧为空" }.also {
        require(it.size in 1..MAX_BYTES) { "视频帧长度无效" }
    }
    val config = if (key) {
        AvcConfig(width, height, parameter(sps, 7), parameter(pps, 8))
    } else {
        require((sps == null || sps.isEmpty()) && (pps == null || pps.isEmpty())) { "依赖帧意外携带解码配置" }
        null
    }

    private fun parameter(raw: ByteArray?, type: Int): ByteArray {
        require(raw != null && raw.size in 4..4100 && raw[0] == 0.toByte() && raw[1] == 0.toByte()) { "关键帧缺少有效的 AVC 参数" }
        val prefix = when {
            raw[2] == 1.toByte() -> 3
            raw[2] == 0.toByte() && raw[3] == 1.toByte() -> 4
            else -> error("AVC 参数不是 Annex B 格式")
        }
        val minSize = if (type == 7) 5 else 2
        require(raw.size - prefix in minSize..4096 && (raw[prefix].toInt() and 0x9f) == type) { "AVC 参数已截断或类型不匹配" }
        if (prefix == 4) return raw
        return ByteArray(raw.size + 1).also { raw.copyInto(it, destinationOffset = 1) }
    }
}

internal class AvcConfig(val width: Int, val height: Int, val sps: ByteArray, val pps: ByteArray) {
    fun accepts(frame: Picture): Boolean {
        if (width != frame.width || height != frame.height) return false
        val next = frame.config ?: return true
        return sps.contentEquals(next.sps) && pps.contentEquals(next.pps)
    }
}

/** Release is a display request, not evidence. Missing/delayed callbacks may be forgotten, never invented. */
internal class PresentationLedger(private val limit: Int = 256) {
    private val submitted = LinkedHashSet<Long>()
    private val released = LinkedHashSet<Long>()
    fun queued(pts: Long) { boundedAdd(submitted, pts) }
    fun takeOutput(pts: Long) = submitted.remove(pts)
    fun requested(pts: Long) { boundedAdd(released, pts) }
    fun takeCallback(pts: Long) = released.remove(pts)
    fun reset() { submitted.clear(); released.clear() }
    private fun boundedAdd(table: MutableSet<Long>, pts: Long) {
        table.add(pts)
        if (table.size > limit) table.remove(table.first())
    }
}

/** Only accepted NEWER work creates a post-presentation obligation. Silence without pending work is healthy. */
internal class RenderProgress(private val stallMs: Long) {
    private var newest = 0L; private var shown = 0L; private var waitingSince: Long? = null
    fun submitted(pts: Long, now: Long) {
        if (pts <= newest) return
        newest = pts
        if (shown > 0 && pts > shown && waitingSince == null) waitingSince = now
    }
    fun rendered(pts: Long, now: Long) {
        if (pts <= shown || pts > newest) return
        shown = pts
        waitingSince = if (newest > shown) now else null
    }
    fun stalled(now: Long): Boolean = waitingSince?.let { now - it >= stallMs } ?: false
    fun reset() { newest = 0; shown = 0; waitingSince = null }
}

internal data class PointerPosition(val x: Long, val y: Long)
internal data class VideoRect(val left: Int, val top: Int, val width: Int, val height: Int) {
    fun point(x: Float, y: Float, captured: Boolean): PointerPosition? {
        if (!x.isFinite() || !y.isFinite() || width < 1 || height < 1) return null
        val px = x.toDouble() - left; val py = y.toDouble() - top
        if (!captured && (px < 0 || py < 0 || px >= width || py >= height)) return null
        fun normalize(p: Double, n: Int) = if (n == 1) 0L else
            (p.coerceIn(0.0, n - 1.0) * 65535.0 / (n - 1)).roundToLong()
        return PointerPosition(normalize(px, width), normalize(py, height))
    }
    companion object {
        fun fit(vw: Int, vh: Int, w: Int, h: Int): VideoRect? {
            if (minOf(vw, vh, w, h) <= 0) return null
            val width: Int; val height: Int
            if (vw.toLong() * h <= vh.toLong() * w) {
                width = vw; height = (vw.toLong() * h / w).toInt().coerceAtLeast(1)
            } else {
                height = vh; width = (vh.toLong() * w / h).toInt().coerceAtLeast(1)
            }
            return VideoRect((vw - width) / 2, (vh - height) / 2, width, height)
        }
    }
}
