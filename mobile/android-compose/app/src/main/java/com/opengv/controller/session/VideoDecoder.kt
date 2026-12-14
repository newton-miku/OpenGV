package com.opengv.controller.session

import android.media.MediaCodec
import android.media.MediaFormat
import android.view.Surface
import java.util.ArrayDeque

/**
 * Surface decoder fed with complete access units. The codec is configured
 * without csd-0/csd-1, so a picture can only appear when the stream itself
 * carried SPS and PPS — the same contract the M0a gate enforces.
 */
class VideoDecoder(
    private val surface: Surface,
    private val onDecoded: () -> Unit,
    private val onPresented: () -> Unit,
    private val onVideoSize: (Int, Int) -> Unit,
    private val onFailure: (String) -> Unit,
) {
    private val lock = Any()
    private val inputs = ArrayDeque<Int>()
    private data class UnitToDecode(val data: ByteArray, val queued: () -> Boolean, val rendered: () -> Boolean)
    private val pending = ArrayDeque<UnitToDecode>()
    private val receipts = PresentationLedger()
    private var codec: MediaCodec? = null
    private var ptsUs = 0L
    private var started = false
    var needsKey = true
        private set

    fun start() {
        if (started) return
        started = true
        try {
            val c = MediaCodec.createDecoderByType(MediaFormat.MIMETYPE_VIDEO_AVC)
            codec = c
            val format = MediaFormat.createVideoFormat(MediaFormat.MIMETYPE_VIDEO_AVC, 1280, 720)
            c.setCallback(
                object : MediaCodec.Callback() {
                    override fun onInputBufferAvailable(mc: MediaCodec, index: Int) {
                        synchronized(lock) {
                            if (!started || codec !== mc) return
                            inputs.addLast(index)
                            drainLocked()
                        }
                    }

                    override fun onOutputBufferAvailable(
                        mc: MediaCodec,
                        index: Int,
                        info: MediaCodec.BufferInfo,
                    ) {
                        try {
                            val picture = info.size > 0 && info.flags and MediaCodec.BUFFER_FLAG_CODEC_CONFIG == 0
                            val render = synchronized(lock) { started && codec === mc && picture }
                            mc.releaseOutputBuffer(index, render)
                            if (render) onDecoded()
                        } catch (e: IllegalStateException) {
                            // codec was torn down between callback and release
                        }
                    }

                    override fun onError(mc: MediaCodec, e: MediaCodec.CodecException) {
                        onFailure(e.message ?: "解码器异常")
                    }

                    override fun onOutputFormatChanged(mc: MediaCodec, format: MediaFormat) {
                        val w = format.getInteger(MediaFormat.KEY_WIDTH)
                        val h = format.getInteger(MediaFormat.KEY_HEIGHT)
                        if (w > 0 && h > 0) onVideoSize(w, h)
                    }
                },
                null,
            )
            c.configure(format, surface, null, 0)
            c.setOnFrameRenderedListener({ source, stamp, _ ->
                val accepted = synchronized(lock) {
                    started && codec === source && receipts.confirm(stamp)
                }
                if (accepted) onPresented()
            }, null)
            c.start()
        } catch (e: Exception) {
            stop()
            onFailure(e.message ?: "解码器启动失败")
        }
    }

    private fun drainLocked() {
        val c = codec ?: return
        while (inputs.isNotEmpty() && pending.isNotEmpty()) {
            val index = inputs.removeFirst()
            val au = pending.removeFirst()
            val buffer = c.getInputBuffer(index) ?: continue
            buffer.clear()
            if (au.data.size > buffer.remaining()) {
                onFailure("视频帧超过解码器输入容量")
                return
            }
            buffer.put(au.data)
            ptsUs += 33_333L
            try {
                c.queueInputBuffer(index, 0, au.data.size, ptsUs, 0)
                // Submitted follows the successful codec call; Rendered waits for this exact output PTS.
                if (au.queued()) {
                    needsKey = false
                    receipts.queued(ptsUs, au.rendered)
                }
            } catch (e: IllegalStateException) {
                return
            }
        }
    }

    /** Bounded: a slow decoder drops the oldest unit instead of growing forever. */
    fun submit(au: ByteArray, queued: () -> Boolean, rendered: () -> Boolean) {
        synchronized(lock) {
            if (!started) return
            if (pending.size >= 8) pending.removeFirst()
            pending.addLast(UnitToDecode(au, queued, rendered))
            drainLocked()
        }
    }

    fun stop() {
        val c: MediaCodec?
        synchronized(lock) {
            started = false
            needsKey = true
            inputs.clear()
            pending.clear()
            receipts.clear()
            c = codec
            codec = null
        }
        if (c == null) return
        try {
            c.stop()
        } catch (e: Exception) {
        }
        try {
            c.release()
        } catch (e: Exception) {
        }
    }
}
