package com.opengv.controller.session

import android.content.res.Configuration
import com.opengv.desktop.bridge.Mods
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.displayCutout
import androidx.compose.foundation.layout.exclude
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.systemBars
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicText
import androidx.compose.foundation.text.TextAutoSize
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.runtime.getValue
import androidx.compose.runtime.setValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.opengv.controller.ui.Brand
import com.opengv.controller.ui.Good
import com.opengv.controller.ui.IconKind
import com.opengv.controller.ui.OverlayDim
import com.opengv.controller.ui.OverlayInk
import com.opengv.controller.ui.Scrim
import com.opengv.controller.ui.ScrimSoft
import com.opengv.controller.ui.TinyIcon
import com.opengv.controller.ui.Warn

/** 会话页的全部界面状态；Activity 只持有这一份副本，界面层不做任何协议判断。 */
data class RemoteDisplay(val index: Int, val label: String)

data class SessionUi(
    val name: String = "",
    val state: Int = 0,
    val detail: String = "",
    val failureReason: String = "",
    val directory: Boolean = false,
    val demo: Boolean = false,
    val frames: Long = 0L,
    val hostRates: String? = null,
    val sample: StreamSample? = null,
    val networkLabel: String = "",
    val saver: Boolean = false,
    val supportsQuality: Boolean = false,
    val presented: Long = 0L,
    val videoW: Int = 0,
    val videoH: Int = 0,
    val inputOn: Boolean = false,
    val rightClick: Boolean = false,
    /** 「显示鼠标按键」浮层（UU 的 dk.xml）：仅鼠标指针模式可用。 */
    val showPointerButtons: Boolean = false,
    val panel: Int = PANEL_NONE,
    val gameMouse: Boolean = true,
    val mouseMode: Int = MOUSE_DIRECT,
    val guidePage: Int = -1,
    val showStats: Boolean = true,
    val avoidCutout: Boolean = true,
    val tier: Int = 0,
    val bitrate: Int = 4,
    val ended: Boolean = false,
    val waitSeconds: Int = 0,
    val pointerLocked: Boolean = false,
    val gameTag: String = "",
    val gameKeys: List<VkKey>? = null,
    val vkOn: Boolean = true,
    val vkEditing: Boolean = false,
    val vkKeys: List<VkKey> = emptyList(),
    /** 工具栏与顶栏是否可见；空闲后收起，点一下画面再唤出。 */
    val overlayOn: Boolean = true,
    /** 0 = 按键映射启用时隐藏，1 = 全局隐藏，2 = 不隐藏。 */
    val hideMode: Int = 1,
    val audioOn: Boolean = false,
    val audioMuted: Boolean = false,
    val audioNote: String = "",
    val clipOn: Boolean = false,
    val clipCanChange: Boolean = false,
    val clipNote: String = "",
    /** 被控端实际生效的帧率与码率（来自状态快照）；空串表示尚未拿到。 */
    val adaptiveTier: Int? = null,
    val qualityNote: String = "",
    /** 控制中心当前子页：0 = 聚合页，其余见 SessionControlCenter 的 CC_*。 */
    val ccPage: Int = 0,
    /** 是否隐藏系统栏（沉浸式全屏）。 */
    val fullscreen: Boolean = true,
    val displays: List<RemoteDisplay> = emptyList(),
    val activeDisplay: Int = -1,
    val switchSupported: Boolean = false,
    val displaySwitchPending: Int? = null,
    val displayError: String = "",
)

/** 状态码 → 文案与颜色；与 SessionState 常量一一对应。 */
private fun stateText(ui: SessionUi): Pair<String, Color> = when (ui.state) {
    SessionState.DIALING -> "正在连接" to Warn
    SessionState.WAITING_CONSENT -> "等待对方同意" to Warn
    SessionState.STREAMING -> when {
        ui.presented == 0L -> "等待首帧" to Warn
        ui.demo -> "演示画面" to Good
        else -> "已进入桌面" to Good
    }
    SessionState.INVALIDATED -> "画面重建中" to Warn
    SessionState.FAILED -> "连接失败" to Color(0xFFFC5050)
    SessionState.CLOSED -> "已结束" to OverlayDim
    else -> "空闲" to OverlayDim
}

