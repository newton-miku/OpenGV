package com.opengv.controller.session

import com.opengv.desktop.bridge.Mods
import android.app.PictureInPictureParams
import android.content.ClipData
import android.content.ClipDescription
import android.content.ClipboardManager
import android.content.Intent
import android.content.pm.ActivityInfo
import android.content.res.Configuration
import android.graphics.RectF
import android.graphics.Bitmap
import android.content.ContentValues
import android.provider.MediaStore
import android.view.PixelCopy
import android.os.Handler
import android.os.Looper
import android.widget.Toast
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import android.os.Build
import android.os.Bundle
import android.view.MotionEvent
import android.view.Surface
import android.view.SurfaceHolder
import android.view.SurfaceView
import android.view.View
import android.util.Rational
import android.view.WindowManager
import android.widget.FrameLayout
import androidx.activity.ComponentActivity
import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.platform.ComposeView
import com.opengv.controller.data.Store
import com.opengv.controller.data.normalizeAddress
import com.opengv.controller.ui.OgvTheme
import com.opengv.desktop.bridge.Bridge
import com.opengv.desktop.bridge.Client
import com.opengv.desktop.bridge.ClipboardRequest
import com.opengv.desktop.bridge.ClipboardStatus
import com.opengv.desktop.bridge.DisplaySnapshot
import com.opengv.desktop.bridge.Listener
import kotlin.math.abs
import kotlin.math.hypot
import kotlin.math.roundToInt
import org.json.JSONObject

/**
 * One remote desktop: a Surface plus the bounded session core. Every frame is
 * checked against the generation it was produced for, and input only leaves
 * the phone after this generation has actually been presented.
 */
class SessionActivity : ComponentActivity(), View.OnTouchListener {

    companion object {
        const val EXTRA_TARGET = "target"
        const val EXTRA_PASSWORD = "password"
        const val EXTRA_TIER = "tier"
        const val EXTRA_NAME = "name"
        const val EXTRA_SYNTHETIC = "synthetic"
        const val EXTRA_DIRECTORY_TICKET = "directoryTicket"
        const val EXTRA_FAVORITE_ID = "favoriteId"
        const val EXTRA_REMEMBER_FAVORITE_CODE = "rememberFavoriteCode"

        /** 双指手势判定：还没动 / 滚轮 / 平移本地画面 / 捏合缩放。 */
        private const val TWO_UNDECIDED = 0
        private const val TWO_SCROLL = 1
        private const val TWO_PAN = 2
        private const val TWO_PINCH = 3
    }

    private val ui = mutableStateOf(SessionUi())
    internal fun presentationSnapshot(): SessionUi = ui.value
    private var overlayView: View? = null

    private lateinit var root: FrameLayout
    private lateinit var surfaceView: SurfaceView
    private var surface: Surface? = null
    private var decoder: VideoDecoder? = null
    private var decoderGen = -1
    private var currentGen = 0
    private var presentedGen = -1
    private var presentedCount = 0L
    private var inputRearm = false
    private var displayRestoreInput = false
    private var displaySwitchTarget: Int? = null
    private var displaySwitchEpoch = -1L

    private var client: Client? = null
    private var started = false
    private var closed = false
    private var screenshotPending = false
    private var decoderEpoch = -1L
    private var retainedFrame: Offered? = null
    private var historyWritten = false
    private var lanCode = ""
    private val store by lazy { Store(this) }
    private val directory get() = intent.hasExtra(EXTRA_DIRECTORY_TICKET)
    private val target get() = normalizeAddress(intent.getStringExtra(EXTRA_TARGET).orEmpty())
    private data class Offered(val link: Client, val gen: Int, val epoch: Long, val pts: Long, val key: Boolean, val au: ByteArray, val receivedAt: Long)
    private fun current(gen: Int) = !closed && !isFinishing && currentGen == gen
    private fun terminal() = ui.value.state == SessionState.FAILED || ui.value.state == SessionState.CLOSED
    private var synthetic: SyntheticSource? = null
    private var syntheticMode = false
    private var guideSeen = false

    private var lastX = 0f
    private var lastY = 0f
    private var wheelAccum = 0f
    private var dragging = false
    private var touchActive = false
    private var captureEpoch = -1L
    private var captureAttempt = 0L
    private var activationHeld = false
    private val motion = RelativeMotion { dx, dy -> client?.relativeMove(captureEpoch, dx, dy) }
    private val buttons = HeldKeys { button, down -> client?.mouseButton(button.toLong(), down) }
    private val mouse = PhysicalMouse { button, down -> buttonEdge(1, button, down) }

    private fun buttonEdge(owner: Int, button: Long, down: Boolean) {
        val code = button.toInt()
        if (down) buttons.press(owner, code, code) else buttons.release(owner, code)
    }
    /** 拖拽期间按住的是哪个键：右键操作模式开启期间左键全部换成右键。 */
    private var dragButton = 1L
    /** 单指按下但还没进入拖拽；双指落下会整体撤销。 */
    private var pendingLeft = false
    /** 双指手势期间吞掉单指抬起，避免双指单击之后再补一次左键。 */
    private var suppressTap = false
    private var twoActive = false
    private var twoMoved = false
    private var twoDownAt = 0L
    private var twoMode = TWO_UNDECIDED
    private var twoStartX = 0f
    private var twoStartY = 0f
    private var twoStartX2 = 0f
    private var twoStartY2 = 0f
    private var twoLastX = 0f
    private var twoLastY = 0f
    private var twoLastX2 = 0f
    private var twoLastY2 = 0f
    private var twoStartDist = 0f
    private var twoLastDist = 0f

    /** Trackpad cursor position in wire units (0..65535) for the smart mouse. */
    private var cursorX = 0.5f
    private var cursorY = 0.5f
    private var downX = 0f
    private var downY = 0f
    private var downAt = 0L
    private var moved = false

    /** UU：长按 300ms 进入拖拽，移动超过 slop/2 就取消长按。 */
    private val slop by lazy { android.view.ViewConfiguration.get(this).scaledTouchSlop.toFloat() }
    private val scrollStep by lazy { (16f * resources.displayMetrics.density).coerceAtLeast(1f) }
    private var longPressArmed = false
    private val longPressRunnable = Runnable { startDrag() }

    /** 本地画面缩放与平移：双指捏合缩放、双指同向拖动平移。 */
    private var zoom = 1f
    private var panX = 0f
    private var panY = 0f

    /** 空闲后收起工具栏；任何触摸或面板交互都会重新计时。 */
    private val hideRunnable = Runnable { hideOverlay() }
    private var meter = StreamMeter()
    private val presentationPolicy = PresentationPolicy()
    private var saverPolicy = SaverPolicy(0)
    private var pointerGain = 1f
    private var hardwareKeyboard = false
    private val heldKeys = HeldKeys { vk, down -> client?.key(vk.toLong(), 0L, down) }
    private val deviceListener = object : android.hardware.input.InputManager.InputDeviceListener {
        override fun onInputDeviceAdded(deviceId: Int) = Unit
        override fun onInputDeviceChanged(deviceId: Int) = Unit
        override fun onInputDeviceRemoved(deviceId: Int) {
            heldKeys.reset(deviceId)
            releaseGameMouse()
            mouse.reset()
        }
    }
    private fun resetSampling() {
        presentationPolicy.reset()
        meter.reset(android.os.SystemClock.elapsedRealtime())
        ui.value = ui.value.copy(sample = null, hostRates = null)
    }

    private val tickRunnable = Runnable { tick() }
    private val clipManager by lazy { getSystemService(ClipboardManager::class.java) }
    private var clipRequest: ClipboardRequest? = null
    private var clipListener: ClipboardManager.OnPrimaryClipChangedListener? = null
    private var lastClipApplied = ""

    private fun listenerFor(attemptGen: Int): Listener = object : Listener {
        override fun onState(state: Long, detail: String?, reason: String) {
            runOnUiThread {
                if (!current(attemptGen) || terminal()) return@runOnUiThread
                val s = state.toInt()
                ui.value = ui.value.copy(state = s, detail = detail.orEmpty(), failureReason = reason)
                if (s != SessionState.STREAMING) revokeClipboard()
                if (terminal()) {
                    resetSampling()
                    resetInput()
                    retainedFrame = null
                    closeDecoder()
                    presentedGen = -1
                    presentedCount = 0L
                    ui.value = ui.value.copy(inputOn = false, pointerLocked = false, gameTag = "", gameKeys = null, presented = 0, videoW = 0, videoH = 0, guidePage = -1, panel = PANEL_NONE, overlayOn = true)
                } else if (s == SessionState.STREAMING) {
                    requestKey()
                    showOverlay()
                    tick()
                }
            }
        }

        override fun onFrame(source: Client, gen: Long, epoch: Long, pts: Long, key: Boolean, au: ByteArray) {
            val receivedAt = android.os.SystemClock.elapsedRealtime()
            runOnUiThread {
                if (gen != attemptGen.toLong() || !current(attemptGen) || terminal()) return@runOnUiThread
                // The native pump may publish the first AU before the worker posts its result.
                if (client == null) client = source
                if (client !== source) return@runOnUiThread
                if (epoch != decoderEpoch) {
                    revokeClipboard()
                    android.util.Log.i("OgvSession", "frame epoch " + decoderEpoch + " -> " + epoch)
                    // The first frame of a new live epoch carries fresh SPS/PPS and IDR.
                    // Drop old Surface callbacks and format state even at identical dimensions.
                    if (decoderEpoch >= 0) closeDecoder()
                    resetInput()
                    resetSampling()
                    decoderEpoch = epoch
                    inputRearm = ui.value.inputOn || displayRestoreInput
                    presentedCount = 0L
                    presentedGen = -1
                    ui.value = ui.value.copy(inputOn = false, pointerLocked = false, gameTag = "", gameKeys = null, presented = 0, videoW = 0, videoH = 0)
                }
                meter.receive(au.size)
                val frame = Offered(source, attemptGen, epoch, pts, key, au, receivedAt)
                if (!syntheticMode) retainedFrame = frame
                submitToSurface(frame)
                ui.value = ui.value.copy(frames = ui.value.frames + 1)
            }
        }
    }

