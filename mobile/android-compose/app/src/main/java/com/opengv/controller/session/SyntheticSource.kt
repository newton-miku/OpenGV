package com.opengv.controller.session

import android.graphics.Color
import android.graphics.Paint
import android.media.MediaCodec
import android.media.MediaCodecInfo
import android.media.MediaFormat
import android.os.Bundle
import android.util.Log
import android.view.Surface
import java.util.concurrent.atomic.AtomicBoolean

/**
 * 自检用画面源：把一张动的图编码成 Annex B，再喂给同一个会话内核。
 *
 * 只在「设置 → 自检 → 演示画面」时使用，用来在没有桌面端的情况下验证
 * 解码、呈现证据与输入闸门，不参与真实会话。
 */
class SyntheticSource(private val onAccessUnit: (ByteArray) -> Unit) {

    companion object {
        const val WIDTH = 1280
        const val HEIGHT = 720
        private const val FRAME_US = 33_000L
        private const val TAG = "OgvSynthetic"
    }

    private val codec = MediaCodec.createEncoderByType("video/avc")
    private val surface: Surface
    private val running = AtomicBoolean(false)
    private val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply { color = Color.WHITE; textSize = 64f }
    private var thread: Thread? = null
    private var tick = 0
    private var csd: ByteArray? = null
    private var prepend = true

    init {
        // 编码器不一定接受带内参数集，先试带内，再退回单独重放 csd。
        if (!configure(true)) {
            codec.reset()
            prepend = false
            if (!configure(false)) {
                throw IllegalStateException("编码器拒绝了 $WIDTH x $HEIGHT")
            }
        }
        surface = codec.createInputSurface()
        codec.start()
    }

    private fun configure(prependHeaders: Boolean): Boolean {
        val format = MediaFormat.createVideoFormat("video/avc", WIDTH, HEIGHT)
        format.setInteger(MediaFormat.KEY_COLOR_FORMAT, MediaCodecInfo.CodecCapabilities.COLOR_FormatSurface)
        format.setInteger(MediaFormat.KEY_BIT_RATE, 4_000_000)
        format.setInteger(MediaFormat.KEY_FRAME_RATE, 30)
        format.setInteger(MediaFormat.KEY_I_FRAME_INTERVAL, 1)
        if (prependHeaders) format.setInteger(MediaFormat.KEY_PREPEND_HEADER_TO_SYNC_FRAMES, 1)
        return try {
            codec.configure(format, null, null, MediaCodec.CONFIGURE_FLAG_ENCODE)
            true
        } catch (e: IllegalArgumentException) {
            Log.w(TAG, "configure(prepend=$prependHeaders) rejected: ${e.message}")
            false
        }
    }

    fun start() {
        if (!running.compareAndSet(false, true)) return
        thread = Thread({ loop() }, "ogv-synthetic").also { it.start() }
    }

    fun stop() {
        running.set(false)
        thread?.join(1_000)
        thread = null
        try { codec.stop() } catch (_: Exception) {}
        try { codec.release() } catch (_: Exception) {}
        try { surface.release() } catch (_: Exception) {}
    }

    /** 换代后内核要重新等关键帧，参数集必须紧跟着同步帧一起再来一次。 */
    fun requestKeyFrame() {
        csd?.let { onAccessUnit(it.copyOf()) }
        try {
            codec.setParameters(Bundle().apply { putInt(MediaCodec.PARAMETER_KEY_REQUEST_SYNC_FRAME, 0) })
        } catch (_: Exception) {
        }
    }

    private fun loop() {
        val info = MediaCodec.BufferInfo()
        var next = System.nanoTime()
        while (running.get()) {
            try {
                draw()
                next += FRAME_US * 1000
                val wait = (next - System.nanoTime()) / 1_000_000
                if (wait > 0) Thread.sleep(wait)
                drain(info)
            } catch (_: InterruptedException) {
                return
            } catch (e: Exception) {
                Log.w(TAG, "loop stopped: ${e.message}")
                return
            }
        }
    }

    private fun draw() {
        val canvas = surface.lockCanvas(null)
        try {
            tick++
            canvas.drawColor(Color.rgb(18, 24, 32))
            paint.color = Color.rgb(76, 141, 255)
            canvas.drawRect(0f, 0f, WIDTH.toFloat(), 8f, paint)
            paint.color = Color.WHITE
            canvas.drawText("OpenGV 远程", 64f, 140f, paint)
            paint.color = Color.rgb(53, 208, 127)
            canvas.drawText("演示画面 #$tick", 64f, 240f, paint)
            paint.color = Color.rgb(255, 180, 84)
            canvas.drawCircle(120f + (tick * 9) % (WIDTH - 240), 460f, 64f, paint)
            paint.color = Color.rgb(76, 141, 255)
            canvas.drawRect(64f, 600f, 64f + (tick * 6) % (WIDTH - 128), 632f, paint)
        } finally {
            surface.unlockCanvasAndPost(canvas)
        }
    }

    private fun captureCsd(format: MediaFormat) {
        val parts = ArrayList<ByteArray>(2)
        for (key in listOf("csd-0", "csd-1")) {
            val b = try { format.getByteBuffer(key) } catch (_: Exception) { null } ?: continue
            val arr = ByteArray(b.remaining())
            b.get(arr)
            if (arr.isNotEmpty()) parts.add(arr)
        }
        if (parts.isEmpty()) return
        var total = 0
        for (p in parts) total += p.size
        val joined = ByteArray(total)
        var at = 0
        for (p in parts) {
            System.arraycopy(p, 0, joined, at, p.size)
            at += p.size
        }
        deliverCsd(joined)
    }

    private fun deliverCsd(bytes: ByteArray) {
        csd = bytes
        Log.i(TAG, "csd bytes=${bytes.size} in-band=$prepend")
        onAccessUnit(bytes)
    }

    private fun drain(info: MediaCodec.BufferInfo) {
        while (true) {
            val index = codec.dequeueOutputBuffer(info, 0)
            if (index == MediaCodec.INFO_OUTPUT_FORMAT_CHANGED) {
                captureCsd(codec.outputFormat)
                continue
            }
            if (index == MediaCodec.INFO_TRY_AGAIN_LATER) return
            if (index < 0) continue
            val buffer = codec.getOutputBuffer(index)
            if (info.flags and MediaCodec.BUFFER_FLAG_CODEC_CONFIG != 0) {
                if (buffer != null && info.size > 0) {
                    val csdBytes = ByteArray(info.size)
                    buffer.position(info.offset)
                    buffer.get(csdBytes)
                    deliverCsd(csdBytes)
                }
                codec.releaseOutputBuffer(index, false)
                continue
            }
            if (buffer != null && info.size > 0) {
                val au = ByteArray(info.size)
                buffer.position(info.offset)
                buffer.get(au)
                onAccessUnit(au)
            }
            codec.releaseOutputBuffer(index, false)
        }
    }
}
