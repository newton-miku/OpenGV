package org.opengv.controller.session

import android.app.Activity
import android.app.AlertDialog
import android.graphics.SurfaceTexture
import android.os.Handler
import android.os.HandlerThread
import android.os.Looper
import android.view.TextureView
import mobileapi.Client

/** One explicit connect attempt. The Activity owns back/background and must call stop(); no auto-reconnect. */
class SessionScreen(private val activity: Activity, private val client: Client, private val attempt: Long,
    private val onExit: (String) -> Unit) {
    private val ui = Handler(Looper.getMainLooper())
    private val mediaThread = HandlerThread("OpenGV-media-$attempt").apply { start() }
    private val ioThread = HandlerThread("OpenGV-control-$attempt").apply { start() }
    @Volatile private var closing = false
    @Volatile private var mediaRevoked = false
    private fun canAct() = !closing && !mediaRevoked
    private var started = false; private var silent = false; private var remaining = 0; private var exitReason: String? = null
    private val gate = ControlGate()
    private lateinit var chrome: SessionChrome; private lateinit var gestures: DesktopInput
    private var dialog: AlertDialog? = null; private var keyPad: KeyPadPolicy? = null
    private var surface: OutputSurface? = null; private var texture: SurfaceTexture? = null
    private var current: SessionViewState? = null; private var pendingConsent = false; private var notice: String? = null
    private val wire = WireControl(client, attempt, Handler(ioThread.looper), ui, ::canAct) { e ->
        if (!closing && gate.epoch == e) { gate.lock(); gestures.abandon(); notice = "控制已暂停，请重新启用"; render() }
    }
    private val media = SessionMedia(client, attempt, Handler(mediaThread.looper), ::canAct, { view ->
        ui.post { if (canAct()) observe(view) }
    }, { reason ->
        mediaRevoked = true // Close the control lane's admission before main-thread cleanup can run.
        ui.post { if (!closing) finish(reason) }
    })

    fun start() {
        check(Looper.myLooper() === ui.looper)
        if (started || closing) return
        started = true
        chrome = SessionChrome(activity, { finish(SessionMedia.ENDED) }, ::chooseConsent, ::chooseDisplay,
            { v -> click("button", v) }, { delta -> send(ControlEdge("wheel", delta, 0)) }, ::chooseKey)
        gestures = DesktopInput(chrome.viewport, { canAct() && gate.inputAllowed }, ::send)
        chrome.viewport.texture.surfaceTextureListener = object : TextureView.SurfaceTextureListener {
            override fun onSurfaceTextureAvailable(t: SurfaceTexture, w: Int, h: Int) {
                if (closing) return
                try {
                    check(surface == null); val lease = OutputSurface(t); texture = t; surface = lease; media.attach(lease)
                } catch (_: Exception) { finish(SessionMedia.VIDEO_FAILED) }
            }
            override fun onSurfaceTextureDestroyed(t: SurfaceTexture): Boolean {
                if (texture !== t) return true
                mediaRevoked = true // Stop codec receipts and input admission before detaching this exact texture.
                val releaseByView = surface?.detach() ?: true
                texture = null; surface = null
                // A destroyed preview is terminal for this attempt. Never silently bind a replacement output.
                if (!closing) finish(SessionMedia.VIDEO_FAILED)
                return releaseByView
            }
            override fun onSurfaceTextureSizeChanged(t: SurfaceTexture, w: Int, h: Int) = Unit
            override fun onSurfaceTextureUpdated(t: SurfaceTexture) = Unit // Not proof of a specific PTS.
        }
        activity.setContentView(chrome.root)
        media.refresh()
    }

    private fun observe(view: SessionViewState) {
        val e = maxOf(view.mediaEpoch, view.remote.epoch)
        if (gate.epoch != e) {
            wire.abandon(e); pendingConsent = false; notice = null; gestures.abandon(); dismissDialog()
        } else if ((gate.presented && !view.visible) || (gate.inputAllowed && !view.remote.input)) {
            pendingConsent = false; gestures.abandon(); dismissDialog()
            wire.consent(e, false) {} // Drop queued edges on same-epoch loss of picture or control.
        }
        gate.observe(e, view.visible, view.remote.input)
        if (!gate.inputAllowed) gestures.abandon()
        current = view; chrome.viewport.setVideoSize(view.w, view.h); render()
    }
    private fun render() {
        if (!started || closing) return
        if (keyPad?.active == false) dismissDialog()
        val v = current ?: return
        val (label, cover) = when {
            v.remote.state == "connecting" -> v.remote.hint to v.remote.hint
            gate.switching -> "正在切换显示屏" to "等待所选屏幕的新画面"
            !v.visible -> "已获授权 · 等待实际画面" to "正在等待当前屏幕的可解码画面"
            pendingConsent -> "正在更新控制权限" to null
            gate.inputAllowed -> "控制已启用 · 轻点左击，拖动，长按右击，双指滚动" to null
            else -> (notice ?: "只读模式 · 画面已呈现") to null
        }
        val active = v.remote.active.takeIf { id -> v.remote.displays.any { it.index == id } }
        val showDisplays = v.remote.canSwitch && v.remote.displays.size > 1
        chrome.show(label, cover, gate.eligible && !pendingConsent, gate.inputAllowed, gate.eligible && !pendingConsent && showDisplays,
            if (active == null) "显示屏" else "显示屏 ${active + 1}")
    }
    private fun send(edge: ControlEdge): Boolean = canAct() && gate.inputAllowed && wire.send(gate.epoch, edge)
    private fun click(kind: String, code: Long) {
        if (send(ControlEdge(kind, code, 1))) send(ControlEdge(kind, code, 0))
    }
    private fun chooseConsent() {
        if (closing || !gate.eligible || pendingConsent) return
        val e = gate.epoch
        if (gate.accepted) { setConsent(e, false); return }
        showDialog(AlertDialog.Builder(activity).setTitle("启用远程控制？")
            .setMessage("轻触、拖动、滚动和按键将发送到对方电脑。切换显示屏或结束会话后需要重新启用。")
            .setNegativeButton("保持只读", null).setPositiveButton("启用控制") { _, _ -> setConsent(e, true) })
    }
    private fun setConsent(e: Long, enabled: Boolean) {
        if (closing || !gate.eligible || gate.epoch != e || pendingConsent) return
        gate.lock(); gestures.abandon(); notice = null; pendingConsent = true; render()
        wire.consent(e, enabled) { ok ->
            if (closing || e != gate.epoch) return@consent
            pendingConsent = false; gate.acknowledge(e, ok && enabled)
            notice = if (!ok && enabled) "当前屏幕不允许控制" else null
            if (ok && enabled) chrome.viewport.requestFocus()
            media.refresh(); render()
        }
    }
    private fun chooseDisplay() {
        val s = current?.remote ?: return
        if (closing || !gate.eligible || pendingConsent || !s.canSwitch || s.displays.size < 2) return
        val e = gate.epoch; val choices = s.displays
        val labels = choices.map { d -> if (d.index == s.active) "${d.label} · 当前" else d.label }.toTypedArray()
        showDialog(AlertDialog.Builder(activity).setTitle("选择显示屏").setItems(labels) { _, n ->
            val id = choices[n].index; val newest = current?.remote ?: return@setItems
            if (closing || !gate.eligible || e != gate.epoch || id == newest.active || !newest.canSwitch || newest.displays.none { it.index == id }) return@setItems
            gate.switchRequested(); gestures.abandon(); notice = null; render()
            wire.switch(e, id) { ok ->
                if (!ok) { gate.switchRejected(e); notice = "切换未完成，控制保持关闭" }
                media.refresh(); render()
            }
        }.setNegativeButton("取消", null))
    }
    private fun chooseKey() {
        if (!canAct() || !gate.inputAllowed) return
        val pad = KeyPadPolicy(gate.epoch, { e -> canAct() && gate.epoch == e && gate.inputAllowed }, wire::send)
        showDialog(remoteKeyPad(activity) { key, shift ->
            if (keyPad === pad && dialog?.isShowing == true && !pad.press(key, shift)) dismissDialog()
        }, pad)
    }
    private fun showDialog(builder: AlertDialog.Builder, pad: KeyPadPolicy? = null) {
        dismissDialog(); gestures.releaseHeld()
        if (pad?.active == false) { pad.close(); return }
        val d = builder.create(); dialog = d; keyPad = pad
        d.setOnDismissListener {
            pad?.close()
            if (dialog === d) { dialog = null; keyPad = null }
        }
        d.show()
    }
    private fun dismissDialog() {
        keyPad?.close(); keyPad = null
        val old = dialog; dialog = null; old?.dismiss()
    }

    /** Stop is idempotent, and suppresses a pending exit callback, including when onPause races with END. */
    fun stop() {
        check(Looper.myLooper() === ui.looper); silent = true; finish(null)
    }
    private fun finish(reason: String?) {
        if (closing) return
        closing = true; exitReason = reason; remaining = 2
        dismissDialog(); gate.lock()
        if (::gestures.isInitialized) gestures.abandon()
        if (::chrome.isInitialized) { chrome.show("正在结束会话", "会话已停止", false, false, false, "显示屏") }
        media.close { mediaThread.quitSafely(); ui.post { retired() } }
        wire.close { ioThread.quitSafely(); ui.post { retired() } }
    }
    private fun retired() {
        if (--remaining != 0) return
        val reason = exitReason; exitReason = null
        if (!silent && reason != null && !activity.isFinishing && !activity.isDestroyed) onExit(reason)
    }
}
