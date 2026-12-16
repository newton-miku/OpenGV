package com.opengv.controller.session

import android.content.res.Configuration
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import com.opengv.desktop.bridge.Mods
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.opengv.controller.ui.OgvIcon
import com.opengv.controller.ui.OgvIcons

/** 画质档位的行尾文案；与「帧率与画面」面板里的选项保持一致。 */
internal fun tierLabel(tier: Int): String = when (tier) {
    2 -> "超清 144 FPS"
    1 -> "清晰 60 FPS"
    else -> "流畅 30 FPS"
}

/**
 * 控制中心的页码：0 是「操作」拉起的聚合页，其余是 UU 那四个子页（显示 / 安全 / 外设与存储 / 更多）。
 * 返回键先回到聚合页，再按一次才关面板。
 */
internal const val CC_HUB = 0
internal const val CC_DISPLAY = 1
internal const val CC_SAFETY = 2
internal const val CC_DEVICE = 3
internal const val CC_MORE = 4
internal const val CC_OTHER = 5
internal const val CC_WINDOWS = 6

// 色板取自 UU 逆向：面板底 drawable/a5，行底 colors.xml:568-574，开关 o.xml:22-40。
private val CcPanelBg = Color(0xE6242429)
private val CcRowBg = Color(0xE5626269)
private val CcRowPress = Color(0xF231353C)
private val CcRowOff = Color(0xB2626269)
private val CcSectionInk = Color(0x80FFFFFF)
private val CcTitle = Color(0xFFFFFFFF)
private val CcValue = Color(0xB2FFFFFF)
private val CcDisabledInk = Color(0xFF8A8D91)
private val CcDivider = Color(0x4D86898E)
private val CcArrow = Color(0x99FFFFFF)
private val CcSwitchOn = Color(0xFF3A7BFC)
private val CcSwitchOnEdge = Color(0xFF275BD6)
private val CcSwitchOff = Color(0x99626269)
private val CcSwitchOffEdge = Color(0xB223272D)

/**
 * 控制中心的外壳，按 UU 逆向（layout/ac.xml 的容器 gravity=end|bottom + D9/g2.java 的尺寸回调）复刻：
 * 横屏贴在屏幕右缘、通高，宽度 max(屏宽 34%, 274dp)，平板/折叠屏固定 340dp；
 * 竖屏通宽、高度取根高的 38%（平板/折叠屏 42%）；底色 #e6242429，
 * 没有标题栏、没有关闭按钮、没有压暗遮罩，点面板外即关闭。
 */
@Composable
fun ControlCenterSheet(
    onDismiss: () -> Unit,
    onActivity: () -> Unit = {},
    content: @Composable ColumnScope.() -> Unit,
) {
    val config = LocalConfiguration.current
    val landscape = config.orientation == Configuration.ORIENTATION_LANDSCAPE
    val wide = config.smallestScreenWidthDp >= 600
    BoxWithConstraints(modifier = Modifier.fillMaxSize()) {
        // 点面板外即关闭；小白点画在面板之上，面板开着时仍能收起重开。
        Box(
            modifier = Modifier
                .fillMaxSize()
                .clickable(
                    interactionSource = remember { MutableInteractionSource() },
                    indication = null,
                    onClick = onDismiss,
                ),
        )
        Column(
            modifier = Modifier
                .align(if (landscape) Alignment.CenterEnd else Alignment.BottomEnd)
                .then(
                    if (landscape) {
                        Modifier
                            .width(if (wide) 340.dp else maxOf(maxWidth * 0.34f, 274.dp))
                            .fillMaxHeight()
                    } else {
                        Modifier
                            .fillMaxWidth()
                            .height(maxHeight * if (wide) 0.42f else 0.38f)
                    },
                )
                .clickable(
                    interactionSource = remember { MutableInteractionSource() },
                    indication = null,
                ) {}
                .onTouchActivity(onActivity)
                .background(CcPanelBg)
                .verticalScroll(rememberScrollState())
                .padding(top = 2.dp, bottom = 40.dp),
            content = content,
        )
    }
}