private val SessionUi.live: Boolean
    get() = state == SessionState.STREAMING || state == SessionState.INVALIDATED

/** Both the mapping sheet and the drag canvas are local-only. */
internal val SessionUi.mappingEditorOpen: Boolean
    get() = vkEditing || panel == PANEL_VK

private val barTextStyle = TextStyle(fontSize = 12.sp, fontWeight = FontWeight.Medium)
private val barNoteStyle = TextStyle(fontSize = 11.sp)
private val barAutoSize = TextAutoSize.StepBased(minFontSize = 6.sp, maxFontSize = 12.sp)

/** 从详到简，只取能完整显示的一项。本机演示有呈现帧率，没有网络码率。 */
internal fun SessionUi.barStats(): List<String> {
    if (!showStats || state != SessionState.STREAMING || presented <= 0L) return emptyList()
    val measured = sample ?: return listOf("采样中")
    val fps = "${measured.presentedFps} FPS"
    return if (demo) listOf(fps) else listOf("$fps · ${measured.rate}", fps)
}

/** 只拿操作和退出量完后剩下的宽度。统计整项取舍，不把截断的数字当作读数。 */
@Composable
private fun StatusChip(
    label: String,
    compact: String,
    tone: Color,
    stats: List<String>,
    note: String,
    modifier: Modifier,
) {
    BoxWithConstraints(modifier) {
        val measurer = rememberTextMeasurer()
        val density = LocalDensity.current
        fun width(text: String, style: TextStyle) =
            measurer.measure(text, style, softWrap = false, maxLines = 1).size.width

        val inset = if (maxWidth < 64.dp) 4.dp else 8.dp
        val gap = with(density) { 6.dp.roundToPx() }
        val room = constraints.maxWidth - 2 * with(density) { inset.roundToPx() }
        val title = if (width(label, barTextStyle) <= room) label else compact
        val afterTitle = room - width(title, barTextStyle)
        val dot = afterTitle >= 2 * gap
        val remaining = afterTitle - if (dot) 2 * gap else 0
        val metric = stats.firstOrNull { width(it, barNoteStyle) + gap <= remaining }
        val metricWidth = metric?.let { width(it, barNoteStyle) } ?: 0
        val extra = remaining - if (metric != null) metricWidth + gap else 0

        Row(
            Modifier.height(34.dp).background(Scrim, CircleShape).padding(horizontal = inset),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            if (dot) {
                Box(Modifier.size(6.dp).background(tone, CircleShape))
                Spacer(Modifier.width(6.dp))
            }
            BasicText(
                title, style = barTextStyle.copy(color = tone), autoSize = barAutoSize,
                maxLines = 1, softWrap = false,
                modifier = Modifier.semantics { contentDescription = label },
            )
            if (metric != null) {
                Spacer(Modifier.width(6.dp))
                // 段落和绘制节点都只用选中读数的实测宽度，不能把后面留给设备名的空间算进去。
                BasicText(
                    metric, modifier = Modifier.width(with(density) { metricWidth.toDp() }),
                    style = barNoteStyle.copy(color = OverlayInk), maxLines = 1, softWrap = false,
                )
            }
            if (extra >= with(density) { barNoteStyle.fontSize.roundToPx() * 3 } + gap && note.isNotBlank()) {
                Spacer(Modifier.width(6.dp))
                BasicText(
                    note, style = barNoteStyle.copy(color = OverlayDim),
                    modifier = Modifier.widthIn(max = 160.dp),
                    maxLines = 1, softWrap = false, overflow = TextOverflow.Ellipsis,
                )
            }
        }
    }
}

