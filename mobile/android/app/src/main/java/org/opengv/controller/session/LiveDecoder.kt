package org.opengv.controller.session

import android.media.MediaCodec
import android.media.MediaFormat
import android.os.Handler
import android.os.SystemClock
import android.view.Surface
import java.nio.ByteBuffer
import java.util.ArrayDeque

/** All methods and codec callbacks run on the media looper. There is no finite clip, synthetic frame or EOS. */
internal class LiveDecoder(
    private val handler: Handler, private val surface: Surface, private val live: () -> Boolean,
    private val next: () -> Picture?, private val submitted: (Long, Long) -> Boolean,
    private val rendered: (Long, Long) -> Boolean, private val firstPresented: () -> Unit,
    private val failed: () -> Unit,
) {
    var epoch = 0L; private set
    var shown = false; private set
    var config: AvcConfig? = null; private set
    private var codec: MediaCodec? = null
    private var first: Picture? = null
    private var lastPTS = 0L
    private val buffers = ArrayDeque<Int>()
    private val receipts = PresentationLedger()
    private val progress = RenderProgress(10_000)
    fun stalled(now: Long) = progress.stalled(now)

    /** No input available yet is normal; keep the empty codec slot and never queue a dummy buffer. */
    fun pump() {
        repeat(8) {
            if (!live()) return
            val current = codec
            if (current != null && buffers.isEmpty()) return
            val frame = first ?: next() ?: return
            first = null
            if (frame.epoch < epoch) return@repeat
            if (frame.epoch != epoch || current == null) {
                if (frame.epoch != epoch) invalidate(frame.epoch)
                val settings = frame.config ?: return@repeat // Never prime a codec with dependent pictures.
                configure(settings, frame)
                return // Newly created decoder owns a new set of input-buffer indexes.
            }
            check(config!!.accepts(frame)) { "同一解码代的配置发生变化" }
            check(frame.pts > lastPTS) { "视频时间戳未递增" }
            val slot = buffers.removeFirst()
            val dst = checkNotNull(current.getInputBuffer(slot))
            dst.clear()
            check(dst.remaining() >= frame.bytes.size) { "解码输入缓冲区不足" }
            dst.put(frame.bytes)
            current.queueInputBuffer(slot, 0, frame.bytes.size, frame.pts,
                if (frame.key) MediaCodec.BUFFER_FLAG_KEY_FRAME else 0)
            lastPTS = frame.pts
            if (live() && submitted(epoch, frame.pts)) {
                receipts.queued(frame.pts); progress.submitted(frame.pts, SystemClock.elapsedRealtime())
            }
        }
    }

    private fun configure(settings: AvcConfig, idr: Picture) {
        check(surface.isValid)
        val format = MediaFormat.createVideoFormat(MediaFormat.MIMETYPE_VIDEO_AVC, settings.width, settings.height)
        format.setByteBuffer("csd-0", ByteBuffer.wrap(settings.sps))
        format.setByteBuffer("csd-1", ByteBuffer.wrap(settings.pps))
        format.setInteger(MediaFormat.KEY_MAX_INPUT_SIZE,
            maxOf(idr.bytes.size, minOf(settings.width * settings.height * 3 / 2, Picture.MAX_BYTES)))
        val active = MediaCodec.createDecoderByType(MediaFormat.MIMETYPE_VIDEO_AVC)
        codec = active // close() also owns cleanup if configure/start fails partway through.
        config = settings; first = idr
        active.setCallback(callback, handler)
        active.configure(format, surface, null, 0)
        active.setOnFrameRenderedListener({ source, pts, _ ->
            current(source) {
                check(surface.isValid)
                if (receipts.takeCallback(pts) && live() && rendered(epoch, pts)) {
                    progress.rendered(pts, SystemClock.elapsedRealtime())
                    if (!shown) { shown = true; firstPresented() }
                }
            }
        }, handler)
        active.start()
    }

    private val callback = object : MediaCodec.Callback() {
        override fun onInputBufferAvailable(source: MediaCodec, index: Int) = current(source) {
            buffers.addLast(index); pump()
        }
        override fun onOutputBufferAvailable(source: MediaCodec, index: Int, info: MediaCodec.BufferInfo) = current(source) {
            val payload = info.size > 0 && (info.flags and MediaCodec.BUFFER_FLAG_CODEC_CONFIG) == 0
            val pts = info.presentationTimeUs
            val display = payload && receipts.takeOutput(pts) && surface.isValid
            source.releaseOutputBuffer(index, display) // Live receiver: show promptly, never fabricate a presentation receipt here.
            if (display) receipts.requested(pts)
        }
        override fun onOutputFormatChanged(source: MediaCodec, fmt: MediaFormat) = Unit // Format is not a receipt.
        override fun onError(source: MediaCodec, error: MediaCodec.CodecException) {
            if (source === codec && live()) failed()
        }
    }

    private inline fun current(source: MediaCodec, block: () -> Unit) {
        if (source !== codec || !live()) return // Late indexes and receipts cannot operate the replacement codec/Surface.
        try { block() } catch (_: Exception) { failed() } catch (_: LinkageError) { failed() }
    }

    fun invalidate(newEpoch: Long) {
        val old = codec
        codec = null; config = null; first = null; shown = false
        buffers.clear(); receipts.reset(); progress.reset(); lastPTS = 0; epoch = newEpoch
        old?.release() // Invalidated before releasing; no flush/reuse of old buffer indexes.
    }
}
