package org.opengv.controller.session

import android.content.Context
import android.graphics.Color
import android.graphics.SurfaceTexture
import android.view.Gravity
import android.view.Surface
import android.view.TextureView
import android.view.View
import android.widget.FrameLayout
import android.widget.TextView

/** TextureView owns its texture while attached. A detached texture stays alive until the producer is done. */
internal class OutputSurface(texture: SurfaceTexture) {
    val surface = Surface(texture)
    private val texture = texture
    private var detached = false
    private var producerDone = false

    // Return value is passed to onSurfaceTextureDestroyed: true means Android will release it.
    @Synchronized fun detach(): Boolean {
        detached = true
        return producerDone
    }
    @Synchronized fun finish() {
        if (producerDone) return
        producerDone = true
        try { surface.release() } finally { if (detached) texture.release() }
    }
}

/** The view's actual child bounds are the remote image; the padding around it is not an input target. */
internal class DesktopViewport(context: Context) : FrameLayout(context) {
    val texture = TextureView(context)
    private val cover = TextView(context).apply {
        gravity = Gravity.CENTER
        setBackgroundColor(Color.rgb(10, 25, 31)); setTextColor(Color.WHITE)
        setPadding(16, 12, 16, 12); textSize = 16f
        importantForAccessibility = View.IMPORTANT_FOR_ACCESSIBILITY_NO
    }
    private var sourceW = 0; private var sourceH = 0
    private var laidOut: VideoRect? = null
    init {
        setBackgroundColor(Color.BLACK)
        isFocusableInTouchMode = true; isClickable = true
        contentDescription = "远程桌面画面"
        texture.importantForAccessibility = View.IMPORTANT_FOR_ACCESSIBILITY_NO
        addView(texture); addView(cover)
    }
    fun setVideoSize(w: Int, h: Int) {
        if (sourceW == w && sourceH == h) return
        sourceW = w; sourceH = h; laidOut = null; requestLayout()
    }
    fun showWaiting(text: String?) {
        if (text != null && cover.text != text) cover.text = text
        cover.visibility = if (text == null) View.GONE else View.VISIBLE
    }
    fun point(x: Float, y: Float, captured: Boolean) = laidOut?.point(x, y, captured)

    override fun onMeasure(wSpec: Int, hSpec: Int) {
        super.onMeasure(wSpec, hSpec)
        val fit = VideoRect.fit(measuredWidth, measuredHeight, sourceW, sourceH) ?: return
        texture.measure(MeasureSpec.makeMeasureSpec(fit.width, MeasureSpec.EXACTLY),
            MeasureSpec.makeMeasureSpec(fit.height, MeasureSpec.EXACTLY))
    }
    override fun onLayout(changed: Boolean, l: Int, t: Int, r: Int, b: Int) {
        super.onLayout(changed, l, t, r, b)
        laidOut = VideoRect.fit(r - l, b - t, sourceW, sourceH)?.also { rect ->
            texture.layout(rect.left, rect.top, rect.left + rect.width, rect.top + rect.height)
        }
    }
}