    private fun submitToSurface(f: Offered) {
        if (!current(f.gen) || terminal() || surface == null || client !== f.link || f.epoch != decoderEpoch) return
        if (decoder == null || decoderGen != f.gen) openDecoder(f.gen)
        val codec = decoder ?: return
        if (!syntheticMode && codec.needsKey && !f.key) {
            if (retainedFrame === f) retainedFrame = null
            f.link.rejectFrame(f.epoch, f.pts)
            return
        }
        fun matches() = current(f.gen) && !terminal() && decoder === codec && decoderEpoch == f.epoch && client === f.link
        codec.submit(f.au, queued = {
            val accepted = matches() && f.link.queued(f.epoch, f.pts)
            if (accepted) meter.submit()
            if (retainedFrame === f && accepted) retainedFrame = null
            accepted
        }, rendered = {
            val elapsed = android.os.SystemClock.elapsedRealtime() - f.receivedAt
            val accepted = matches() && f.link.rendered(f.epoch, f.pts)
            if (accepted) runOnUiThread { if (matches()) meter.present(elapsed) }
            accepted
        })
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        requestedOrientation = ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
        lanCode = if (directory) "" else intent.getStringExtra(EXTRA_PASSWORD).orEmpty()
        val settings = store.settings()
        hardwareKeyboard = settings.fullKeyboard
        getSystemService(android.hardware.input.InputManager::class.java)
            ?.registerInputDeviceListener(deviceListener, null)
        saverPolicy = SaverPolicy(settings.saveMode)
        pointerGain = when (settings.sensitivity) { 0 -> 0.65f; 2 -> 1.5f; else -> 1f }
        if (settings.keepScreenOn) {
            window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        }
        val startTier = intent.getIntExtra(EXTRA_TIER, settings.tier)
        ui.value = ui.value.copy(
            name = intent.getStringExtra(EXTRA_NAME) ?: "",
            showStats = settings.showStats,
            avoidCutout = settings.avoidCutout,
            mouseMode = if (settings.smartMouse) MOUSE_TRACKPAD else MOUSE_DIRECT,
            tier = startTier,
            // 设置页的码率是新会话默认值；超清 4K144 档位固定用预设，界面显示「跟随档位」。
            bitrate = if (startTier < 2) settings.bitrate else 0,
            state = SessionState.IDLE,
            vkKeys = VkStore.load(this),
            vkOn = VkStore.enabled(this),
            hideMode = settings.autoHideBar,
        )
        goImmersive()
        preferHighestRefreshRate()

        surfaceView = object : SurfaceView(this@SessionActivity) {
            override fun onPointerCaptureChange(captured: Boolean) {
                super.onPointerCaptureChange(captured)
                if (!captured) {
                    captureEpoch = -1L
                    activationHeld = false
                    motion.reset()
                    mouse.reset()
                } else if (!gameReady()) {
                    releaseGameMouse()
                } else {
                    Toast.makeText(this@SessionActivity, "游戏鼠标已开启，按 Esc 或触屏释放", Toast.LENGTH_SHORT).show()
                }
            }
        }
        surfaceView.isFocusableInTouchMode = true
        surfaceView.setOnCapturedPointerListener { _, event -> capturedMotion(event) }
        surfaceView.setOnTouchListener(this)
        surfaceView.setOnHoverListener(::physicalMotion)
        surfaceView.setOnGenericMotionListener(::physicalMotion)
        surfaceView.addOnLayoutChangeListener { view, _, _, _, _, _, _, _, _ ->
            clampPan(view)
            applyZoom()
        }
        surfaceView.holder.addCallback(object : SurfaceHolder.Callback {
            override fun surfaceCreated(holder: SurfaceHolder) {
                android.util.Log.i("OgvSession", "surface created")
                surface = holder.surface
                openDecoder(currentGen)
                retainedFrame?.let(::submitToSurface)
                if (syntheticMode) startSynthetic()
            }

            override fun surfaceChanged(holder: SurfaceHolder, format: Int, w: Int, h: Int) {
                android.util.Log.i("OgvSession", "surface changed " + w + "x" + h)
            }

            override fun surfaceDestroyed(holder: SurfaceHolder) {
                android.util.Log.i("OgvSession", "surface destroyed")
                surface = null
                discardPicture("surface-destroyed")
                synthetic?.stop()
                synthetic = null
            }
        })

        overlayView = ComposeView(this)
        val overlay = (overlayView as ComposeView).apply {
            setContent {
                OgvTheme {
                    SessionOverlay(
                        ui = ui.value,
                        onToggleInput = this@SessionActivity::toggleInput,
                        onOpenPanel = this@SessionActivity::openPanel,
                        onShowOverlay = { showOverlay() },
                        onAudio = { on ->
                            ui.value = ui.value.copy(audioOn = on)
                            client?.setAudio(on)
                            tick()
                        },
                        onAudioMuted = { muted ->
                            ui.value = ui.value.copy(audioMuted = muted)
                            client?.setAudioMuted(muted)
                        },
                        onClip = { on -> setClipSync(on) },
                        onHideMode = { mode -> saveHideMode(mode) },
                        onGameMouse = { enabled ->
                            releaseGameMouse()
                            ui.value = ui.value.copy(gameMouse = enabled)
                        },
                        onMouseMode = { mode ->
                            cursorX = 0.5f
                            cursorY = 0.5f
                            ui.value = ui.value.copy(mouseMode = mode)
                        },
                        onRightClick = { on -> ui.value = ui.value.copy(rightClick = on) },
                        onShowPointer = { on -> ui.value = ui.value.copy(showPointerButtons = on) },
                        onPip = { enterPip() },
                        onMouseButton = { button, down ->
                            if (inputReady() && ui.value.inputOn) buttonEdge(0, button.toLong(), down)
                        },
                        onWheel = { step ->
                            if (inputReady() && ui.value.inputOn) client?.wheel(step.toLong())
                        },
                        onCcPage = { page ->
                            ui.value = ui.value.copy(ccPage = page)
                            if (page == CC_SAFETY) refreshClipboard()
                            bumpOverlay()
                        },
                        onRotate = {
                            val landscape = resources.configuration.orientation ==
                                android.content.res.Configuration.ORIENTATION_LANDSCAPE
                            requestedOrientation = if (landscape) {
                                ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT
                            } else {
                                ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
                            }
                        },
                        onFullscreen = {
                            val on = !ui.value.fullscreen
                            ui.value = ui.value.copy(fullscreen = on)
                            if (on) goImmersive() else showBars()
                        },
                        onShowGuide = {
                            guideSeen = false
                            resetInput()
                            ui.value = ui.value.copy(panel = PANEL_NONE, ccPage = CC_HUB, guidePage = 0)
                            bumpOverlay()
                        },
                        onCaptureScreenshot = ::captureRemoteScreenshot,
                        onKey = { code, modifiers -> sendKey(code, modifiers) },
                        onKeyDown = this@SessionActivity::sendKeyDown,
                        onKeyUp = this@SessionActivity::sendKeyUp,
                        onSendText = this@SessionActivity::sendDraft,
                        onGuideNext = {
                            val page = ui.value.guidePage
                            val next = if (page >= 2) -1 else page + 1
                            if (next < 0) guideSeen = true
                            ui.value = ui.value.copy(guidePage = next)
                            // 引导期间不允许收起，关闭后必须重新排一次隐藏计时，否则工具栏会一直挂着。
                            bumpOverlay()
                        },
                        onRetry = { if (directory) finish() else retry() },
                        onNewCode = { code ->
                            if (!directory && !syntheticMode && terminal() && ConnectionFeedback.validLocalCode(code)) { lanCode = code; retry() }
                        },
                        onDisconnect = { finish() },
                        onSwitchDisplay = ::requestDisplaySwitch,
                        onSaver = { enabled ->
                            saverPolicy.overrideForSession(enabled)
                            ui.value = ui.value.copy(saver = enabled, qualityNote = "")
                            applySessionQuality()
                        },
                        onTier = { tier ->
                            saverPolicy.overrideForSession(false)
                            // 换档位就回到档位预设码率，界面上的自定义码率同步清零（显示「跟随档位」）。
                            ui.value = ui.value.copy(tier = tier, bitrate = 0, saver = false, qualityNote = "")
                            applySessionQuality()
                        },
                        onBitrate = { mbps ->
                            saverPolicy.overrideForSession(false)
                            ui.value = ui.value.copy(bitrate = mbps, qualityNote = "")
                            applySessionQuality()
                        },
                        onVkToggle = { on ->
                            resetInput()
                            ui.value = ui.value.copy(vkOn = on, vkEditing = false)
                            VkStore.setEnabled(this@SessionActivity, on)
                            bumpOverlay()
                        },
                        onVkEdit = { on ->
                            resetInput()
                            if (on) VkStore.setEnabled(this@SessionActivity, true)
                            ui.value = ui.value.copy(vkEditing = on, vkOn = on || ui.value.vkOn,
                                panel = if (on && ui.value.vkKeys.isNotEmpty()) PANEL_NONE else ui.value.panel)
                            showOverlay()
                        },
                        onVkLook = { dx, dy ->
                            if (pointerReady() && ui.value.vkOn && !ui.value.demo) {
                                client?.relativeMove(decoderEpoch, dx, dy)
                            }
                        },
                        onVkStyle = { updated ->
                            val list = ui.value.vkKeys.map { if (it.id == updated.id) updated else it }
                            ui.value = ui.value.copy(vkKeys = list)
                            VkStore.save(this@SessionActivity, list)
                        },
                        onVkAdd = add@{ label, vk, mods, kind ->
                            val list = ui.value.vkKeys.toMutableList()
                            val id = (list.maxOfOrNull { it.id } ?: 0) + 1
                            val n = list.size
                            if (n >= 32) {
                                Toast.makeText(this@SessionActivity, "每套方案最多 32 个按键", Toast.LENGTH_SHORT).show()
                                return@add
                            }
                            list.add(VkKey(id, label, vk, mods, 0.10f + 0.105f * (n % 8), 0.35f + 0.16f * (n / 8), kind))
                            VkStore.setEnabled(this@SessionActivity, true)
                            ui.value = ui.value.copy(vkKeys = list, vkEditing = true, vkOn = true)
                            VkStore.save(this@SessionActivity, list)
                        },
                        onVkRemove = { id ->
                            val list = ui.value.vkKeys.filter { it.id != id }
                            ui.value = ui.value.copy(vkKeys = list, vkEditing = list.isNotEmpty() && ui.value.vkEditing)
                            VkStore.save(this@SessionActivity, list)
                        },
                        onVkMove = { id, x, y ->
                            val list = ui.value.vkKeys.map { if (it.id == id) it.copy(x = x, y = y) else it }
                            ui.value = ui.value.copy(vkKeys = list)
                            VkStore.save(this@SessionActivity, list)
                        },
                        onVkPress = { key, down ->
                            if (!down || (pointerReady() && ui.value.vkOn && !ui.value.demo)) {
                                when (key.kind) {
                                    VkKind.LEFT -> buttonEdge(-key.id, 1L, down)
                                    VkKind.RIGHT -> buttonEdge(-key.id, 2L, down)
                                    VkKind.STICK -> if (down) heldKeys.press(-key.id, key.vk, key.vk)
                                        else heldKeys.release(-key.id, key.vk)
                                    VkKind.KEY -> heldKeys.mapped(key.id, key.vk, Mods.normalize(key.mods), down)
                                    VkKind.LOOK -> Unit
                                }
                            }
                        },
                        onVkShare = { VkStore.exportCode(ui.value.vkKeys) },
                        onVkUndo = {
                            val ctx = this@SessionActivity
                            resetInput()
                            if (VkStore.undo(VkStore.workspace(ctx))) {
                                ui.value = ui.value.copy(vkKeys = VkStore.load(ctx), vkEditing = false, vkOn = VkStore.enabled(ctx))
                            }
                        },
                        onVkImport = { raw ->
                            val parsed = VkStore.parseCode(raw)
                            if (parsed != null) {
                                resetInput()
                                VkStore.replace(VkStore.workspace(this@SessionActivity), parsed)
                                ui.value = ui.value.copy(vkKeys = parsed, vkEditing = false, vkOn = true)
                            }
                            parsed != null
                        },
                    )
                }
            }
        }

        root = FrameLayout(this)
        root.setBackgroundColor(android.graphics.Color.BLACK)
        root.addView(surfaceView, FrameLayout.LayoutParams(-1, -1))
        root.addOnLayoutChangeListener { _, _, _, _, _, _, _, _, _ -> letterbox() }
        root.addView(overlay, FrameLayout.LayoutParams(-1, -1))
        // Keep video, annotation canvas and input in the same safe rectangle.
        val viewport = FrameLayout(this)
        viewport.setBackgroundColor(android.graphics.Color.BLACK)
        viewport.addView(root, FrameLayout.LayoutParams(-1, -1))
        if (settings.avoidCutout) {
            viewport.setOnApplyWindowInsetsListener { view, insets ->
                val cutout = insets.displayCutout
                view.setPadding(cutout?.safeInsetLeft ?: 0, cutout?.safeInsetTop ?: 0,
                    cutout?.safeInsetRight ?: 0, cutout?.safeInsetBottom ?: 0)
                insets
            }
        }
        setContentView(viewport)

        startSession()
    }

