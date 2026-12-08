package org.opengv.controller.session

import android.app.Activity
import android.app.AlertDialog
import android.content.ClipboardManager
import android.graphics.SurfaceTexture
import android.os.Handler
import android.os.HandlerThread
import android.os.Looper
import android.text.InputType
import android.view.TextureView
import android.widget.EditText
import mobileapi.Client

/**
 * One explicit connect attempt. The Activity owns back/background and must call stop(); nothing here retries by itself.
 * A failed attempt shows a reason card, and only the user's tap may hand the Activity a new request.
 */
class SessionScreen(private val activity: Activity, private val client: Client, private val attempt: Long,
    private val onExit: (String) -> Unit, private val onReconnect: (ReconnectRequest) -> Unit = {}) {
    private val ui = Handler(Looper.getMainLooper())
    private val mediaThread = HandlerThread("OpenGV-media-$attempt").apply { start() }
    private val ioThread = HandlerThread("OpenGV-control-$attempt").apply { start() }
    private val io = Handler(ioThread.looper)
    @Volatile private var closing = false
    @Volatile private var mediaRevoked = false
    private fun canAct() = !closing && !mediaRevoked
    private var started = false; private var silent = false; private var remaining = 0; private var exitReason: String? = null
    private val gate = ControlGate()
    private lateinit var chrome: SessionChrome; private lateinit var gestures: DesktopInput
    private var dialog: AlertDialog? = null; private var keyPad: KeyPadPolicy? = null
    private var surface: OutputSurface? = null; private var texture: SurfaceTexture? = null
    private var current: SessionViewState? = null; private var pendingConsent = false; private var notice: String? = null
    // 声音与剪贴板同步都是本地开关：默认关闭，打开后才占资源、才算同意。
    @Volatile private var audioOn = false; private var clipOn = false
    private var audioView: AudioView? = null; private var clipView: ClipView? = null
    private var audioEpoch = 0L; private var clipEpoch = 0L; private var clipWriteBlocked = false
    @Volatile private var audioSink: AudioSink? = null; private var audioThread: HandlerThread? = null
    private var audioLane: Handler? = null; private var audioTicks = 0; private var clipTicks = 0
    private var lastClipText = ""
    private val clipboard by lazy { ClipboardBridge(activity) }
    private val clipListener = ClipboardManager.OnPrimaryClipChangedListener { if (clipOn && canAct()) publishLocalClipboard() }

    /** 置顶是本地偏好：默认把「远程控制」和输入模式放在【操作】旁，其余由用户在控制中心长按加星。 */
    private val pinned = linkedSetOf("control.toggle", "input.mode")

    private val actions = object : SessionActions {
        override fun leave() { finish(SessionMedia.ENDED) }
        override fun chooseConsent() = this@SessionScreen.chooseConsent()
        override fun chooseQuality() = this@SessionScreen.chooseQuality()
        override fun chooseFrameRate() = this@SessionScreen.chooseFrameRate()
        override fun switchDisplay(index: Long) = this@SessionScreen.switchTo(index)
        override fun keyboard() = this@SessionScreen.chooseKey()
        override fun showDesktop() = this@SessionScreen.shortcut(0x44L, "显示桌面")
        override fun allWindows() = this@SessionScreen.shortcut(0x09L, "所有窗口")
        override fun togglePin(id: String) {
            if (!pinned.remove(id)) pinned.add(id)
            render()
        }
    }

    private val wire = WireControl(client, attempt, Handler(ioThread.looper), ui, ::canAct) { e ->
        if (!closing && gate.epoch == e) { gate.lock(); gestures.abandon(); notice = "控制已暂停，请重新启用"; render() }
    }
    private val media = SessionMedia(client, attempt, Handler(mediaThread.looper), ::canAct, { view ->
        ui.post { if (canAct()) observe(view) }
    }, { reason ->
        mediaRevoked = true // Close the control lane's admission before main-thread cleanup can run.
        ui.post { stopped(reason) }
    })

    fun start() {
        check(Looper.myLooper() === ui.looper)
        if (started || closing) return
        started = true
        chrome = SessionChrome(activity, actions) { dialog != null }
        gestures = DesktopInput(chrome.viewport, { canAct() && gate.inputAllowed }, ::send) { edge ->
            chrome.touchPicture(edge)
        }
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
        chrome.attachWindow()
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
        rearmAux(view.remote.epoch)
        current = view; chrome.viewport.setVideoSize(view.w, view.h); render()
    }

    private fun render() {
        if (!started || closing) return
        if (keyPad?.active == false) dismissDialog()
        val v = current ?: return
        val m = inputMode()
        val (label, cover) = when {
            v.remote.state == "connecting" -> v.remote.hint to v.remote.hint
            gate.switching -> "正在切换显示屏" to "等待所选屏幕的新画面"
            !v.visible -> "已获授权 · 等待实际画面" to "正在等待当前屏幕的可解码画面"
            pendingConsent -> "正在更新控制权限" to null
            gate.inputAllowed -> "控制已启用 · ${m.label} · ${m.hint}" to null
            else -> (notice ?: "只读模式 · ${m.label} · 画面已呈现") to null
        }
        val mode = when {
            !v.visible -> MenuMode.CONTROL_CENTER   // 画面未到时只留「操作」，与 §3.1 mode5 极简一致
            else -> MenuMode.DESKTOP               // 声音回传未接入前 mode4 收敛为 mode0
        }
        chrome.render(ChromeState(label, cover, gate.inputAllowed, mode, sections(v), pinned))
    }

    private fun sections(v: SessionViewState): List<ControlSection> {
        val q = v.remote.quality
        val remote = v.remote
        val active = remote.active.takeIf { id -> remote.displays.any { it.index == id } }
        val out = ArrayList<ControlSection>(5)

        val graphic = ArrayList<ControlRow>(3)
        graphic.add(ControlRow(
            id = "quality.preset", title = "预设画质", value = q.summary(),
            note = listOfNotNull(q.ceilingNote(), q.appliedNote(), q.colourNote()).joinToString("；").ifEmpty { null },
            enabled = q.supported && !q.pending, pinnable = true) { chooseQuality() })
        graphic.add(ControlRow(
            id = "quality.fps", title = "帧率上限",
            value = when {
                q.pending && q.requestedFps > 0 -> "已请求 ${q.requestedFps} fps"
                q.appliedFps > 0 -> "${q.appliedFps} fps"
                else -> "跟随被控端"
            },
            note = if (q.peerHz > 0) "被控端显示器 ${q.peerHz} Hz" else null,
            enabled = q.supported && !q.pending) { chooseFrameRate() })
        graphic.add(ControlRow(
            id = "quality.custom", title = "自定义码率",
            value = if (q.appliedKbps > 0) "${QualityCatalog.mbps(q.appliedKbps)} Mbps" else "未设置",
            enabled = q.supported && !q.pending) { chooseCustom() })
        out.add(ControlSection("帧率与画面", graphic))

        out.add(soundControlSection(audioView, audioOn, clipView, clipOn, clipWriteBlocked,
            gate.eligible && !pendingConsent, ::toggleAudio, ::toggleClipboard))

        out.add(textControlSection())

        if (remote.canSwitch && remote.displays.size > 1) {
            out.add(ControlSection("多显示屏管理", remote.displays.map { d ->
                ControlRow(
                    id = "display.${d.index}", title = d.label,
                    value = if (d.index == active) "当前" else "切换",
                    enabled = gate.eligible && !pendingConsent) { switchTo(d.index) }
            }))
        }

        val pointer = ArrayList<ControlRow>(7)
        val input = inputMode()
        pointer.add(ControlRow(
            id = "input.mode", title = "输入 ${input.label}", value = "点按切换",
            note = input.hint, enabled = ::gestures.isInitialized, pinnable = true) { cycleInputMode() })
        pointer.add(ControlRow("pointer.keyboard", "远程键盘", if (gate.inputAllowed) "打开" else "需启用控制",
            enabled = gate.inputAllowed) { chooseKey() })
        pointer.add(ControlRow("pointer.left", "左键单击", "发送一次左击", enabled = gate.inputAllowed) { click("button", 1L) })
        pointer.add(ControlRow("pointer.right", "右键单击", "发送一次右击", enabled = gate.inputAllowed) { click("button", 2L) })
        pointer.add(ControlRow("pointer.middle", "中键单击", "发送一次中击", enabled = gate.inputAllowed) { click("button", 3L) })
        pointer.add(ControlRow("pointer.up", "向上滚动", "滚轮上滚一格", enabled = gate.inputAllowed) {
            send(ControlEdge("wheel", -120L, 0L))
        })
        pointer.add(ControlRow("pointer.down", "向下滚动", "滚轮下滚一格", enabled = gate.inputAllowed) {
            send(ControlEdge("wheel", 120L, 0L))
        })
        out.add(ControlSection("键盘与鼠标", pointer))

        out.add(ControlSection("安全", listOf(ControlRow(
            id = "control.toggle", title = "远程控制",
            value = when {
                pendingConsent -> "正在更新"
                gate.inputAllowed -> "已开启"
                gate.eligible -> "未开启"
                else -> "等待画面"
            },
            note = if (gate.inputAllowed) "对方可以看到并接受你的操作" else "默认只读，只有你主动开启后才发送输入",
            enabled = gate.eligible && !pendingConsent, pinnable = true) { chooseConsent() })))

        out.add(ControlSection("更多", listOf(ControlRow(
            id = "session.leave", title = "结束会话", value = "",
            note = "回到连接列表，本次连接不会自动重连。") { finish(SessionMedia.ENDED) })))
        return out
    }

    private fun send(edge: ControlEdge): Boolean = canAct() && gate.inputAllowed && wire.send(gate.epoch, edge)

    private fun inputMode(): InputMode = if (::gestures.isInitialized) gestures.mode else InputPreference.mode

    /** Mode switching is local and idempotent: the same mode is a no-op, a switch releases held keys/buttons. */
    private fun cycleInputMode() {
        if (!::gestures.isInitialized || !canAct()) return
        val next = gestures.setMode(inputMode().next())
        chrome.announce("输入模式已切到${next.label}：${next.hint}")
        render()
    }

    private fun click(kind: String, code: Long) {
        if (send(ControlEdge(kind, code, 1))) send(ControlEdge(kind, code, 0))
    }

    /** Win+D / Win+Tab are absent from RemoteKeys; the host expects the modifier held around the key. */
    private fun shortcut(key: Long, name: String) {
        if (!gate.inputAllowed) { notice = "请先启用控制"; render(); return }
        if (!send(ControlEdge("key", LWIN, 1))) return
        if (!send(ControlEdge("key", key, 1))) { send(ControlEdge("key", LWIN, 0)); return }
        send(ControlEdge("key", key, 0))
        send(ControlEdge("key", LWIN, 0))
        chrome.announce("已发送$name 快捷键")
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


    private fun switchTo(id: Long) {
        val s = current?.remote ?: return
        if (closing || !gate.eligible || pendingConsent || !s.canSwitch) return
        val e = gate.epoch
        if (id == s.active || s.displays.none { it.index == id }) return
        gate.switchRequested(); gestures.abandon(); notice = null; dismissDialog(); render()
        wire.switch(e, id) { ok ->
            if (!ok) { gate.switchRejected(e); notice = "切换未完成，控制保持关闭" }
            media.refresh(); render()
        }
    }

    private fun chooseQuality() {
        val q = current?.remote?.quality ?: return
        if (closing || !gate.eligible) return
        if (!q.supported) { notice = "被控端不支持画质调整"; render(); return }
        val view = QualityPicker.tiers(activity, q, { tier -> pickTier(tier) }, { chooseCustom() })
        showDialog(AlertDialog.Builder(activity).setTitle("预设画质").setView(view).setNegativeButton("关闭", null))
    }

    private fun pickTier(tier: QualityTier) = requestQuality(tier.kbps, tier.fps)

    private fun chooseFrameRate() {
        val q = current?.remote?.quality ?: return
        if (closing || !gate.eligible) return
        if (!q.supported) { notice = "被控端不支持画质调整"; render(); return }
        val base = if (q.knownKbps > 0) q.knownKbps else q.requestedKbps
        val view = QualityPicker.frames(activity, q) { fps -> requestQuality(base, fps) }
        showDialog(AlertDialog.Builder(activity).setTitle("帧率上限").setView(view).setNegativeButton("关闭", null))
    }

    private fun chooseCustom() {
        val q = current?.remote?.quality ?: return
        if (closing || !gate.eligible) return
        if (!q.supported) { notice = "被控端不支持画质调整"; render(); return }
        val view = QualityPicker.custom(activity, q) { kbps -> requestQuality(kbps, q.appliedFps) }
        showDialog(AlertDialog.Builder(activity).setTitle("自定义码率").setView(view).setNegativeButton("关闭", null))
    }

    private fun requestQuality(kbps: Int, fps: Int) {
        val e = gate.epoch
        if (closing || e <= 0 || !canAct()) return
        val q = current?.remote?.quality ?: return
        if (q.pending) { chrome.announce("上一次画质请求仍在等待被控端确认"); return }
        dismissDialog()
        wire.quality(e, kbps.toLong(), fps.toLong(), 0L) { ok ->
            if (closing || e != gate.epoch) return@quality
            if (!ok) { notice = "画质请求未发出，可重试"; render() } else {
                chrome.announce("已请求 ${QualityCatalog.mbps(kbps)} Mbps" +
                    if (fps > 0) " · $fps fps" else "，帧率沿用当前值")
            }
            media.refresh()
        }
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
            if (::chrome.isInitialized) chrome.wake() // 面板收起后重新起算自动隐藏，别让菜单停在收起状态。
        }
        d.show()
    }
    private fun dismissDialog() {
        keyPad?.close(); keyPad = null
        val old = dialog; dialog = null; old?.dismiss()
    }

    /** 返回键先收会话内的浮层；true 表示这次返回被会话吃掉，不结束连接。 */
    fun back(): Boolean = !closing && ::chrome.isInitialized && chrome.back()

    /** Stop is idempotent, and suppresses a pending exit callback, including when onPause races with END. */
    fun stop() {
        check(Looper.myLooper() === ui.looper); silent = true; finish(null)
    }
    private fun finish(reason: String?) {
        if (closing) return
        closing = true; exitReason = reason; remaining = 2
        dismissDialog(); gate.lock()
        if (::gestures.isInitialized) gestures.abandon()
        if (::chrome.isInitialized) {
            chrome.openCentre(false)
            chrome.render(ChromeState("正在结束会话", "会话已停止", false, MenuMode.CONTROL_CENTER,
                emptyList(), pinned))
            chrome.restoreSystemBars()
        }
        stopAux()
        media.close { mediaThread.quitSafely(); ui.post { retired() } }
        wire.close { ioThread.quitSafely(); ui.post { retired() } }
    }
    private fun retired() {
        if (--remaining != 0) return
        val reason = exitReason; exitReason = null
        if (!silent && reason != null && !activity.isFinishing && !activity.isDestroyed) onExit(reason)
    }

    /** JNI 调用只关心成败：绑定缺失或会话已关都按失败处理，绝不当成功。 */
    private inline fun jni(block: () -> Boolean): Boolean = try { block() } catch (_: Exception) { false } catch (_: LinkageError) { false }
    private inline fun jniText(read: () -> String?): String? = try { read() } catch (_: Exception) { null } catch (_: LinkageError) { null }
    private inline fun jniBytes(read: () -> ByteArray?): ByteArray? = try { read() } catch (_: Exception) { null } catch (_: LinkageError) { null }

    /** 声音/剪贴板的开关随 epoch 轮换；旧授权上的开关不会带进新授权。 */
    private fun rearmAux(epoch: Long) {
        if (epoch <= 0) return
        if (audioOn && audioEpoch != epoch) {
            audioEpoch = epoch; val e = epoch
            io.post { if (!jni { client.setAudio(attempt, e, true) }) ui.post { if (audioOn && !closing) { stopAudio("声音需要重新开启"); render() } } }
        }
        if (clipOn && clipEpoch != epoch) {
            clipEpoch = epoch; val e = epoch
            io.post { if (!jni { client.setClipboardSync(attempt, e, true) }) ui.post { if (clipOn && !closing) { stopClipboard("剪贴板同步需要重新开启"); render() } } }
        }
    }

    private fun toggleAudio() {
        if (closing || !gate.eligible) { notice = "等待画面后再开启声音"; render(); return }
        val e = current?.remote?.epoch ?: 0L
        if (e <= 0) { notice = "等待画面后再开启声音"; render(); return }
        if (audioOn) { stopAudio(null); io.post { jni { client.setAudio(attempt, e, false) } }; render(); return }
        audioOn = true; audioEpoch = e; audioView = null; render()
        io.post {
            if (!jni { client.setAudio(attempt, e, true) }) {
                ui.post { if (audioOn && !closing) { stopAudio("声音开关未被接受，请重新授权"); render() } }
                return@post
            }
            val view = jniText { client.audioStatus(attempt) }?.let(AudioView::parse)
            ui.post { if (audioOn && !closing) { audioView = view; startAudio(view?.rate ?: 48000, view?.channels ?: 2); render() } }
        }
    }

    /** 只有这里创建 AudioTrack；创建失败就把开关退回关闭，不显示「已开启」。 */
    private fun startAudio(rate: Int, channels: Int) {
        val sink = AudioSink(rate, channels)
        if (!sink.start()) { audioOn = false; audioEpoch = 0; notice = "本机无法创建音频输出"; render(); return }
        audioSink = sink
        val thread = HandlerThread("OpenGV-sound-$attempt").apply { start() }
        audioThread = thread
        val lane = Handler(thread.looper)
        audioLane = lane
        lane.post(soundPump)
    }

    private val soundPump = object : Runnable {
        override fun run() {
            if (!audioOn || closing) return
            val sink = audioSink ?: return
            var wrote = false
            for (i in 0 until 8) {
                val pcm = jniBytes { client.nextAudioPCM(attempt) } ?: break
                if (pcm.isEmpty() || !sink.write(pcm)) break
                wrote = true
            }
            if (++audioTicks % 40 == 0) refreshAudio()
            if (audioOn && !closing) audioLane?.postDelayed(this, if (wrote) 4L else 12L)
        }
    }

    private fun refreshAudio() {
        val view = jniText { client.audioStatus(attempt) }?.let(AudioView::parse) ?: return
        audioView = view
        ui.post { if (!closing) render() }
    }

    private fun stopAudio(why: String?) {
        audioOn = false; audioEpoch = 0
        audioSink?.release(); audioSink = null
        audioThread?.quitSafely(); audioThread = null; audioLane = null
        audioView = null
        if (why != null) notice = why
    }

    private fun toggleClipboard() {
        if (closing || !gate.eligible) { notice = "等待画面后再开启剪贴板同步"; render(); return }
        val e = current?.remote?.epoch ?: 0L
        if (e <= 0) { notice = "等待画面后再开启剪贴板同步"; render(); return }
        if (clipOn) { stopClipboard(null); io.post { jni { client.setClipboardSync(attempt, e, false) } }; render(); return }
        clipOn = true; clipEpoch = e; clipView = null; clipWriteBlocked = false; render()
        io.post {
            if (!jni { client.setClipboardSync(attempt, e, true) }) {
                ui.post { if (clipOn && !closing) { stopClipboard("剪贴板开关未被接受，请重新授权"); render() } }
                return@post
            }
            val view = jniText { client.clipboardStatus(attempt) }?.let(ClipView::parse)
            ui.post {
                if (clipOn && !closing) {
                    clipView = view
                    clipboard.listen(clipListener)
                    ui.removeCallbacks(clipPoll); ui.postDelayed(clipPoll, 400)
                    render()
                }
            }
        }
    }

    /** 本地复制事件：只有用户明确打开同步后才注册监听，读不到（前台限制）就什么都不发。 */
    private fun publishLocalClipboard() {
        val text = clipboard.read() ?: return
        if (text.isEmpty() || text == lastClipText) return
        val e = clipEpoch
        if (e <= 0) return
        io.post { jni { client.sendClipboard(attempt, e, text) } }
    }

    private val clipPoll = object : Runnable {
        override fun run() {
            if (!clipOn || closing) return
            val text = jniText { client.nextClipboard(attempt) } ?: ""
            if (text.isNotEmpty()) {
                // Android 10+ 只允许获得焦点的应用写剪贴板；写失败就如实标「写入受限」。
                if (clipboard.write(text)) { lastClipText = text; clipWriteBlocked = false }
                else clipWriteBlocked = true
                refreshClipboard()
            } else if (++clipTicks % 3 == 0) refreshClipboard()
            if (clipOn && !closing) ui.postDelayed(this, 600)
        }
    }

    private fun refreshClipboard() {
        val view = jniText { client.clipboardStatus(attempt) }?.let(ClipView::parse) ?: return
        clipView = view
        render()
    }

    private fun stopClipboard(why: String?) {
        clipOn = false; clipEpoch = 0
        ui.removeCallbacks(clipPoll)
        clipboard.unlisten(clipListener)
        clipView = null; clipWriteBlocked = false
        if (why != null) notice = why
    }

    private fun stopAux() { stopAudio(null); stopClipboard(null) }

    // ---- 失败原因与显式重连 ----------------------------------------------------------------
    // 这里没有定时器、没有生命周期触发的重连，也没有「断线后自动恢复会话」：只有用户点按才会再试一次。

    /** 重连请求只在两条旧通道都关完之后发出，避免 Go 侧旧 attempt 还没断就开新的。 */
    private var reconnectAfter: ReconnectRequest? = null

    /** 读失败现场：必须在 disconnect 之前读，Go 在断开时会把 failed 改写为 closed。 */
    private fun failure(): SessionFailure? {
        val raw = jniText { client.status(attempt) } ?: return null
        val status = try { SessionStatus.parse(raw) } catch (_: Exception) { return null }
        return if (status.state == "failed") SessionFailure.of(status) else null
    }

    /** 画面停了不等于会话结束：先给原因和下一步，用户选重连还是回设备列表。 */
    private fun stopped(reason: String) {
        if (closing) return
        io.post {
            val failure = failure()
            ui.post {
                if (closing) return@post
                if (failure == null) finish(reason) else showFailure(failure)
            }
        }
    }

    private fun showFailure(failure: SessionFailure) {
        if (!::gestures.isInitialized || !::chrome.isInitialized) { finish(ReconnectPolicy.BACK_TO_DEVICES); return }
        gestures.abandon()
        val card = ReconnectPolicy.card(failure.reason, failure.phase, failure.hint, failure.target, failure.method)
        // 画面已停，卡片本身就是当前状态：收起控制中心，别让面板遮住操作。
        chrome.openCentre(false)
        chrome.render(ChromeState(card.title, card.detail, false, MenuMode.CONTROL_CENTER, emptyList(), pinned))
        val builder = AlertDialog.Builder(activity).setTitle(card.title).setMessage(card.detail)
        val primary = card.primary
        if (primary == null) {
            builder.setPositiveButton("返回设备列表") { _, _ -> finish(ReconnectPolicy.BACK_TO_DEVICES) }
        } else {
            builder.setPositiveButton(primary) { _, _ ->
                if (ReconnectPolicy.needsCredential(failure.method)) askPassword(failure)
                else handOff(ReconnectRequest(failure.target, failure.method))
            }.setNegativeButton("返回设备列表") { _, _ -> finish(ReconnectPolicy.BACK_TO_DEVICES) }
        }
        // 只能从按钮离开：返回手势会把界面留在「既没连上也没退出」的状态。
        builder.setCancelable(false)
        showDialog(builder)
    }

    /** 密码类连接必须重新输入：口令只放进这一次请求，既不落盘也不复用上次的值。 */
    private fun askPassword(failure: SessionFailure) {
        val field = EditText(activity).apply {
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_PASSWORD
            hint = "验证码或设备密码"
            setSingleLine(true)
        }
        showDialog(AlertDialog.Builder(activity)
            .setTitle("重新连接需要重新授权")
            .setMessage("请输入对方设备的验证码或密码。输入只用于这一次连接，连接结束后不再保留。")
            .setView(field)
            .setNegativeButton("返回设备列表") { _, _ -> finish(ReconnectPolicy.BACK_TO_DEVICES) }
            .setPositiveButton("重新连接") { _, _ ->
                handOff(ReconnectRequest(failure.target, failure.method, field.text?.toString().orEmpty()))
            }
            .setCancelable(false))
    }

    /** 安静地拆掉这次尝试，再把新请求交给 Activity：旧通道全关之前不会发新请求。 */
    private fun handOff(next: ReconnectRequest) {
        if (closing) return
        closing = true; exitReason = null; reconnectAfter = next; remaining = 2
        dismissDialog(); gate.lock()
        if (::gestures.isInitialized) gestures.abandon()
        if (::chrome.isInitialized) {
            chrome.openCentre(false)
            chrome.render(ChromeState("正在重新连接", "旧会话已停止，本次会重新发起授权", false,
                MenuMode.CONTROL_CENTER, emptyList(), pinned))
            chrome.restoreSystemBars()
        }
        stopAux()
        media.close { mediaThread.quitSafely(); ui.post { retiredReconnect() } }
        wire.close { ioThread.quitSafely(); ui.post { retiredReconnect() } }
    }

    private fun retiredReconnect() {
        if (--remaining != 0) return
        val request = reconnectAfter ?: return
        reconnectAfter = null
        if (!activity.isFinishing && !activity.isDestroyed) onReconnect(request)
    }

    private companion object {
        /** SendInput VK_LWIN; RemoteKeys deliberately has no Windows key, these two shortcuts need it. */
        const val LWIN = 0x5BL
    }

    /** 文本输入：中文与 emoji 没有虚拟键码，逐键通道表达不了，只能整段发到被控端。 */
    private fun chooseText() {
        if (!canAct() || !gate.inputAllowed) return
        val e = gate.epoch
        showDialog(textInputPanel(activity) { text, done -> wire.text(e, text, done) })
    }

    private fun textControlSection(): ControlSection = ControlSection("文本", listOf(
        ControlRow(
            id = "text.input", title = "文本输入",
            value = if (gate.inputAllowed) "打开" else "需启用控制",
            note = "用软键盘整段输入；单条上限 " + TextWire.LIMIT + " 字节，超出按行分条",
            enabled = gate.inputAllowed, pinnable = true) { chooseText() },
    ))
}