@Composable
private fun CcSection(title: String) {
    Text(
        title,
        color = CcSectionInk,
        fontSize = 12.sp,
        modifier = Modifier.padding(start = 16.dp, end = 16.dp, top = 12.dp, bottom = 4.dp),
    )
}

/** 一组行共用一张 8dp 圆角底，行与行之间用 1dp 分隔线。 */
@Composable
private fun CcGroup(content: @Composable ColumnScope.() -> Unit) {
    Column(
        modifier = Modifier
            .padding(horizontal = 16.dp)
            .clip(RoundedCornerShape(8.dp))
            .background(CcRowBg),
        content = content,
    )
}

@Composable
private fun CcDivider() {
    Box(
        Modifier
            .fillMaxWidth()
            .padding(horizontal = 12.dp)
            .height(1.dp)
            .background(CcDivider),
    )
}

/** 行尾箭头：UU 的 drawable/a3，4×8dp、1dp 描边、白色 60%。 */
@Composable
private fun CcChevron(tint: Color, left: Boolean = false) {
    Canvas(Modifier.size(4.dp, 8.dp)) {
        val w = size.width
        val h = size.height
        val sw = 1.dp.toPx()
        if (left) {
            drawLine(tint, Offset(0f, 0f), Offset(w, h / 2f), sw, StrokeCap.Round)
            drawLine(tint, Offset(w, h / 2f), Offset(0f, h), sw, StrokeCap.Round)
        } else {
            drawLine(tint, Offset(w, 0f), Offset(0f, h / 2f), sw, StrokeCap.Round)
            drawLine(tint, Offset(0f, h / 2f), Offset(w, h), sw, StrokeCap.Round)
        }
    }
}

/** 分区里的一行：图标 + 标题 + 行尾现值 + 箭头，最小 48dp，标题 13sp、现值 12sp。 */
@Composable
private fun CcRow(
    icon: Int,
    title: String,
    value: String = "",
    enabled: Boolean = true,
    monochrome: Boolean = true,
    onClick: () -> Unit,
) {
    val press = remember { MutableInteractionSource() }
    val pressed by press.collectIsPressedAsState()
    val ink = if (enabled) CcTitle else CcDisabledInk
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 48.dp)
            .background(
                when {
                    !enabled -> CcRowOff
                    pressed -> CcRowPress
                    else -> Color.Transparent
                },
            )
            .clickable(
                enabled = enabled,
                interactionSource = press,
                indication = null,
                onClick = onClick,
            )
            .padding(horizontal = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        OgvIcon(icon, size = 20.dp, tint = if (monochrome) ink else null)
        Spacer(Modifier.width(8.dp))
        Text(title, color = ink, fontSize = 13.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
        Spacer(Modifier.weight(1f))
        if (value.isNotEmpty()) {
            Text(value, color = if (enabled) CcValue else CcDisabledInk, fontSize = 10.sp, maxLines = 1)
            Spacer(Modifier.width(6.dp))
        }
        CcChevron(if (enabled) CcArrow else CcDisabledInk)
    }
}

/** 开关行：标题 13sp、可选一行 11sp 说明，右侧是 UU 的 GVSwitch（32×20dp、12dp 滑块）。 */
@Composable
private fun CcSwitchRow(
    icon: Int,
    title: String,
    desc: String = "",
    checked: Boolean,
    enabled: Boolean = true,
    monochrome: Boolean = true,
    onChange: (Boolean) -> Unit,
) {
    val ink = if (enabled) CcTitle else CcDisabledInk
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 48.dp)
            .background(if (enabled) Color.Transparent else CcRowOff)
            .clickable(
                enabled = enabled,
                interactionSource = remember { MutableInteractionSource() },
                indication = null,
            ) { onChange(!checked) }
            .padding(horizontal = 12.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        OgvIcon(icon, size = 20.dp, tint = if (monochrome) ink else null)
        Spacer(Modifier.width(8.dp))
        Column(Modifier.weight(1f)) {
            Text(title, color = ink, fontSize = 13.sp)
            if (desc.isNotEmpty()) {
                Text(desc, color = if (enabled) CcValue else CcDisabledInk, fontSize = 11.sp)
            }
        }
        Spacer(Modifier.width(8.dp))
        CcSwitch(checked, enabled)
    }
}