@Composable
internal fun SessionTopBar(
    ui: SessionUi,
    onToggleInput: () -> Unit,
    onDisconnect: () -> Unit,
    modifier: Modifier = Modifier,
    toolbarInset: Dp = 0.dp,
    pointerButtonsOn: Boolean = false,
) {
    // 键盘贴底，仍保留开关；其它面板、引导和「完成布局」占用自己的操作层。
    val live = ui.live
    if ((live && (!ui.overlayOn || ui.vkEditing)) || ui.guidePage >= 0 ||
        (ui.panel != PANEL_NONE && ui.panel != PANEL_KEYBOARD)) return

    val (state, tone) = stateText(ui)
    val picture = ui.state == SessionState.STREAMING && ui.presented > 0
    val ready = picture && ui.videoW > 0 && ui.videoH > 0
    val inputOn = ui.inputOn
    val exitLabel = if (ui.demo) "退出演示" else "退出会话"
    val (label, compact) = when {
        picture && ui.demo -> state to "演示"
        picture && inputOn && ui.pointerLocked -> "鼠标已锁定" to "锁鼠"
        picture -> "已连接" to "在线"
        ui.state == SessionState.STREAMING -> state to "待帧"
        ui.state == SessionState.INVALIDATED -> state to "重建"
        ui.state == SessionState.WAITING_CONSENT -> state to "待同意"
        else -> state to state
    }
    val note = when {
        ui.state == SessionState.WAITING_CONSENT && ui.waitSeconds > 0 -> "${ui.waitSeconds}s"
        ui.state != SessionState.STREAMING && ui.detail.isNotBlank() -> ui.detail
        ui.demo -> ""
        else -> ui.name
    }
    val stats = remember(ui.showStats, picture, ui.demo, ui.sample) { ui.barStats() }
    // 外层 viewport 已按设置避让挖孔，顶栏只补上尚未避让的系统栏区域。
    val safe = if (ui.avoidCutout) WindowInsets.systemBars.exclude(WindowInsets.displayCutout)
        else WindowInsets.systemBars.union(WindowInsets.displayCutout)
    BoxWithConstraints(
        modifier.windowInsetsPadding(safe.only(WindowInsetsSides.Top + WindowInsetsSides.Horizontal))
            .fillMaxWidth().padding(top = 4.dp),
    ) {
        // 矮窗口里，UuPointerButtons 的中键和滚轮（距底 200 + 高 100）也会抵达顶栏。
        // 它们与右侧工具栏都从屏幕边缘算起，取较宽者，不叠加。
        val pointerInset = if (pointerButtonsOn && maxHeight < 300.dp + 48.dp) 98.dp else 0.dp
        val end = maxOf(toolbarInset, pointerInset)
        // 极窄分屏先让出外边距，给两字状态、四字开关（含内边距 56dp）和退出热区留位。
        val available = maxWidth - end
        val margin = if (available < 160.dp) 0.dp else 4.dp
        val gateMax = ((available - margin * 3 - 48.dp) * .55f).coerceAtLeast(56.dp)
        Row(
            Modifier.fillMaxWidth().padding(start = margin * 2, end = end + margin).height(48.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            StatusChip(label, compact, tone, stats, note, Modifier.weight(1f).padding(end = 4.dp))
            if (live) {
                Box(
                    Modifier.widthIn(min = 48.dp, max = gateMax).height(48.dp)
                        .toggleable(
                            value = inputOn, enabled = ready, role = Role.Switch,
                            onValueChange = { onToggleInput() },
                        )
                        .padding(vertical = 7.dp)
                        .background(if (inputOn) Color(0xE609433B) else Scrim, CircleShape)
                        .padding(horizontal = if (gateMax < 80.dp) 4.dp else 8.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    BasicText(
                        if (inputOn) "操作已开" else "操作已关",
                        style = barTextStyle.copy(color = if (ready) OverlayInk else OverlayDim),
                        autoSize = barAutoSize, maxLines = 1, softWrap = false,
                    )
                }
            }
            Box(
                Modifier.size(48.dp)
                    .clickable(role = Role.Button, onClick = onDisconnect)
                    .semantics { contentDescription = exitLabel }
                    .padding(7.dp).background(Scrim, CircleShape),
                contentAlignment = Alignment.Center,
            ) { TinyIcon(IconKind.Power, tint = Color(0xFFFF7373), size = 18) }
        }
    }
}

/** 失败 / 已结束的中央卡片，仍然给重试与关闭两个出口。 */
@Composable
private fun EndedCard(
    ui: SessionUi,
    onRetry: () -> Unit,
    onNewCode: (String) -> Unit,
    onDisconnect: () -> Unit,
) {
    val failed = ui.state == SessionState.FAILED
    val action = ConnectionFeedback.recovery(ui.directory, ui.failureReason)
    var editingCode by remember(ui.state, ui.failureReason) { mutableStateOf(false) }
    if (failed && action == Recovery.UPDATE_CODE && editingCode) {
        LanCodeRetryDialog(onDismiss = { editingCode = false }, onConfirm = { code ->
            editingCode = false
            onNewCode(code)
        })
    }
    Box(
        Modifier
            .background(PanelBg, RoundedCornerShape(18.dp))
            .padding(horizontal = 22.dp, vertical = 18.dp)
            .clickable(
                interactionSource = remember { MutableInteractionSource() },
                indication = null,
            ) {},
    ) {
        Column(horizontalAlignment = Alignment.CenterHorizontally) {
            Text(
                if (failed) "连接失败" else "会话已结束",
                color = OverlayInk, fontSize = 15.sp, fontWeight = FontWeight.SemiBold,
            )
            Spacer(Modifier.height(6.dp))
            Text(
                if (ui.detail.isNotEmpty()) ui.detail else if (failed) {
                    "无法连接被控端，请检查地址、端口及远程协助开关"
                } else {
                    "画面已关闭"
                },
                color = OverlayDim, fontSize = 12.sp, textAlign = TextAlign.Center,
            )
            Spacer(Modifier.height(16.dp))
            Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                if (failed && action in setOf(Recovery.UPDATE_CODE, Recovery.RETRY)) {
                    Box(
                        Modifier
                            .background(Brand, RoundedCornerShape(12.dp))
                            .clickable(
                                interactionSource = remember { MutableInteractionSource() },
                                indication = null,
                                onClick = { if (action == Recovery.UPDATE_CODE) editingCode = true else onRetry() },
                            )
                            .padding(horizontal = 20.dp, vertical = 9.dp),
                    ) { Text(if (action == Recovery.UPDATE_CODE) "重新输入验证码" else "重新连接", color = Color.White, fontSize = 13.sp) }
                }
                Box(
                    Modifier
                        .background(ScrimSoft, RoundedCornerShape(12.dp))
                        .clickable(
                            interactionSource = remember { MutableInteractionSource() },
                            indication = null,
                            onClick = onDisconnect,
                        )
                        .padding(horizontal = 20.dp, vertical = 9.dp),
                ) { Text(if (ui.directory) "返回我的设备" else "关闭", color = OverlayInk, fontSize = 13.sp) }
            }
        }
    }
}

/** 横屏会话外壳：画面在底层，这里只叠状态条、小白点与面板。 */
@Composable
fun SessionOverlay(
    ui: SessionUi,
    onToggleInput: () -> Unit,
    onOpenPanel: (Int) -> Unit,
    onGameMouse: (Boolean) -> Unit,
    onMouseMode: (Int) -> Unit,
    onRightClick: (Boolean) -> Unit,
    onShowPointer: (Boolean) -> Unit,
    onPip: () -> Unit,
    onMouseButton: (Int, Boolean) -> Unit,
    onWheel: (Int) -> Unit,
    onKey: (Int, Int) -> Unit,
    onKeyDown: (Int, Int, Int) -> Unit,
    onKeyUp: (Int, Int) -> Unit,
    onSendText: (String, (Boolean) -> Unit) -> Unit,
    onGuideNext: () -> Unit,
    onRetry: () -> Unit,
    onNewCode: (String) -> Unit,
    onDisconnect: () -> Unit,
    onSwitchDisplay: (Int) -> Unit,
    onTier: (Int) -> Unit,
    onSaver: (Boolean) -> Unit,
    onBitrate: (Int) -> Unit,
    onVkToggle: (Boolean) -> Unit,
    onVkEdit: (Boolean) -> Unit,
    onVkStyle: (VkKey) -> Unit,
    onVkLook: (Long, Long) -> Unit,
    onVkAdd: (String, Int, Int, VkKind) -> Unit,
    onVkRemove: (Int) -> Unit,
    onVkMove: (Int, Float, Float) -> Unit,
    onVkPress: (VkKey, Boolean) -> Unit,
    onVkShare: () -> String,
    onVkImport: (String) -> Boolean,
    onVkUndo: () -> Unit,
    onShowOverlay: () -> Unit,
    onAudio: (Boolean) -> Unit,
    onAudioMuted: (Boolean) -> Unit,
    onClip: (Boolean) -> Unit,
    onHideMode: (Int) -> Unit,
    onCcPage: (Int) -> Unit,
    onRotate: () -> Unit,
    onFullscreen: () -> Unit,
    onShowGuide: () -> Unit,
    onCaptureScreenshot: () -> Unit,
) {
    val live = ui.live
    val landscape = LocalConfiguration.current.orientation == Configuration.ORIENTATION_LANDSCAPE
    var annotating by remember { mutableStateOf(false) }
    var annotationColor by remember { mutableStateOf(0) }
    var annotationWidth by remember { mutableStateOf(1) }
    val annotationStrokes = remember { mutableStateListOf<AnnotationStroke>() }
    var activeAnnotationStroke by remember { mutableStateOf<AnnotationStroke?>(null) }
    // 编辑映射时只保留本地编辑控件，暂停标注，避免遮挡「完成布局」或误发快捷键。
    val toolbarOn = live && !ui.mappingEditorOpen && (ui.overlayOn || ui.panel != PANEL_NONE)
    val drawing = annotating && !ui.mappingEditorOpen
    val barInset = if (toolbarOn) 60.dp else 0.dp
    BackHandler(enabled = (live && ui.vkEditing) || ui.panel != PANEL_NONE || (live && !ui.overlayOn)) {
        when {
            live && ui.vkEditing && ui.panel == PANEL_NONE -> onVkEdit(false)
            ui.panel == PANEL_CONTROL && ui.ccPage != CC_HUB -> onCcPage(CC_HUB)
            ui.panel != PANEL_NONE -> onOpenPanel(PANEL_NONE)
            else -> onShowOverlay()
        }
    }
    Box(Modifier.fillMaxSize()) {
        if (live && (annotating || annotationStrokes.isNotEmpty() || activeAnnotationStroke != null)) {
            AnnotationLayer(
                enabled = drawing,
                strokes = annotationStrokes,
                activeStroke = activeAnnotationStroke,
                // Overlay coordinates stay screen-relative while the UU toolbar auto-hides/shows.
                modifier = Modifier.fillMaxSize(),
                onStart = { point ->
                    activeAnnotationStroke = AnnotationStroke(
                        points = listOf(point),
                        color = AnnotationPalette[annotationColor],
                        widthDp = listOf(2.5f, 5f, 9f)[annotationWidth],
                    )
                },
                onMove = { point ->
                    val stroke = activeAnnotationStroke ?: return@AnnotationLayer
                    if (stroke.points.size < 2048) {
                        activeAnnotationStroke = stroke.copy(points = stroke.points + point)
                    }
                },
                onFinish = {
                    activeAnnotationStroke?.let { stroke ->
                        if (annotationStrokes.size >= 120) annotationStrokes.removeAt(0)
                        annotationStrokes.add(stroke)
                    }
                    activeAnnotationStroke = null
                },
                onActivity = onShowOverlay,
            )
        }
        val layout = if (ui.vkEditing) ui.vkKeys else ui.gameKeys ?: ui.vkKeys
        val visibleKeys = remember(layout, ui.vkEditing, ui.pointerLocked, ui.demo) {
            if (ui.vkEditing || ui.pointerLocked || ui.demo) layout else layout.filterNot { it.kind == VkKind.LOOK }
        }
        if (live && !drawing && ui.vkOn && visibleKeys.isNotEmpty() &&
            ui.guidePage < 0 && ui.panel == PANEL_NONE && (ui.inputOn || ui.vkEditing || ui.demo)) {
            androidx.compose.runtime.key(ui.gameTag.takeUnless { ui.vkEditing }, ui.pointerLocked && !ui.vkEditing) {
                VkLayer(visibleKeys, ui.vkEditing, onVkMove, onVkLook, onVkPress)
            }
            if (ui.vkEditing) {
                Box(Modifier.align(Alignment.TopCenter).padding(top = 12.dp)) {
                    QuickTile("完成布局", Modifier.width(112.dp)) { onVkEdit(false) }
                }
            }
        }
        val pointerButtonsOn = live && !ui.mappingEditorOpen && !annotating && ui.showPointerButtons &&
            ui.mouseMode == MOUSE_TRACKPAD && ui.panel == PANEL_NONE
        SessionTopBar(
            ui, onToggleInput, onDisconnect,
            modifier = Modifier.align(Alignment.TopCenter),
            toolbarInset = if (landscape) barInset else 0.dp,
            pointerButtonsOn = pointerButtonsOn,
        )
        if (ui.state == SessionState.FAILED || ui.state == SessionState.CLOSED) {
            Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                EndedCard(ui, onRetry, onNewCode, onDisconnect)
            }
        }
        Box(
            modifier = Modifier
                .fillMaxSize()
                .padding(
                    end = if (toolbarOn && landscape) barInset else 0.dp,
                    bottom = if (toolbarOn && !landscape) barInset else 0.dp,
                ),
        ) {
        if (ui.panel == PANEL_CONTROL) {
            ControlCenterSheet(
                onDismiss = { onOpenPanel(PANEL_NONE) },
                onActivity = onShowOverlay,
            ) {
                ControlCenter(
                    ui = ui,
                    onToggleInput = onToggleInput,
                    onOpenPanel = onOpenPanel,
                    onCcPage = onCcPage,
                    onTier = onTier,
                    onSaver = onSaver,
                    onMouseMode = onMouseMode,
                    onRightClick = onRightClick,
                    onShowPointer = onShowPointer,
                    onPip = onPip,
                    onAudio = onAudio,
                    onAudioMuted = onAudioMuted,
                    onClip = onClip,
                    onHideMode = onHideMode,
                    onKey = onKey,
                    onVkToggle = onVkToggle,
                    onVkEdit = onVkEdit,
                    onRotate = onRotate,
                    onFullscreen = onFullscreen,
                    onShowGuide = onShowGuide,
                    onRetry = onRetry,
                    onDisconnect = onDisconnect,
                )
            }
        } else if (ui.panel != PANEL_NONE && ui.panel != PANEL_KEYBOARD) {
            PanelSheet(
                onDismiss = { onOpenPanel(PANEL_NONE) },
                onActivity = onShowOverlay,
            ) {
        when (ui.panel) {
            PANEL_DISPLAY -> DisplayPanel(
                supported = ui.supportsQuality,
                demo = ui.demo,
                saver = ui.saver,
                onSaver = onSaver,
                tier = ui.tier,
                bitrate = ui.bitrate,
                onTier = onTier,
                onBitrate = onBitrate,
                onClose = { onOpenPanel(PANEL_NONE) },
            )
            PANEL_INFO -> InfoPanel(
                hostRates = ui.hostRates,
                sample = ui.sample,
                networkLabel = ui.networkLabel,
                demo = ui.demo,
                saver = ui.saver,
                name = ui.name,
                stateLabel = stateText(ui).first,
                videoW = ui.videoW,
                videoH = ui.videoH,
                frames = ui.frames,
                presented = ui.presented,
                tier = ui.adaptiveTier ?: ui.tier,
                quality = ui.qualityNote,
                inputOn = ui.inputOn,
                onClose = { onOpenPanel(PANEL_NONE) },
            )
            PANEL_POINTER -> PointerPanel(
                gameMouse = ui.gameMouse,
                onGameMouse = onGameMouse,
                mouseMode = ui.mouseMode,
                rightClick = ui.rightClick,
                onMouseMode = onMouseMode,
                onRightClick = onRightClick,
                onClose = { onOpenPanel(PANEL_NONE) },
            )
            PANEL_ANNOTATE -> AnnotatePanel(
                annotating = annotating,
                colorIndex = annotationColor,
                widthIndex = annotationWidth,
                strokeCount = annotationStrokes.size,
                onToggle = { enabled ->
                    annotating = enabled
                    if (enabled) onOpenPanel(PANEL_NONE)
                },
                onColor = { annotationColor = it.coerceIn(AnnotationPalette.indices) },
                onWidth = { annotationWidth = it.coerceIn(0, 2) },
                onUndo = {
                    if (annotationStrokes.isNotEmpty()) annotationStrokes.removeAt(annotationStrokes.lastIndex)
                },
                onClear = {
                    activeAnnotationStroke = null
                    annotationStrokes.clear()
                },
                onScreenshot = onCaptureScreenshot,
                onClose = { onOpenPanel(PANEL_NONE) },
            )
            PANEL_FILE -> FilePanel(onClose = { onOpenPanel(PANEL_NONE) })
            PANEL_PRIVACY -> PrivacyPanel(
                inputOn = ui.inputOn,
                onClose = { onOpenPanel(PANEL_NONE) },
            )
            PANEL_VK -> VkPanel(
                enabled = ui.vkOn,
                editing = ui.vkEditing,
                keys = ui.vkKeys,
                onToggle = onVkToggle,
                onEdit = onVkEdit,
                gameTag = ui.gameTag,
                onStyle = onVkStyle,
                onAdd = onVkAdd,
                onRemove = onVkRemove,
                onShare = onVkShare,
                onImport = onVkImport,
                onUndo = onVkUndo,
                onClose = { onOpenPanel(PANEL_NONE) },
            )
            PANEL_SCREENS -> ScreensPanel(
                name = ui.name,
                videoW = ui.videoW,
                videoH = ui.videoH,
                displays = ui.displays,
                activeDisplay = ui.activeDisplay,
                switchSupported = ui.switchSupported,
                pendingIndex = ui.displaySwitchPending,
                error = ui.displayError,
                onSelect = onSwitchDisplay,
                onClose = { onOpenPanel(PANEL_NONE) },
            )
            else -> {}
        }
            }
        }
        }
        if (ui.panel == PANEL_KEYBOARD) {
            // UU 的键盘是一条贴底通宽面板，停在工具条内侧：横屏让出右侧 60dp，竖屏让出底部 60dp。
            Box(
                modifier = Modifier
                    .align(Alignment.BottomCenter)
                    .fillMaxWidth()
                    .padding(
                        end = if (toolbarOn && landscape) barInset else 0.dp,
                        bottom = if (toolbarOn && !landscape) barInset else 0.dp,
                    ),
            ) {
                KeyboardPanel(
                    canType = ui.inputOn && !ui.demo,
                    onSendText = onSendText,
                    onKeyDown = onKeyDown,
                    onKeyUp = onKeyUp,
                    onClose = { onOpenPanel(PANEL_NONE) },
                )
            }
        }
        if (toolbarOn) {
            Box(
                modifier = Modifier
                    .align(if (landscape) Alignment.CenterEnd else Alignment.BottomCenter)
                    .onTouchActivity(onShowOverlay),
            ) {
                UuScreenToolbar(
                    landscape = landscape,
                    controlOpen = ui.panel == PANEL_CONTROL,
                    keyboardOpen = ui.panel == PANEL_KEYBOARD,
                    annotateOpen = annotating || ui.panel == PANEL_ANNOTATE,
                    inputOn = ui.inputOn,
                    onOperations = { onOpenPanel(if (ui.panel == PANEL_CONTROL) PANEL_NONE else PANEL_CONTROL) },
                    onShowDesktop = { onKey(0x44, Mods.WIN) },
                    onShowWindows = { onKey(0x09, Mods.WIN) },
                    onKeyboard = { onOpenPanel(if (ui.panel == PANEL_KEYBOARD) PANEL_NONE else PANEL_KEYBOARD) },
                    onAnnotate = { onOpenPanel(if (ui.panel == PANEL_ANNOTATE) PANEL_NONE else PANEL_ANNOTATE) },
                    onPip = onPip,
                )
            }
        }
        if (pointerButtonsOn) {
            UuPointerButtons(onButton = onMouseButton, onWheel = onWheel)
        }
        if (ui.guidePage >= 0) {
            GestureGuide(
                page = ui.guidePage,
                mouseMode = ui.mouseMode,
                onNext = onGuideNext,
                onDismiss = onGuideNext,
            )
        }
    }
}