    override fun onUserLeaveHint() {
        revokeClipboard()
        super.onUserLeaveHint()
        if (isFinishing || !inputReady()) return
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return
        try {
            val params = PictureInPictureParams.Builder().setAspectRatio(Rational(16, 9))
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                params.setAutoEnterEnabled(true)
            }
            enterPictureInPictureMode(params.build())
        } catch (e: Exception) {
            android.util.Log.w("OgvSession", "pip failed: " + e.message)
        }
    }

    /** 保存当前被控端视频帧到系统相册；本机批注是独立覆盖层，不包含在这张图里。 */
    private fun captureRemoteScreenshot() {
        if (screenshotPending) return
        val view = surfaceView
        if (ui.value.presented <= 0L || !view.holder.surface.isValid || view.width <= 0 || view.height <= 0) {
            Toast.makeText(this, "远程画面尚未就绪，暂时无法截图", Toast.LENGTH_SHORT).show()
            return
        }
        val bitmap = Bitmap.createBitmap(view.width, view.height, Bitmap.Config.ARGB_8888)
        screenshotPending = true
        PixelCopy.request(view, bitmap, { result ->
            if (result != PixelCopy.SUCCESS) {
                screenshotPending = false
                bitmap.recycle()
                Toast.makeText(this, "截图失败，请稍后重试", Toast.LENGTH_SHORT).show()
                return@request
            }
            Thread {
                var uri: android.net.Uri? = null
                try {
                    val timestamp = SimpleDateFormat("yyyyMMdd_HHmmss_SSS", Locale.US).format(Date())
                    val values = ContentValues().apply {
                        put(MediaStore.Images.Media.DISPLAY_NAME, "OpenGV_$timestamp.png")
                        put(MediaStore.Images.Media.MIME_TYPE, "image/png")
                        put(MediaStore.Images.Media.RELATIVE_PATH, "Pictures/OpenGV")
                        put(MediaStore.Images.Media.IS_PENDING, 1)
                    }
                    val created = contentResolver.insert(MediaStore.Images.Media.EXTERNAL_CONTENT_URI, values)
                        ?: error("cannot create image")
                    uri = created
                    contentResolver.openOutputStream(created)?.use { output ->
                        check(bitmap.compress(Bitmap.CompressFormat.PNG, 100, output)) { "cannot encode image" }
                    } ?: error("cannot open image")
                    val published = ContentValues().apply { put(MediaStore.Images.Media.IS_PENDING, 0) }
                    contentResolver.update(created, published, null, null)
                    runOnUiThread {
                        screenshotPending = false
                        Toast.makeText(this, "截图已保存到 Pictures/OpenGV", Toast.LENGTH_SHORT).show()
                    }
                } catch (e: Exception) {
                    uri?.let { contentResolver.delete(it, null, null) }
                    android.util.Log.w("OgvSession", "screenshot save failed", e)
                    runOnUiThread {
                        screenshotPending = false
                        Toast.makeText(this, "保存截图失败", Toast.LENGTH_SHORT).show()
                    }
                } finally {
                    bitmap.recycle()
                }
            }.start()
        }, Handler(Looper.getMainLooper()))
    }

    /** 进入小窗：UU 工具条的「小窗」与系统切后台共用同一条路径。 */
    private fun enterPip() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return
        try {
            val params = PictureInPictureParams.Builder().setAspectRatio(Rational(16, 9))
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                params.setAutoEnterEnabled(true)
            }
            enterPictureInPictureMode(params.build())
        } catch (e: Exception) {
            android.util.Log.w("OgvSession", "pip failed: " + e.message)
        }
    }

    override fun onPictureInPictureModeChanged(isIn: Boolean, config: Configuration) {
        super.onPictureInPictureModeChanged(isIn, config)
        overlayView?.visibility = if (isIn) View.GONE else View.VISIBLE
        android.util.Log.i("OgvSession", "pip=" + isIn)
        if (!current(currentGen) || terminal()) return
        discardPicture("picture-in-picture")
        if (surface?.isValid == true) {
            openDecoder(currentGen)
            retainedFrame?.let(::submitToSurface)
            requestKey()
        }
    }

    // Losing the surface or explicitly replacing its decoder invalidates the same evidence.
    private fun discardPicture(reason: String) {
        revokeClipboard()
        resetSampling()
        inputRearm = false
        displayRestoreInput = false
        resetInput()
        android.util.Log.i("OgvSession", "discardPicture " + reason + " video=" + ui.value.videoW + "x" + ui.value.videoH)
        closeDecoder()
        presentedGen = -1
        presentedCount = 0L
        ui.value = ui.value.copy(inputOn = false, pointerLocked = false, gameTag = "", gameKeys = null, presented = 0, videoW = 0, videoH = 0, guidePage = -1)
        client?.invalidate(reason)
    }

    private fun endAttempt() {
        if (closed) return
        clearClipboard()
        resetInput()
        closed = true
        currentGen++
        retainedFrame = null
        lanCode = ""
        closeDecoder()
        synthetic?.stop()
        synthetic = null
        client?.close()
        client = null
    }

    override fun finish() {
        endAttempt()
        super.finish()
    }

    override fun onDestroy() {
        endAttempt()
        if (::root.isInitialized) {
            root.removeCallbacks(hideRunnable)
            root.removeCallbacks(tickRunnable)
        }
        getSystemService(android.hardware.input.InputManager::class.java)
            ?.unregisterInputDeviceListener(deviceListener)
        super.onDestroy()
    }

    /** 高帧率档位要真的显示出来：把窗口钉在当前分辨率下刷新率最高的显示模式上。 */
    private fun preferHighestRefreshRate() {
        try {
            val display = if (android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.R) {
                display
            } else {
                @Suppress("DEPRECATION")
                windowManager.defaultDisplay
            } ?: return
            val current = display.mode ?: return
            val best = display.supportedModes
                ?.filter { it.physicalWidth == current.physicalWidth && it.physicalHeight == current.physicalHeight }
                ?.maxByOrNull { it.refreshRate }
                ?: return
            if (best.modeId == current.modeId) return
            window.attributes = window.attributes.apply { preferredDisplayModeId = best.modeId }
            android.util.Log.i(
                "OgvSession",
                "display mode " + current.modeId + " -> " + best.modeId + " " + best.refreshRate + "Hz",
            )
        } catch (t: Throwable) {
            android.util.Log.w("OgvSession", "prefer refresh failed: " + t.message)
        }
    }

    private fun goImmersive() {
        window.addFlags(WindowManager.LayoutParams.FLAG_FULLSCREEN)
        if (android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.R) {
            window.setDecorFitsSystemWindows(false)
        }
        if (android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.P) {
            window.attributes = window.attributes.apply {
                layoutInDisplayCutoutMode =
                    WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_SHORT_EDGES
            }
        }
        hideBars()
        window.decorView.post { hideBars() }
    }

    /** Immersive: the picture should own every pixel, bars only on a deliberate swipe. */
    private fun hideBars() {
        try {
            if (android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.R) {
                val controller = window.insetsController
                if (controller != null) {
                    controller.hide(android.view.WindowInsets.Type.systemBars())
                    controller.systemBarsBehavior =
                        android.view.WindowInsetsController.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
                }
            } else {
                @Suppress("DEPRECATION")
                window.decorView.systemUiVisibility =
                    View.SYSTEM_UI_FLAG_IMMERSIVE_STICKY or
                        View.SYSTEM_UI_FLAG_HIDE_NAVIGATION or
                        View.SYSTEM_UI_FLAG_FULLSCREEN or
                        View.SYSTEM_UI_FLAG_LAYOUT_STABLE
            }
        } catch (e: Throwable) {
            android.util.Log.w("OgvSession", "immersive failed: " + e.message)
        }
    }

    override fun onPause() {
        revokeClipboard()
        resetInput()
        super.onPause()
    }

    override fun onWindowFocusChanged(hasFocus: Boolean) {
        super.onWindowFocusChanged(hasFocus)
        if (hasFocus) goImmersive() else {
            revokeClipboard()
            resetInput()
        }
    }

    private fun requestKey() {
        if (syntheticMode) synthetic?.requestKeyFrame()
    }

    private fun startSynthetic() {
        if (surface == null) return
        val existing = synthetic
        if (existing != null) {
            existing.requestKeyFrame()
            return
        }
        val source = SyntheticSource { au -> client?.feedSynthetic(null, au) }
        source.start()
        synthetic = source
    }

    private fun startSession() {
        if (started || closed || isFinishing) return
        started = true
        meter = StreamMeter()
        resetSampling()
        val generation = currentGen
        val callbacks = listenerFor(generation)
        val tier = ui.value.tier
        val requestedTarget = target
        val code = lanCode
        val ticket = intent.getStringExtra(EXTRA_DIRECTORY_TICKET).orEmpty()
        syntheticMode = !directory && intent.getBooleanExtra(EXTRA_SYNTHETIC, false)
        ui.value = ui.value.copy(state = SessionState.DIALING, directory = directory, demo = syntheticMode, failureReason = "", detail = "")
        if (syntheticMode) {
            try {
                client = Bridge.newSynthetic(callbacks, generation)
                ui.value = ui.value.copy(state = SessionState.STREAMING)
                startSynthetic()
                tick()
            } catch (_: Exception) {
                ui.value = ui.value.copy(state = SessionState.FAILED, detail = "演示画面启动失败")
            }
            return
        }
        // Admission and teardown share the Activity main looper. The native Connect
        // methods only validate/enqueue here; network establishment runs in Go.
        // No worker may start a previously canceled request or publish its link late.
        try {
            if (!current(generation)) return
            refreshNetwork()
            client = if (directory) {
                Bridge.startDirectory(requestedTarget, ticket, tier.toLong(), callbacks, generation)
            } else {
                Bridge.startLAN(requestedTarget, code, tier.toLong(), callbacks, generation)
            }
            applySessionQuality()
        } catch (_: Exception) {
            if (current(generation)) ui.value = ui.value.copy(
                state = SessionState.FAILED, inputOn = false, failureReason = if (directory) "changed" else "invalid",
                detail = if (directory) "账号或设备状态已变化，请返回我的设备刷新后再连接。" else "不能发起局域网连接，请核对电脑地址和验证码。",
            )
        } catch (_: LinkageError) {
            if (current(generation)) ui.value = ui.value.copy(state = SessionState.FAILED, failureReason = "incompatible", detail = "此安装包的连接组件不能在本机运行。")
        }
    }

    private fun retry() {
        resetInput()
        if (directory || closed || isFinishing) return
        clearClipboard()
        currentGen++
        retainedFrame = null
        decoderEpoch = -1L
        historyWritten = false
        synthetic?.stop()
        synthetic = null
        client?.close()
        client = null
        started = false
        presentedGen = -1
        presentedCount = 0L
        guideSeen = false
        inputRearm = false
        displayRestoreInput = false
        displaySwitchTarget = null
        displaySwitchEpoch = -1L
        cursorX = 0.5f
        cursorY = 0.5f
        ui.value = ui.value.copy(
            state = SessionState.IDLE,
            detail = "",
            frames = 0,
            sample = null,
            adaptiveTier = null,
            qualityNote = "",
            supportsQuality = false,
            presented = 0,
            inputOn = false,
            pointerLocked = false,
            gameKeys = null,
            gameTag = "",
            panel = PANEL_NONE,
            guidePage = -1,
            overlayOn = true,
            audioOn = false,
            audioMuted = false,
            audioNote = "",
            displays = emptyList(),
            activeDisplay = -1,
            switchSupported = false,
            displaySwitchPending = null,
            displayError = "",
        )
        openDecoder(currentGen)
        startSession()
    }

    /** The surface keeps the picture aspect: black bars instead of a stretched desktop. */
    private fun letterbox() {
        val s = ui.value
        if (s.videoW <= 0 || s.videoH <= 0) return
        if (root.width == 0 || root.height == 0) {
            root.post { letterbox() }
            return
        }
        val rect = TouchMapper.contentRect(root.width, root.height, s.videoW, s.videoH) ?: return
        android.util.Log.i("OgvSession", "letterbox root=" + root.width + "x" + root.height + " video=" + s.videoW + "x" + s.videoH)
        val lp = surfaceView.layoutParams as? FrameLayout.LayoutParams ?: return
        val w = rect.width().toInt()
        val h = rect.height().toInt()
        val left = rect.left.toInt()
        val top = rect.top.toInt()
        if (lp.width == w && lp.height == h && lp.leftMargin == left && lp.topMargin == top) return
        surfaceView.layoutParams = FrameLayout.LayoutParams(w, h).apply {
            leftMargin = left
            topMargin = top
        }
    }

    private fun openDecoder(gen: Int) {
        val s = surface ?: return
        android.util.Log.i("OgvSession", "openDecoder gen=" + gen + " epoch=" + decoderEpoch)
        closeDecoder()
        lateinit var d: VideoDecoder
        d = VideoDecoder(
            surface = s,
            onDecoded = {
                if (current(gen) && decoder === d && !terminal()) meter.decode()
            },
            onPresented = {
                runOnUiThread {
                    if (!current(gen) || decoder !== d || ui.value.state != SessionState.STREAMING) return@runOnUiThread
                    presentedCount++
                    presentedGen = gen
                    ui.value = ui.value.copy(presented = presentedCount)
                    if (inputRearm) rearmInput()
                    if (!syntheticMode && !directory && !historyWritten) {
                        historyWritten = true
                        val id = intent.getStringExtra(EXTRA_FAVORITE_ID).orEmpty()
                        if (id.isNotBlank()) store.markPresented(id, target, lanCode.takeIf { intent.getBooleanExtra(EXTRA_REMEMBER_FAVORITE_CODE, false) })
                    }
                    if (!guideSeen && ui.value.guidePage < 0 && presentedCount == 1L) {
                        ui.value = ui.value.copy(guidePage = 0)
                    }
                }
            },
            onVideoSize = { w, h ->
                runOnUiThread {
                    if (!current(gen) || decoder !== d || terminal()) return@runOnUiThread
                    android.util.Log.i("OgvSession", "onVideoSize " + w + "x" + h)
                    ui.value = ui.value.copy(videoW = w, videoH = h)
                    letterbox()
                }
            },
            onFailure = { msg ->
                runOnUiThread { if (current(gen) && decoder === d && !terminal()) ui.value = ui.value.copy(detail = msg) }
            },
        )
        decoder = d
        decoderGen = gen
        d.start()
    }

    private fun closeDecoder() {
        decoder?.stop()
        decoder = null
        decoderGen = -1
    }

    /**
     * 丢包轮转会把被控端的输入授权清掉（mobilelive 的 rotateLocked 把 InputEnabled 置 false），
     * 但用户的开关没有变。新一代里第一帧呈现之后重新申请一次授权；桥接还没轮询到新 epoch
     * 时会失败，保留标记等下一次呈现再试。
     */
    private fun rearmInput() {
        val link = client ?: return
        if (!inputRearm) return
        val displayedDecoder = decoder ?: return
        link.setControl(true) { accepted ->
            runOnUiThread {
                if (client !== link || !current(link.generation) || terminal()) return@runOnUiThread
                if (accepted && inputRearm && decoder === displayedDecoder && inputReady()) {
                    inputRearm = false
                    displayRestoreInput = false
                    ui.value = ui.value.copy(inputOn = true)
                }
            }
        }
    }

    /** Input needs a presented picture from the generation currently on screen. */
    internal fun toggleInput() {
        bumpOverlay()
        val link = client
        android.util.Log.i("OgvSession", "toggle link=" + (link != null) + " ready=" + inputReady() + " on=" + ui.value.inputOn)
        if (link != null && inputReady()) {
            val displayedDecoder = decoder
            val enable = !ui.value.inputOn
            if (!enable) {
                resetInput()
                ui.value = ui.value.copy(inputOn = false, pointerLocked = false, gameTag = "", gameKeys = null)
            }
            link.setControl(enable) { accepted ->
                runOnUiThread {
                    if (client === link && current(link.generation) && decoder === displayedDecoder) {
                        android.util.Log.i("OgvSession", "toggle result accepted=" + accepted + " ready=" + inputReady() + " enable=" + enable)
                        ui.value = ui.value.copy(inputOn = enable && accepted && inputReady())
                    }
                }
            }
        }
    }

    private fun inputReady(): Boolean {
        val s = ui.value
        return s.state == SessionState.STREAMING &&
            presentedCount > 0 &&
            presentedGen == currentGen &&
            s.videoW > 0 &&
            s.videoH > 0
    }

    /** Keys and typed text are input too: they wait for the same gate. */
    private fun sendKey(code: Int, modifiers: Int) {
        if (!inputReady() || !ui.value.inputOn) return
        client?.key(code.toLong(), modifiers.toLong(), true)
        client?.key(code.toLong(), modifiers.toLong(), false)
    }

    private fun keyboardReady() = inputReady() && ui.value.inputOn && !ui.value.demo &&
        ui.value.panel == PANEL_KEYBOARD && hasWindowFocus() && !isInPictureInPictureMode

    internal fun openPanel(panel: Int) {
        resetInput()
        ui.value = ui.value.copy(panel = panel, ccPage = CC_HUB)
        refreshGameLayout(force = true)
        showOverlay()
    }

    internal fun sendKeyDown(owner: Int, code: Int, modifiers: Int) {
        if (keyboardReady()) heldKeys.mapped(owner, code, modifiers, true)
    }

    internal fun sendKeyUp(owner: Int, code: Int) {
        heldKeys.mapped(owner, code, 0, false)
    }

    internal fun sendDraft(text: String, complete: (Boolean) -> Unit) {
        val link = client
        if (!keyboardReady() || link == null || !link.supportsText()) {
            Toast.makeText(this, if (link?.supportsText() == false) "请升级电脑端，或使用下方电脑键盘" else "请先开启远程操作",
                Toast.LENGTH_SHORT).show()
            complete(false)
            return
        }
        link.sendText(decoderEpoch, text) { ok ->
            runOnUiThread { complete(ok) }
        }
    }

    override fun dispatchKeyEvent(event: android.view.KeyEvent): Boolean {
        if (event.keyCode == android.view.KeyEvent.KEYCODE_ESCAPE && captureEpoch > 0) {
            releaseGameMouse()
            return true
        }
        if (!hardwareKeyboard) return super.dispatchKeyEvent(event)
        val code = event.keyCode
        val device = event.deviceId
        if (event.action == android.view.KeyEvent.ACTION_UP && heldKeys.release(device, code)) return true
        if (event.action != android.view.KeyEvent.ACTION_DOWN || event.isCanceled ||
            !event.isFromSource(android.view.InputDevice.SOURCE_KEYBOARD) ||
            event.device?.isVirtual != false || event.device?.keyboardType != android.view.InputDevice.KEYBOARD_TYPE_ALPHABETIC ||
            event.isMetaPressed || !pointerReady() || ui.value.demo) return super.dispatchKeyEvent(event)
        val vk = windowsKey(code) ?: return super.dispatchKeyEvent(event)
        if (event.repeatCount == 0) heldKeys.press(device, code, vk)
        return true
    }

    private fun pointerReady(): Boolean {
        val s = ui.value
        return inputReady() && s.inputOn && s.panel == PANEL_NONE && s.guidePage < 0 &&
            !s.vkEditing && !isInPictureInPictureMode && hasWindowFocus()
    }

    private fun resetInput() {
        heldKeys.reset()
        buttons.reset()
        resetPointers()
    }

    private fun resetPointers() {
        releaseGameMouse()
        if (::surfaceView.isInitialized) cancelLongPress(surfaceView)
        touchActive = false
        pendingLeft = false
        twoActive = false
        suppressTap = false
        if (dragging) buttonEdge(0, dragButton, false)
        dragging = false
        mouse.reset()
    }

    private fun movePointer(pos: Pair<Int, Int>) {
        cursorX = pos.first / 65535f
        cursorY = pos.second / 65535f
        client?.mouseMove(pos.first.toLong(), pos.second.toLong())
    }

    private fun isMouse(event: MotionEvent) =
        event.isFromSource(android.view.InputDevice.SOURCE_MOUSE) &&
            event.getToolType(0) == MotionEvent.TOOL_TYPE_MOUSE

    private fun gameReady() = captureEpoch == decoderEpoch && ui.value.gameMouse &&
        pointerReady() && client?.gameScene(decoderEpoch) == true

    private fun releaseGameMouse() {
        if (captureEpoch <= 0 && (!::surfaceView.isInitialized || !surfaceView.hasPointerCapture())) return
        captureEpoch = -1L
        activationHeld = false
        mouse.reset()
        motion.reset()
        surfaceView.releasePointerCapture()
    }

    private fun capturedMotion(event: MotionEvent): Boolean {
        if (!gameReady() || event.actionMasked == MotionEvent.ACTION_CANCEL) {
            releaseGameMouse()
            return true
        }
        if (!event.isFromSource(android.view.InputDevice.SOURCE_MOUSE_RELATIVE)) return false
        val action = event.actionMasked
        if (action == MotionEvent.ACTION_MOVE || action == MotionEvent.ACTION_HOVER_MOVE) {
            for (i in 0 until event.historySize) motion.add(event.getHistoricalX(i), event.getHistoricalY(i))
            motion.add(event.x, event.y)
        }
        if (activationHeld) {
            if (action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_BUTTON_RELEASE ||
                event.buttonState and MotionEvent.BUTTON_PRIMARY == 0) activationHeld = false
            return true
        }
        val down = action == MotionEvent.ACTION_DOWN || action == MotionEvent.ACTION_BUTTON_PRESS
        mouse.update(if (action == MotionEvent.ACTION_UP) 0 else event.buttonState, down)
        if (action == MotionEvent.ACTION_SCROLL) client?.wheel(mouse.scroll(event.getAxisValue(MotionEvent.AXIS_VSCROLL)))
        return true
    }

    private fun physicalMotion(v: View, event: MotionEvent): Boolean {
        if (!isMouse(event)) return false
        val action = event.actionMasked
        if (action == MotionEvent.ACTION_CANCEL || !pointerReady()) {
            mouse.reset()
            return false
        }
        if (action == MotionEvent.ACTION_HOVER_EXIT) return false
        val down = action == MotionEvent.ACTION_DOWN || action == MotionEvent.ACTION_BUTTON_PRESS
        if (touchActive) {
            if (!down) return false
            resetPointers()
        }
        val s = ui.value
        val pos = TouchMapper.contentRect(v.width, v.height, s.videoW, s.videoH)
            ?.let { TouchMapper.toAbsolute(it, event.x, event.y) }
        if (captureEpoch > 0) {
            if (event.buttonState and MotionEvent.BUTTON_PRIMARY == 0) activationHeld = false
            return true
        }
        if (pos != null && down && event.buttonState and MotionEvent.BUTTON_PRIMARY != 0 &&
            s.gameMouse && client?.gameScene(decoderEpoch) == true && v.requestFocus()) {
            // Capture is user initiated. The activation click is local, never a remote click.
            mouse.reset()
            captureEpoch = decoderEpoch
            activationHeld = true
            val token = ++captureAttempt
            v.requestPointerCapture()
            v.postDelayed({
                if (token == captureAttempt && captureEpoch > 0 && !v.hasPointerCapture()) {
                    releaseGameMouse()
                    ui.value = ui.value.copy(gameMouse = false)
                    Toast.makeText(this, "系统未允许鼠标捕获，已恢复桌面定位", Toast.LENGTH_SHORT).show()
                }
            }, 900L)
            return true
        }
        if (pos != null) movePointer(pos)
        // Release even when the drag ends beyond the video, never click a black bar.
        val mask = if (action == MotionEvent.ACTION_UP) 0 else event.buttonState
        mouse.update(mask, down && pos != null)
        if (pos != null && action == MotionEvent.ACTION_SCROLL) {
            client?.wheel(mouse.scroll(event.getAxisValue(MotionEvent.AXIS_VSCROLL)))
        }
        return true
    }

    override fun onTouch(v: View, event: MotionEvent): Boolean {
        if (isMouse(event)) return physicalMotion(v, event)
        if (captureEpoch > 0 && event.actionMasked == MotionEvent.ACTION_DOWN) {
            releaseGameMouse()
            showOverlay()
            return true
        }
        if (event.actionMasked == MotionEvent.ACTION_CANCEL) {
            resetPointers()
            return true
        }
        val s = ui.value
        if (!s.overlayOn && event.actionMasked == MotionEvent.ACTION_DOWN) {
            // 工具栏收起时，这一下触摸既要唤出工具栏，也要照常落到被控电脑上（UU：点击不能被吞）。
            showOverlay()
        }
        bumpOverlay()
        if (!pointerReady()) {
            resetPointers()
            return false
        }
        if (event.actionMasked != MotionEvent.ACTION_DOWN && !touchActive) return false
        val rect = TouchMapper.contentRect(
            v.width,
            v.height,
            ui.value.videoW,
            ui.value.videoH,
        ) ?: return false

        if (event.pointerCount > 2) {
            resetPointers()
            return true
        }
        if (event.pointerCount == 2) {
            twoFinger(v, event, rect)
            return true
        }

        val trackpad = ui.value.mouseMode == MOUSE_TRACKPAD
        when (event.actionMasked) {
            MotionEvent.ACTION_DOWN -> {
                resetPointers()
                moved = false
                downX = event.x
                downY = event.y
                lastX = event.x
                lastY = event.y
                downAt = event.eventTime
                if (!trackpad) {
                    val mapped = TouchMapper.toAbsolute(rect, event.x, event.y) ?: return false
                    movePointer(mapped)
                }
                pendingLeft = true
                touchActive = true
                armLongPress(v)
            }
            MotionEvent.ACTION_MOVE -> {
                val travel = hypot(event.x - downX, event.y - downY) * zoom
                if (travel > slop) moved = true
                // 拖拽前移动超过 slop/2：取消长按，按普通移动处理（UU：Wa/c.java:56）。
                if (!dragging && travel > slop / 2f) cancelLongPress(v)
                if (trackpad) {
                    cursorX = (cursorX + (event.x - lastX) * pointerGain / rect.width()).coerceIn(0f, 1f)
                    cursorY = (cursorY + (event.y - lastY) * pointerGain / rect.height()).coerceIn(0f, 1f)
                    client?.mouseMove(
                        (cursorX * 65535f).roundToInt().toLong(),
                        (cursorY * 65535f).roundToInt().toLong(),
                    )
                } else {
                    val mapped = TouchMapper.toAbsolute(rect, event.x, event.y)
                    if (mapped != null) movePointer(mapped)
                }
                lastX = event.x
                lastY = event.y
            }
            MotionEvent.ACTION_UP -> {
                touchActive = false
                cancelLongPress(v)
                pendingLeft = false
                if (dragging) {
                    buttonEdge(0, dragButton, false)
                    dragging = false
                } else if (suppressTap) {
                    suppressTap = false
                } else if (!moved && event.eventTime - downAt < 300L &&
                    hypot(event.x - downX, event.y - downY) * zoom <= slop &&
                    (trackpad || rect.contains(event.x, event.y))) {
                    // UU：单指轻点 = 左键单击；右键操作模式开启期间左键全部换成右键，不自动复位。
                    val button = if (ui.value.rightClick) 2L else 1L
                    buttonEdge(0, button, true)
                    buttonEdge(0, button, false)
                }
            }
        }
        return true
    }

    private fun armLongPress(v: View) {
        longPressArmed = true
        v.removeCallbacks(longPressRunnable)
        v.postDelayed(longPressRunnable, 300L)
    }

    private fun cancelLongPress(v: View) {
        longPressArmed = false
        v.removeCallbacks(longPressRunnable)
    }

    /** 长按到点：按下左键（右键操作模式期间换成右键），之后的移动都算拖拽。 */
    private fun startDrag() {
        if (!longPressArmed) return
        longPressArmed = false
        if (!pendingLeft || dragging || !touchActive || !pointerReady()) return
        pendingLeft = false
        dragButton = if (ui.value.rightClick) 2L else 1L
        dragging = true
        buttonEdge(0, dragButton, true)
    }

    /**
     * 双指手势（UU）：轻点 = 右键；捏合 = 缩放本地画面；同向拖动 = 平移（已放大时）；
     * 上下滑动 = 滚轮，取位移较大的那根手指。
     */
    private fun twoFinger(v: View, event: MotionEvent, rect: RectF) {
        when (event.actionMasked) {
            MotionEvent.ACTION_POINTER_DOWN -> {
                cancelLongPress(v)
                pendingLeft = false
                suppressTap = true
                twoMoved = dragging || moved
                if (dragging) {
                    buttonEdge(0, dragButton, false)
                    dragging = false
                }
                twoActive = true
                twoMode = TWO_UNDECIDED
                twoDownAt = event.eventTime
                // Local coordinates change as the SurfaceView scales under the
                // fingers. Measure distances and translation in screen pixels.
                twoStartX = event.getRawX(0)
                twoStartY = event.getRawY(0)
                twoStartX2 = event.getRawX(1)
                twoStartY2 = event.getRawY(1)
                twoLastX = twoStartX
                twoLastY = twoStartY
                twoLastX2 = twoStartX2
                twoLastY2 = twoStartY2
                twoStartDist = hypot(twoStartX2 - twoStartX, twoStartY2 - twoStartY)
                twoLastDist = twoStartDist
                wheelAccum = 0f
                if (ui.value.mouseMode == MOUSE_DIRECT) {
                    // 屏幕触控模式：滚轮前先把指针移到双指中心（UU：Wa/l.java）。
                    val mapped = TouchMapper.toAbsolute(
                        rect,
                        (event.getX(0) + event.getX(1)) / 2f,
                        (event.getY(0) + event.getY(1)) / 2f,
                    )
                    if (mapped != null) movePointer(mapped) else twoMoved = true
                }
            }
            MotionEvent.ACTION_MOVE -> {
                if (!twoActive) return
                val x1 = event.getRawX(0)
                val y1 = event.getRawY(0)
                val x2 = event.getRawX(1)
                val y2 = event.getRawY(1)
                val dist = hypot(x2 - x1, y2 - y1)
                if (twoMode == TWO_UNDECIDED) {
                    val m1 = hypot(x1 - twoStartX, y1 - twoStartY)
                    val m2 = hypot(x2 - twoStartX2, y2 - twoStartY2)
                    if (m1 <= slop && m2 <= slop) return
                    twoMoved = true
                    twoMode = when {
                        abs(dist - twoStartDist) > slop -> TWO_PINCH
                        zoom > 1.01f -> TWO_PAN
                        else -> TWO_SCROLL
                    }
                }
                when (twoMode) {
                    TWO_PINCH -> {
                        if (twoLastDist > 1f && dist > 1f) {
                            val next = (zoom * dist / twoLastDist).coerceIn(1f, 4f)
                            if (next != zoom) {
                                // 围绕双指中点缩放：手指下的画面位置保持不变。
                                panX += ((event.getX(0) + event.getX(1)) / 2f - v.width / 2f) * (zoom - next)
                                panY += ((event.getY(0) + event.getY(1)) / 2f - v.height / 2f) * (zoom - next)
                                zoom = next
                                clampPan(v)
                                applyZoom()
                            }
                        }
                    }
                    TWO_PAN -> {
                        panX += (x1 + x2) / 2f - (twoLastX + twoLastX2) / 2f
                        panY += (y1 + y2) / 2f - (twoLastY + twoLastY2) / 2f
                        clampPan(v)
                        applyZoom()
                    }
                    TWO_SCROLL -> {
                        val dy1 = y1 - twoLastY
                        val dy2 = y2 - twoLastY2
                        wheelAccum += if (abs(dy1) >= abs(dy2)) dy1 else dy2
                        val steps = (wheelAccum / scrollStep).toInt()
                        if (steps != 0) {
                            client?.wheel(-steps.toLong())
                            wheelAccum -= steps * scrollStep
                        }
                    }
                }
                twoLastX = x1
                twoLastY = y1
                twoLastX2 = x2
                twoLastY2 = y2
                twoLastDist = dist
            }
            MotionEvent.ACTION_POINTER_UP, MotionEvent.ACTION_UP -> {
                if (!twoActive) return
                twoActive = false
                // UU：双指单击 = 鼠标右键（ScreenGestureFragment:440-452）。
                if (!twoMoved && event.eventTime - twoDownAt < 300L &&
                    hypot(event.getRawX(0) - twoStartX, event.getRawY(0) - twoStartY) <= slop &&
                    hypot(event.getRawX(1) - twoStartX2, event.getRawY(1) - twoStartY2) <= slop) {
                    buttonEdge(0, 2L, true)
                    buttonEdge(0, 2L, false)
                }
                // 剩下那根手指继续时不当成单击，指针也不跳。
                suppressTap = true
                moved = true
                pendingLeft = false
                val keep = if (event.actionMasked == MotionEvent.ACTION_POINTER_UP && event.actionIndex == 0) 1 else 0
                if (event.pointerCount > keep) {
                    lastX = event.getX(keep)
                    lastY = event.getY(keep)
                    downX = lastX
                    downY = lastY
                }
            }
        }
    }

    private fun clampPan(v: View) {
        if (zoom <= 1f) {
            zoom = 1f
            panX = 0f
            panY = 0f
            return
        }
        val maxX = (zoom - 1f) * v.width / 2f
        val maxY = (zoom - 1f) * v.height / 2f
        panX = panX.coerceIn(-maxX, maxX)
        panY = panY.coerceIn(-maxY, maxY)
    }

    private fun applyZoom() {
        surfaceView.scaleX = zoom
        surfaceView.scaleY = zoom
        surfaceView.translationX = panX
        surfaceView.translationY = panY
    }

    /** 退出沉浸式：把系统栏叫回来，供控制中心「全屏」格切换。 */
    private fun showBars() {
        try {
            if (android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.R) {
                window.insetsController?.show(android.view.WindowInsets.Type.systemBars())
            } else {
                @Suppress("DEPRECATION")
                window.decorView.systemUiVisibility = View.SYSTEM_UI_FLAG_VISIBLE
            }
        } catch (_: Exception) {
        }
    }

    /** 三档：0 = 按键映射启用时隐藏，1 = 全局隐藏，2 = 不隐藏。 */
    private fun hideAllowed(): Boolean {
        val s = ui.value
        if (s.guidePage >= 0 || s.vkEditing) return false
        // 面板开着时工具栏不收起（UU 同样如此），只由用户主动关闭面板。
        if (s.panel != PANEL_NONE) return false
        if (s.state != SessionState.STREAMING && s.state != SessionState.INVALIDATED) return false
        return when (s.hideMode) {
            0 -> s.vkOn && (s.gameKeys ?: s.vkKeys).isNotEmpty()
            1 -> true
            else -> false
        }
    }

    private fun bumpOverlay() {
        if (!::root.isInitialized) return
        root.removeCallbacks(hideRunnable)
        if (!hideAllowed()) return
        // 面板开着的时候给足阅读时间，工具栏裸着的时候按 UU 的 5 秒收起。
        val delay = if (ui.value.panel != PANEL_NONE) 15000L else 5000L
        root.postDelayed(hideRunnable, delay)
    }

    private fun showOverlay() {
        if (!ui.value.overlayOn) ui.value = ui.value.copy(overlayOn = true)
        bumpOverlay()
    }

    private fun hideOverlay() {
        val s = ui.value
        if (!hideAllowed()) return
        if (s.overlayOn || s.panel != PANEL_NONE) {
            ui.value = s.copy(overlayOn = false, panel = PANEL_NONE)
        }
    }

    private fun saveHideMode(mode: Int) {
        val store = Store(this)
        store.saveSettings(store.settings().copy(autoHideBar = mode))
        ui.value = ui.value.copy(hideMode = mode)
        bumpOverlay()
    }

    private fun refreshNetwork() {
        if (syntheticMode) return
        val cm = getSystemService(android.net.ConnectivityManager::class.java) ?: return
        val caps = cm.getNetworkCapabilities(cm.activeNetwork)
        val cellular = caps?.hasTransport(android.net.NetworkCapabilities.TRANSPORT_CELLULAR) == true
        val metered = caps?.hasCapability(android.net.NetworkCapabilities.NET_CAPABILITY_NOT_METERED) == false
        val type = when {
            caps == null -> "无默认网络"
            caps.hasTransport(android.net.NetworkCapabilities.TRANSPORT_VPN) -> "VPN"
            caps.hasTransport(android.net.NetworkCapabilities.TRANSPORT_WIFI) -> "Wi-Fi"
            cellular -> "移动网络"
            caps.hasTransport(android.net.NetworkCapabilities.TRANSPORT_ETHERNET) -> "有线网络"
            else -> "其他网络"
        }
        val label = if (metered) "$type · 计费网络" else type
        val saver = saverPolicy.decide(cellular, metered, caps != null)
        val old = ui.value
        if (old.networkLabel != label || saver != old.saver) {
            ui.value = old.copy(networkLabel = label, saver = saver)
            if (saver != old.saver) applySessionQuality()
        }
    }

    private fun refreshGameLayout(force: Boolean = false) {
        val s = ui.value
        val locked = s.inputOn && inputReady() && client?.gameScene(decoderEpoch) == true
        val tag = if (locked) client?.currentGame(decoderEpoch).orEmpty() else ""
        if (!force && tag == s.gameTag && locked == s.pointerLocked) return
        val keys = if (tag.isEmpty()) null else gameBindings().resolve(tag, keyProfiles())
        if (!s.vkEditing && s.vkOn && (s.gameKeys != null || keys != null)) resetInput()
        ui.value = ui.value.copy(pointerLocked = locked, gameTag = tag, gameKeys = keys)
    }

    private fun tick() {
        if (!::root.isInitialized) return
        root.removeCallbacks(tickRunnable)
        val s = ui.value
        if (s.state != SessionState.STREAMING) return
        refreshGameLayout()
        if (captureEpoch > 0 && !gameReady()) releaseGameMouse()
        if (s.audioOn) {
            val note = audioNote(client?.audioStatus() ?: "")
            if (note != s.audioNote) ui.value = ui.value.copy(audioNote = note)
        }
        if (clipRequest != null || (s.panel == PANEL_CONTROL && s.ccPage == CC_SAFETY)) refreshClipboard()
        meter.sample(android.os.SystemClock.elapsedRealtime())?.let {
            ui.value = ui.value.copy(sample = it)
            refreshNetwork()
            adaptQuality(it)
        }
        val quality = qualityNote(client?.qualityStatus() ?: "")
        val supported = client?.supportsQuality() == true
        if (quality != s.qualityNote || supported != s.supportsQuality) {
            ui.value = ui.value.copy(qualityNote = quality, supportsQuality = supported)
        }
        val snapshot = client?.displaySnapshot()
        val rates = snapshot?.takeIf {
            it.epoch == decoderEpoch && it.presented && presentedCount > 0 && displaySwitchTarget == null
        }?.let { hostRateLabel(it.captureFPS10, it.encodeFPS10) }
        if (ui.value.hostRates != rates) ui.value = ui.value.copy(hostRates = rates)
        snapshot?.let(::applyDisplaySnapshot)
        root.postDelayed(tickRunnable, 500L)
    }

    private fun requestDisplaySwitch(index: Int) {
        val link = client ?: return
        val snapshot = link.displaySnapshot() ?: return
        if (!snapshot.switchSupported || !snapshot.presented || !inputReady() ||
            snapshot.displays.none { it.first == index } || index == snapshot.activeDisplay || displaySwitchTarget != null) return
        resetInput()
        revokeClipboard()
        displaySwitchTarget = index
        displaySwitchEpoch = snapshot.epoch
        displayRestoreInput = ui.value.inputOn
        ui.value = ui.value.copy(inputOn = false, pointerLocked = false, gameTag = "", gameKeys = null, hostRates = null, displaySwitchPending = index, displayError = "")
        bumpOverlay()
        link.switchDisplay(index, snapshot.epoch) { accepted ->
            runOnUiThread {
                if (client !== link || closed) return@runOnUiThread
                val current = link.displaySnapshot()
                if (!accepted && current != null && current.epoch == displaySwitchEpoch && current.presented) {
                    displaySwitchTarget = null
                    val restoreInput = displayRestoreInput
                    displayRestoreInput = false
                    ui.value = ui.value.copy(inputOn = restoreInput, displaySwitchPending = null,
                        displayError = "被控端未能切换显示器，请重试。")
                    applyDisplaySnapshot(current)
                } else {
                    current?.let(::applyDisplaySnapshot)
                }
            }
        }
    }

    private fun applyDisplaySnapshot(snapshot: DisplaySnapshot) {
        val screens = snapshot.displays.map { RemoteDisplay(it.first, it.second) }
        val shown = ui.value
        if (shown.displays != screens || shown.activeDisplay != snapshot.activeDisplay ||
            shown.switchSupported != snapshot.switchSupported) {
            ui.value = shown.copy(displays = screens, activeDisplay = snapshot.activeDisplay,
                switchSupported = snapshot.switchSupported)
        }
        val target = displaySwitchTarget ?: return
        if (!snapshot.presented || snapshot.epoch == displaySwitchEpoch) return
        if (snapshot.activeDisplay == target) {
            displaySwitchTarget = null
            ui.value = ui.value.copy(displaySwitchPending = null, displayError = "")
        } else {
            displaySwitchTarget = null
            displayRestoreInput = false
            ui.value = ui.value.copy(displaySwitchPending = null,
                displayError = "被控端拒绝了显示器切换，已保留原画面。")
        }
    }

    private fun adaptQuality(sample: StreamSample) {
        val link = client ?: return
        val state = ui.value
        val active = state.adaptiveTier ?: state.tier
        val eligible = !state.demo && !state.saver && state.bitrate == 0 &&
            state.state == SessionState.STREAMING && surface != null && link.qualityReady()
        val next = presentationPolicy.next(sample, active, state.tier, eligible)
        if (next == active) return
        ui.value = state.copy(adaptiveTier = next.takeIf { it < state.tier })
        link.configureQuality(next.toLong(), 0, false)
    }

    private fun applySessionQuality() {
        presentationPolicy.reset()
        ui.value = ui.value.copy(adaptiveTier = null)
        val s = ui.value
        if (s.demo) return
        client?.configureQuality(s.tier.toLong(), s.bitrate, s.saver)
    }

    private fun qualityNote(raw: String): String {
        if (raw.isEmpty()) return ""
        val o = try {
            JSONObject(raw)
        } catch (t: Throwable) {
            return ""
        }
        if (o.optBoolean("pending")) return "调整中"
        val fps = o.optInt("appliedFps", 0)
        val kbps = o.optInt("appliedKbps", 0)
        if (fps <= 0 && kbps <= 0) return ""
        val mbps = if (kbps % 1000 == 0) {
            (kbps / 1000).toString()
        } else {
            String.format(java.util.Locale.US, "%.1f", kbps / 1000.0)
        }
        val text = (if (fps > 0) fps.toString() + " 帧" else "帧率未确认") +
            (if (kbps > 0) " · " + mbps + " Mbps" else "")
        val asked = o.optInt("requestedFps", 0)
        val hz = o.optInt("peerHz", 0)
        return if (asked > 0 && fps > 0 && fps < asked && hz > 0) text + "（被控端上限 " + hz + " Hz）" else text
    }

    private fun audioNote(raw: String): String {
        if (raw.isEmpty()) return ""
        val o = try {
            JSONObject(raw)
        } catch (t: Throwable) {
            return ""
        }
        if (!o.optBoolean("ready", false)) return "无音频轨"
        val text = o.optInt("rate", 48000).toString() + " Hz · " + o.optInt("channels", 2) + " 声道"
        return if (o.optBoolean("muted", false)) text + " · 已静音" else text
    }

    private fun clipReady(link: Client, epoch: Long) =
        Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && client === link &&
            current(link.generation) && !ui.value.demo && inputReady() &&
            surface?.isValid == true && decoderEpoch == epoch && displaySwitchTarget == null &&
            hasWindowFocus() && !isInPictureInPictureMode && link.clipboardReady(epoch)

    private fun clipRow(on: Boolean = false, canChange: Boolean = false, note: String = "") {
        val s = ui.value
        if (s.clipOn != on || s.clipCanChange != canChange || s.clipNote != note) {
            ui.value = s.copy(clipOn = on, clipCanChange = canChange, clipNote = note)
        }
    }

    private fun showClipStatus(link: Client, status: ClipboardStatus) {
        if (!status.available) return clipRow()
        val ready = clipReady(link, decoderEpoch)
        val limit = if (status.limit == 8192) "8 KiB" else "1 MiB"
        val note = when {
            status.enabled && clipListener == null -> "本机已停止，请重试关闭同步"
            !ready -> "等待当前画面呈现"
            !status.enabled -> "仅同步新复制的文字 · 离开会话自动关闭 · $limit"
            else -> "已发送 ${status.sent} · 已接收 ${status.received}" +
                (if (status.rejected > 0) " · 被拒 ${status.rejected}" else "") + " · $limit"
        }
        clipRow(status.enabled, status.enabled || ready, note)
    }

    private fun clearClipboard() {
        clipRequest?.cancel()
        clipRequest = null
        lastClipApplied = ""
        val listener = clipListener
        clipListener = null
        if (listener != null) runCatching { clipManager?.removePrimaryClipChangedListener(listener) }
        clipRow()
    }

    private fun revokeClipboard() {
        if (terminal() || client == null) clearClipboard()
        else if (clipRequest?.on == true || ui.value.clipOn) setClipSync(false)
        else if (clipRequest == null) clipRow()
    }

    private fun setClipSync(on: Boolean) {
        val link = client ?: return clearClipboard()
        val wasOn = ui.value.clipOn
        if (on) {
            if (clipRequest != null || wasOn || !ui.value.clipCanChange) return
            val status = link.clipboardStatus()
            if (status.available && status.enabled) return setClipSync(false)
            if (!clipReady(link, decoderEpoch) || !status.available) {
                return showClipStatus(link, status)
            }
        } else {
            if (clipRequest?.on == false) return
            clearClipboard() // Revoke locally before waiting for the control queue.
        }
        val request = ClipboardRequest(on, decoderEpoch)
        clipRequest = request
        clipRow(wasOn, false, if (on) "正在开启…" else "正在关闭…")
        link.setClipboardSync(request) { accepted ->
            runOnUiThread {
                if (clipRequest !== request || client !== link || !current(link.generation)) return@runOnUiThread
                val status = link.clipboardStatus()
                if (!on) {
                    clipRequest = null
                    if (!accepted && !status.available) {
                        clipRow(note = "本机已停止，未能确认会话状态")
                        return@runOnUiThread
                    }
                } else if (!clipReady(link, request.epoch) ||
                    !request.confirm(accepted, status, System.currentTimeMillis()) ||
                    !listenForCopies(link, request)) {
                    if (accepted || status.enabled) setClipSync(false) else {
                        clearClipboard()
                        showClipStatus(link, status)
                    }
                    Toast.makeText(this, "未能开启剪贴板同步", Toast.LENGTH_SHORT).show()
                    return@runOnUiThread
                }
                showClipStatus(link, status)
            }
        }
    }

    private fun activeClipStatus(link: Client, request: ClipboardRequest): ClipboardStatus? {
        if (clipRequest !== request || client !== link) return null
        val status = link.clipboardStatus()
        if (request.cancelled || !clipReady(link, request.epoch) || !status.available || !status.enabled) {
            setClipSync(false)
            return null
        }
        return status
    }

    private fun listenForCopies(link: Client, request: ClipboardRequest): Boolean {
        val manager = clipManager ?: return false
        if (clipListener != null) return false
        val listener = ClipboardManager.OnPrimaryClipChangedListener {
            val status = activeClipStatus(link, request) ?: return@OnPrimaryClipChangedListener
            val text = newClipText(manager, request, status.limit) ?: return@OnPrimaryClipChangedListener
            if (text != lastClipApplied) {
                // A different local copy breaks the echo chain. The same
                // remote text may legitimately be copied again later.
                lastClipApplied = ""
                link.sendClipboard(request, text)
            }
        }
        clipListener = listener
        return runCatching { manager.addPrimaryClipChangedListener(listener) }.isSuccess
    }

    // Only read plain text from a new notification. Never resolve URIs or sample on enable.
    private fun newClipText(manager: ClipboardManager, request: ClipboardRequest, limit: Int): String? {
        return try {
            if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return null
            val description = manager.primaryClipDescription ?: return null
            if (!request.newCopy(description.timestamp) ||
                !description.hasMimeType(ClipDescription.MIMETYPE_TEXT_PLAIN)) return null
            val clip = manager.primaryClip ?: return null
            if (clip.description.timestamp != description.timestamp || clip.itemCount == 0) return null
            clip.getItemAt(0).text?.takeIf { it.length in 1..limit }?.toString()
        } catch (_: Exception) { null }
    }

    private fun refreshClipboard() {
        val link = client ?: return clearClipboard()
        val request = clipRequest
        if (request == null) {
            val status = link.clipboardStatus()
            // An unexpected native grant is never permission to attach or drain a previous queue.
            if (status.available && status.enabled && !ui.value.clipOn) return setClipSync(false)
            return showClipStatus(link, status)
        }
        if (clipListener == null) return // Pending toggle; polling is not consent.
        val status = activeClipStatus(link, request) ?: return
        showClipStatus(link, status)
        val text = link.nextClipboard()
        if (text == lastClipApplied || !status.accepts(text) || !clipReady(link, request.epoch)) return
        lastClipApplied = text
        try {
            clipManager?.setPrimaryClip(ClipData.newPlainText("OpenGV", text))
        } catch (_: Exception) {
            lastClipApplied = ""
        }
    }

}