@Composable
private fun CcSwitch(checked: Boolean, enabled: Boolean) {
    val t by animateFloatAsState(if (checked) 1f else 0f, label = "ccSwitch")
    val track = when {
        !enabled -> CcRowOff
        checked -> CcSwitchOn
        else -> CcSwitchOff
    }
    val edge = if (enabled && checked) CcSwitchOnEdge else CcSwitchOffEdge
    Box(
        modifier = Modifier
            .size(32.dp, 20.dp)
            .background(track, RoundedCornerShape(10.dp))
            .border(1.dp, edge, RoundedCornerShape(10.dp)),
        contentAlignment = Alignment.CenterStart,
    ) {
        Box(
            Modifier
                .offset(x = (3 + 14 * t).dp)
                .size(12.dp)
                .background(if (enabled) Color.White else CcDisabledInk, CircleShape),
        )
    }
}

/** 顶部快捷格：UU 的 d2.xml，尺寸随内容（24dp 图标 + 9sp 标题），底色是 q5 四态。 */
@Composable
private fun CcQuickTile(
    label: String,
    icon: Int,
    active: Boolean = false,
    enabled: Boolean = true,
    onClick: () -> Unit,
) {
    val press = remember { MutableInteractionSource() }
    val pressed by press.collectIsPressedAsState()
    val ink = when {
        !enabled -> CcDisabledInk
        active -> Color.White
        else -> CcTitle
    }
    val bg = when {
        !enabled -> CcRowOff
        active && pressed -> CcSwitchOnEdge
        active -> CcSwitchOn
        pressed -> CcRowPress
        else -> CcRowBg
    }
    Column(
        modifier = Modifier
            .clip(RoundedCornerShape(10.dp))
            .background(bg)
            .clickable(
                enabled = enabled,
                interactionSource = press,
                indication = null,
                onClick = onClick,
            )
            .padding(horizontal = 12.dp, vertical = 8.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.Center,
    ) {
        OgvIcon(icon, size = 24.dp, tint = ink)
        Spacer(Modifier.height(3.dp))
        Text(label, color = ink, fontSize = 9.sp, maxLines = 1)
    }
}


/** UU 的 TextTabLayout（dc.xml）：48dp 高，选中文字变色并带底部指示条，不用胶囊按钮。 */
@Composable
private fun CcSegment(options: List<String>, selected: Int, onSelect: (Int) -> Unit) {
    Row(modifier = Modifier.fillMaxWidth().height(48.dp).padding(horizontal = 12.dp)) {
        options.forEachIndexed { i, label ->
            val on = i == selected
            Box(
                modifier = Modifier
                    .weight(1f)
                    .fillMaxHeight()
                    .clickable(
                        interactionSource = remember { MutableInteractionSource() },
                        indication = null,
                    ) { onSelect(i) },
                contentAlignment = Alignment.Center,
            ) {
                Text(label, color = if (on) CcSwitchOn else CcTitle, fontSize = 13.sp)
                if (on) {
                    Box(
                        Modifier.align(Alignment.BottomCenter).width(32.dp).height(2.dp).background(CcSwitchOn),
                    )
                }
            }
        }
    }
}

/**
 * 「操作」= 控制中心。结构照 UU：顶部快捷格横排 → 「操作」分区（按键映射）→ 鼠标 → 四个子页入口。
 * 没接入的能力一律置灰并写明「未接入 / 无」，不做假开关。
 */
@Composable
fun ControlCenter(
    ui: SessionUi,
    onToggleInput: () -> Unit,
    onOpenPanel: (Int) -> Unit,
    onCcPage: (Int) -> Unit,
    onTier: (Int) -> Unit,
    onSaver: (Boolean) -> Unit,
    onMouseMode: (Int) -> Unit,
    onRightClick: (Boolean) -> Unit,
    onShowPointer: (Boolean) -> Unit,
    onPip: () -> Unit,
    onAudio: (Boolean) -> Unit,
    onAudioMuted: (Boolean) -> Unit,
    onClip: (Boolean) -> Unit,
    onHideMode: (Int) -> Unit,
    onKey: (Int, Int) -> Unit,
    onVkToggle: (Boolean) -> Unit,
    onVkEdit: (Boolean) -> Unit,
    onRotate: () -> Unit,
    onFullscreen: () -> Unit,
    onShowGuide: () -> Unit,
    onRetry: () -> Unit,
    onDisconnect: () -> Unit,
) {
    val back = { onCcPage(CC_HUB) }
    when (ui.ccPage) {
        CC_DISPLAY -> CcDisplayPage(ui, onOpenPanel, onTier, onSaver, back)
        CC_SAFETY -> CcSafetyPage(ui, onToggleInput, onClip, back)
        CC_DEVICE -> CcDevicePage(ui, onOpenPanel, back)
        CC_MORE -> CcMorePage(ui, onOpenPanel, onHideMode, onShowGuide, onRetry, onDisconnect, back)
        CC_OTHER -> CcOtherPage(ui, onAudio, onAudioMuted, onHideMode, back)
        CC_WINDOWS -> CcWindowsPage(onKey)
        else -> CcHub(
            ui = ui,
            onToggleInput = onToggleInput,
            onOpenPanel = onOpenPanel,
            onCcPage = onCcPage,
            onMouseMode = onMouseMode,
            onRightClick = onRightClick,
            onShowPointer = onShowPointer,
            onPip = onPip,
            onAudio = onAudio,
            onAudioMuted = onAudioMuted,
            onKey = onKey,
            onVkToggle = onVkToggle,
            onVkEdit = onVkEdit,
            onRotate = onRotate,
            onFullscreen = onFullscreen,
            onDisconnect = onDisconnect,
        )
    }
}

@Composable
private fun CcHub(
    ui: SessionUi,
    onToggleInput: () -> Unit,
    onOpenPanel: (Int) -> Unit,
    onCcPage: (Int) -> Unit,
    onMouseMode: (Int) -> Unit,
    onRightClick: (Boolean) -> Unit,
    onShowPointer: (Boolean) -> Unit,
    onPip: () -> Unit,
    onAudio: (Boolean) -> Unit,
    onAudioMuted: (Boolean) -> Unit,
    onKey: (Int, Int) -> Unit,
    onVkToggle: (Boolean) -> Unit,
    onVkEdit: (Boolean) -> Unit,
    onRotate: () -> Unit,
    onFullscreen: () -> Unit,
    onDisconnect: () -> Unit,
) {
    val portrait = LocalConfiguration.current.orientation == Configuration.ORIENTATION_PORTRAIT
    val pointerMode = ui.mouseMode == MOUSE_TRACKPAD
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .horizontalScroll(rememberScrollState())
            .padding(horizontal = 16.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        CcQuickTile("退出", OgvIcons.icToolbarExitRemote24, onClick = onDisconnect)
        CcQuickTile("旋转", OgvIcons.icToolbarRotation, active = portrait, onClick = onRotate)
        CcQuickTile(
            "声音",
            if (ui.audioOn) OgvIcons.icToolbarAudioOn24 else OgvIcons.icToolbarAudioOff24,
            active = ui.audioOn,
        ) { onAudio(!ui.audioOn) }
        CcQuickTile("麦克风", OgvIcons.icToolbarMicrophoneDisable, enabled = false) {}
        CcQuickTile("只看", OgvIcons.icToolbarViewOnly24, active = !ui.inputOn, onClick = onToggleInput)
        CcQuickTile("小窗", OgvIcons.icToolbarFloatwindow24, onClick = onPip)
        CcQuickTile(
            "全屏",
            if (ui.fullscreen) OgvIcons.icToolbarQuitFullScreen24 else OgvIcons.icToolbarFullscreen24,
            active = ui.fullscreen,
            onClick = onFullscreen,
        )
    }

    CcSection("操作")
    CcGroup {
        CcSwitchRow(OgvIcons.icToolbarVkMode24, "启用按键映射", checked = ui.vkOn, onChange = onVkToggle)
        CcDivider()
        CcRow(
            OgvIcons.icToolbarSwitchChannel24,
            "按键映射方案",
            when {
                ui.gameKeys != null && ui.vkOn -> "游戏自动匹配 · ${ui.gameKeys.size} 个控件"
                ui.vkKeys.isEmpty() -> "选择预设或自定义"
                else -> "手动布局 · ${ui.vkKeys.size} 个控件"
            },
        ) { onOpenPanel(PANEL_VK) }
        CcDivider()
        CcRow(OgvIcons.icKeyboardEdit20, "编辑手动布局") {
            if (ui.vkKeys.isEmpty()) onOpenPanel(PANEL_VK) else onVkEdit(true)
        }
        CcDivider()
        CcRow(OgvIcons.icToolbarAdvancedOptions, "其他设置") { onCcPage(CC_OTHER) }
    }

    Spacer(Modifier.height(12.dp))
    // UU 的 dc.xml：鼠标区单独成组（8dp 圆角），模式分段 + 模式相关开关。
    CcGroup {
        CcSegment(listOf("屏幕触控", "鼠标指针"), if (pointerMode) 1 else 0) {
            onMouseMode(if (it == 1) MOUSE_TRACKPAD else MOUSE_DIRECT)
        }
        CcDivider()
        CcSwitchRow(
            OgvIcons.icToolbarMouse,
            "右键操作模式",
            "轻点和长按改用右键，不影响实体鼠标",
            checked = ui.rightClick,
            onChange = onRightClick,
        )
        CcDivider()
        CcSwitchRow(
            OgvIcons.icPointerLeftMouse,
            "显示鼠标按键",
            if (pointerMode) "左键、右键、中键与滚轮" else "仅鼠标指针模式可用",
            checked = ui.showPointerButtons && pointerMode,
            enabled = pointerMode,
            monochrome = false,
            onChange = onShowPointer,
        )
    }

    Spacer(Modifier.height(12.dp))
    CcGroup {
        CcRow(OgvIcons.icToolbarDisplay24, "显示") { onCcPage(CC_DISPLAY) }
        CcDivider()
        CcRow(OgvIcons.icToolbarSafety24, "安全") { onCcPage(CC_SAFETY) }
        CcDivider()
        CcRow(OgvIcons.icToolbarAttachment24, "外设") { onCcPage(CC_DEVICE) }
        CcDivider()
        CcRow(OgvIcons.icToolbarMore24, "更多") { onCcPage(CC_MORE) }
    }

    Spacer(Modifier.height(12.dp))
    CcGroup {
        CcRow(OgvIcons.icToolbarWindows24, "Windows 快捷操作") { onCcPage(CC_WINDOWS) }
    }
}

@Composable
private fun CcDisplayPage(ui: SessionUi, onOpenPanel: (Int) -> Unit, onTier: (Int) -> Unit, onSaver: (Boolean) -> Unit, onBack: () -> Unit) {
    CcSection("帧率与画面")
    CcGroup {
        CcRow(OgvIcons.icToolbarDisplay24, "预设画质", if (ui.saver) "极致省流" else ui.adaptiveTier?.let { "智能降档 · " + tierLabel(it) } ?: tierLabel(ui.tier)) { onOpenPanel(PANEL_DISPLAY) }
        CcDivider()
        CcSwitchRow(
            OgvIcons.icToolbarDisplay24,
            "超清画质",
            if (ui.tier >= 2 && !ui.saver) {
                if (ui.qualityNote.isNotEmpty()) "主机反馈 · " + ui.qualityNote else "等待被控端确认"
            } else {
                "144 帧 · 45 Mbps，需要被控端支持"
            },
            checked = ui.tier >= 2 && !ui.saver, enabled = ui.supportsQuality,
        ) { on -> onTier(if (on) 2 else 1) }
        CcDivider()
        CcRow(OgvIcons.icToolbarAdvancedOptions, "自定义码率", if (ui.saver) "省流中" else if (ui.bitrate > 0) ui.bitrate.toString() + " Mbps" else "跟随档位") { onOpenPanel(PANEL_DISPLAY) }
        CcDivider()
        CcSwitchRow(OgvIcons.icToolbarMobileData, "极致省流",
            if (ui.demo) "本机演示无网络流量" else if (!ui.supportsQuality) "等待主机支持" else "请求 1 Mbps · 15 FPS，关闭恢复原设置",
            checked = ui.saver && ui.supportsQuality, enabled = ui.supportsQuality, onChange = onSaver)
        CcDivider()
        CcRow(
            OgvIcons.icStatInfoSwitch24,
            "画面信息",
            if (ui.videoW > 0) ui.videoW.toString() + "×" + ui.videoH else "等待画面",
        ) { onOpenPanel(PANEL_INFO) }
    }
    CcSection("多显示屏管理")
    CcGroup {
        CcRow(
            OgvIcons.icToolbarSwitchChannel24,
            "显示屏",
            (if (ui.displays.isEmpty()) 1 else ui.displays.size).toString() + " 台 · " +
                (ui.displays.getOrNull(ui.activeDisplay)?.label ?: "正在连接"),
        ) { onOpenPanel(PANEL_SCREENS) }
    }
    CcSection("被控端防窥模式")
    CcGroup {
        CcRow(OgvIcons.icToolbarPrivacyScreen24, "被控端防窥", "未设置") { onOpenPanel(PANEL_PRIVACY) }
    }
}

@Composable
private fun CcSafetyPage(
    ui: SessionUi,
    onToggleInput: () -> Unit,
    onClip: (Boolean) -> Unit,
    onBack: () -> Unit,
) {
    CcSection("远程操作")
    CcGroup {
        CcSwitchRow(
            OgvIcons.icToolbarLock24,
            "远程操作",
            if (ui.inputOn) "已授权，可随时锁定" else "只有画面呈现后才允许操作",
            checked = ui.inputOn,
        ) { onToggleInput() }
    }
    CcSection("剪贴板")
    CcGroup {
        CcSwitchRow(
            OgvIcons.icRemoteSyncClipboard,
            "同步剪贴板",
            ui.clipNote.ifEmpty { "当前会话不可用" },
            checked = ui.clipOn,
            enabled = ui.clipCanChange,
            onChange = onClip,
        )
    }
    CcSection("被控端安全")
    CcGroup {
        CcRow(OgvIcons.icFingerprint24, "指纹验证", "未接入", enabled = false) {}
        CcDivider()
        CcRow(OgvIcons.icToolbarLockDesktop24, "远程结束后，被控端锁屏", "未接入", enabled = false) {}
        CcDivider()
        CcRow(OgvIcons.icToolbarAutoUnlock24, "自动解锁被控端", "未接入", enabled = false) {}
        CcDivider()
        CcRow(OgvIcons.icToolbarNetwork24, "使用安全中转连接", "未接入", enabled = false) {}
    }
}

@Composable
private fun CcDevicePage(ui: SessionUi, onOpenPanel: (Int) -> Unit, onBack: () -> Unit) {
    CcGroup {
        CcRow(OgvIcons.icToolbarGamepad, "手柄", "无", enabled = false) {}
        CcDivider()
        CcRow(OgvIcons.icDeviceKeyboard, "键盘", "点击输入") { onOpenPanel(PANEL_KEYBOARD) }
        CcDivider()
        CcRow(
            OgvIcons.icDeviceMouse,
            "鼠标",
            if (ui.mouseMode == MOUSE_TRACKPAD) "鼠标指针" else "屏幕触控",
        ) { onOpenPanel(PANEL_POINTER) }
        CcDivider()
        CcRow(OgvIcons.icToolbarMicrophoneEnable, "麦克风", "无", enabled = false) {}
        CcDivider()
        CcRow(OgvIcons.icToolbarAttachment24, "云硬盘", "未接入", enabled = false) {}
    }
}

@Composable
private fun CcMorePage(
    ui: SessionUi,
    onOpenPanel: (Int) -> Unit,
    onHideMode: (Int) -> Unit,
    onShowGuide: () -> Unit,
    onRetry: () -> Unit,
    onDisconnect: () -> Unit,
    onBack: () -> Unit,
) {
    CcGroup {
        CcRow(OgvIcons.icToolFileTransfer, "文件传输", "未接入") { onOpenPanel(PANEL_FILE) }
        CcDivider()
        CcRow(OgvIcons.icToolbarAnnotation24, "批注", "本机画笔") { onOpenPanel(PANEL_ANNOTATE) }
        CcDivider()
        CcRow(OgvIcons.icToolbarNetwork24, "网络状态",
            if (ui.demo) "本机演示" else ui.sample?.rate ?: "采样中") { onOpenPanel(PANEL_INFO) }
        CcDivider()
        CcRow(OgvIcons.icToolbarGestureGuide, "操控指南") { onShowGuide() }
    }
    CcSection("高级选项")
    CcGroup {
        CcRow(OgvIcons.icToolbarMouse, "指针与鼠标", if (ui.mouseMode == MOUSE_TRACKPAD) "触摸板" else "屏幕触控") { onOpenPanel(PANEL_POINTER) }
        CcDivider()
        CcRow(OgvIcons.icToolbarMouse, "仿真鼠标", "未接入", enabled = false) {}
        CcDivider()
        CcRow(OgvIcons.icToolbarNetwork24, "安全中转", "未接入", enabled = false) {}
    }
    CcSection("连接")
    CcGroup {
        CcRow(
            OgvIcons.icToolbarHideToolbar24,
            "自动隐藏工具栏",
            AUTO_HIDE_LABELS[ui.hideMode.coerceIn(0, AUTO_HIDE_LABELS.lastIndex)],
        ) { onHideMode((ui.hideMode + 1) % AUTO_HIDE_LABELS.size) }
        CcDivider()
        CcRow(OgvIcons.icToolbarSwitchChannel24, if (ui.directory) "返回我的设备" else "重新连接") { onRetry() }
        CcDivider()
        CcRow(OgvIcons.icToolbarExitRemote24, "断开连接") { onDisconnect() }
    }
}

@Composable
private fun CcOtherPage(
    ui: SessionUi,
    onAudio: (Boolean) -> Unit,
    onAudioMuted: (Boolean) -> Unit,
    onHideMode: (Int) -> Unit,
    onBack: () -> Unit,
) {
    CcSection("声音")
    CcGroup {
        CcSwitchRow(
            OgvIcons.icToolbarAudioOn24,
            "声音",
            if (ui.audioOn) ui.audioNote else "被控端声音",
            checked = ui.audioOn,
            onChange = onAudio,
        )
        CcDivider()
        CcSwitchRow(OgvIcons.icRemoteMute, "静音", checked = ui.audioMuted, enabled = ui.audioOn, onChange = onAudioMuted)
    }
    CcSection("工具栏")
    CcGroup {
        CcRow(
            OgvIcons.icToolbarHideToolbar24,
            "自动隐藏工具栏",
            AUTO_HIDE_LABELS[ui.hideMode.coerceIn(0, AUTO_HIDE_LABELS.lastIndex)],
        ) { onHideMode((ui.hideMode + 1) % AUTO_HIDE_LABELS.size) }
        CcDivider()
        CcRow(OgvIcons.icToolbarDisplay24, "刘海与挖孔避让", if (ui.avoidCutout) "已开启" else "已关闭", enabled = false) {}
        CcDivider()
        CcRow(OgvIcons.icToolbarDuration, "后台挂机", "未接入", enabled = false) {}
        CcDivider()
        CcRow(OgvIcons.icToolbarTimedShutdown, "定时关机", "未启用", enabled = false) {}
    }
}

/** UU 的 windowsShortcut：聚合页只留一行入口，网格放在子页里。 */
@Composable
private fun CcWindowsPage(onKey: (Int, Int) -> Unit) {
    Box(Modifier.padding(horizontal = 16.dp, vertical = 12.dp)) { ActionGrid(QUICK, onKey) }
}
