package com.opengv.controller.session

import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.requiredHeight
import androidx.compose.foundation.layout.requiredWidth
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.opengv.controller.ui.OgvIcon
import com.opengv.controller.ui.OgvIcons

/**
 * 面板与按键配色。
 *
 * UU 的按键组件 ie.c.b 没有反编译出来（"Method dump skipped"），按键底色 / 字色 / 字号 / 圆角都取不到精确值，
 * 这里用 _uu-decode/jadx/resources/res/values/colors.xml 里的同色系近似：
 * 面板 = bg3_alpha_90 #E6242429，按键 = black_bg_400 / black_bg_300，按下 = bg_press_1，
 * 禁用 = bg_disable_1，选中 = brand6。
 */
internal object UuKeyColors {
    val Panel = Color(0xE6242429)
    val Normal = Color(0xFF36363D)
    val Functional = Color(0xFF2D2D33)
    val Pressed = Color(0xFF515461)
    val Disabled = Color(0xFF33353D)
    val Active = Color(0xFF3A7BFC)
    val Label = Color(0xFFFFFFFF)
    val LabelDim = Color(0x40FFFFFF)
}

/** 按键圆角 / 字号：UU 原始值未知，按手机键盘的常规比例取。 */
private val UuKeyRadius = 6.dp
private val UuKeyFontSize = 15.sp
private val UuFuncFontSize = 12.sp

/** 上滑锁定阈值：UU 的「上滑锁定」气泡在手指上滑 48dp 之后出现。 */
private val UuLockSwipe = 48.dp

/** UU 用位图图标的键（composeRes/kmp-keyboard/drawable）：收起 / 更多 / 退格 / 回车 / 方向键。 */
private fun keyIconRes(code: Int): Int? = when (code) {
    UuVk.HIDE -> OgvIcons.icKeyboardCollapse20
    UuVk.MORE -> OgvIcons.icKeyboardMore20
    UuVk.BACKSPACE -> OgvIcons.icKeyDel
    UuVk.ENTER, UuVk.NUMPAD_ENTER -> OgvIcons.icKeyEnter
    19 -> OgvIcons.icKeyTop
    20 -> OgvIcons.icKeyBottom
    21 -> OgvIcons.icKeyLeft
    22 -> OgvIcons.icKeyRight
    else -> null
}

/**
 * UU 键盘渲染器：按 [UuStandard] 的权重把一行铺满可用宽度，
 * 键高 = 41.2 * scale，行间上间距 = 8 * scale，面板顶部留 8 * scale。
 * 高度由内容决定（自适应），宿主不用给它固定高度。
 *
 * 按键事件按 UU 拆成按下 / 抬起：[onKeyDown] 在手指落下时发，[onKeyUp] 在抬起时发，
 * 第二个参数是「是否上滑超过 48dp」，取消时为 null（只有修饰键用它决定锁定）。
 */
@Composable
internal fun UuKeyboardView(
    layout: UuLayout,
    shiftOn: Boolean,
    capsOn: Boolean,
    activeMods: Set<Int>,
    onKeyDown: (UuKey) -> Unit,
    onKeyUp: (UuKey, Boolean?) -> Unit,
) {
    BoxWithConstraints(modifier = Modifier.fillMaxWidth()) {
        // 横屏时可用宽度远大于设计宽 363dp，只按宽度放大会把键盘顶满整屏；
        // 因此同时按屏幕高度封顶：键盘区不超过屏高的 60%，再扣掉 48dp 输入区。
        val screenH = LocalConfiguration.current.screenHeightDp
        val heightCap = (screenH * 0.6f - 48f) / layout.designHeight()
        val scale = minOf(maxWidth.value / layout.designWidth(), heightCap).coerceIn(0.7f, 1.3f)
        val keyH = (UuStandard.KEY_HEIGHT * scale).dp
        val topU = (UuStandard.TOP_MARGIN * scale).dp
        val side = layout.side
        Column(modifier = Modifier.fillMaxWidth()) {
            Spacer(modifier = Modifier.height(topU))
            if (side == null) {
                layout.rows.forEach { row ->
                    UuRowView(row, keyH, topU, shiftOn, capsOn, activeMods, onKeyDown, onKeyUp)
                }
            } else {
                layout.rows.take(side.fromRow).forEach { row ->
                    UuRowView(row, keyH, topU, shiftOn, capsOn, activeMods, onKeyDown, onKeyUp)
                }
                Row(modifier = Modifier.fillMaxWidth()) {
                    Column(modifier = Modifier.weight(side.modelWeight)) {
                        layout.rows.drop(side.fromRow).forEach { row ->
                            UuRowView(row, keyH, topU, shiftOn, capsOn, activeMods, onKeyDown, onKeyUp)
                        }
                    }
                    Spacer(modifier = Modifier.width((side.gapWeight * scale).dp))
                    UuSideView(side, layout, scale, keyH, topU, shiftOn, capsOn, activeMods, onKeyDown, onKeyUp)
                }
            }
        }
    }
}

@Composable
private fun UuRowView(
    row: UuRow,
    keyH: Dp,
    topU: Dp,
    shiftOn: Boolean,
    capsOn: Boolean,
    activeMods: Set<Int>,
    onKeyDown: (UuKey) -> Unit,
    onKeyUp: (UuKey, Boolean?) -> Unit,
) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(top = topU * row.topMargin)
            .height(keyH * row.height),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        row.keys.forEach { key ->
            if (key.startMargin > 0f) Spacer(modifier = Modifier.weight(key.startMargin))
            UuKeyBox(
                key = key,
                label = key.displayLabel(shiftOn),
                active = key.code in activeMods || (key.code == UuVk.CAPS && capsOn),
                onDown = { onKeyDown(key) },
                onUp = { swiped -> onKeyUp(key, swiped) },
                modifier = Modifier.weight(UuStandard.WIDTH_RATIO * key.width).fillMaxHeight(),
            )
            if (key.endMargin > 0f) Spacer(modifier = Modifier.weight(key.endMargin))
        }
    }
}

@Composable
private fun UuSideView(
    side: UuSideColumn,
    layout: UuLayout,
    scale: Float,
    keyH: Dp,
    topU: Dp,
    shiftOn: Boolean,
    capsOn: Boolean,
    activeMods: Set<Int>,
    onKeyDown: (UuKey) -> Unit,
    onKeyUp: (UuKey, Boolean?) -> Unit,
) {
    val rows = layout.rows
    val first = rows[side.fromRow]
    var span = first.height * keyH.value
    for (i in side.fromRow + 1 until rows.size) {
        span += rows[i].topMargin * topU.value + rows[i].height * keyH.value
    }
    Column(
        modifier = Modifier
            .width((side.widthWeight * scale).dp)
            .padding(top = topU * first.topMargin)
            .height(span.dp),
    ) {
        side.items.forEach { item ->
            if (item.isGap) {
                Spacer(modifier = Modifier.weight(item.weight))
            } else {
                val key = UuKey(code = item.code, label = item.label)
                UuKeyBox(
                    key = key,
                    label = key.displayLabel(shiftOn),
                    active = key.code in activeMods || (key.code == UuVk.CAPS && capsOn),
                    onDown = { onKeyDown(key) },
                    onUp = { swiped -> onKeyUp(key, swiped) },
                    modifier = Modifier.weight(item.weight).fillMaxWidth(),
                )
            }
        }
    }
}

@Composable
private fun UuKeyBox(
    key: UuKey,
    label: String,
    active: Boolean,
    onDown: () -> Unit,
    onUp: (Boolean?) -> Unit,
    modifier: Modifier = Modifier,
) {
    val enabled = key.style != UuKeyStyle.DISABLED && key.code != 0
    val isModifier = UuVk.isModifier(key.code)
    var pressed by remember { mutableStateOf(false) }
    var bubble by remember { mutableStateOf(false) }
    val threshold = with(LocalDensity.current) { UuLockSwipe.toPx() }
    val background = when {
        !enabled -> UuKeyColors.Disabled
        pressed -> UuKeyColors.Pressed
        active -> UuKeyColors.Active
        key.style == UuKeyStyle.FUNCTIONAL -> UuKeyColors.Functional
        else -> UuKeyColors.Normal
    }
    Box(modifier = modifier, contentAlignment = Alignment.Center) {
        Box(
            modifier = Modifier
                .fillMaxSize()
                .clip(RoundedCornerShape(UuKeyRadius))
                .background(background)
                .pointerInput(key, enabled, threshold) {
                    if (!enabled) return@pointerInput
                    awaitEachGesture {
                        val down = awaitFirstDown(requireUnconsumed = false)
                        down.consume()
                        pressed = true
                        var result: Boolean? = null
                        try {
                            onDown()
                            while (true) {
                                val change = awaitPointerEvent().changes.firstOrNull { it.id == down.id } ?: break
                                if (change.isConsumed) break
                                bubble = isModifier && down.position.y - change.position.y >= threshold
                                change.consume()
                                if (!change.pressed) {
                                    result = bubble
                                    break
                                }
                            }
                        } finally {
                            pressed = false
                            bubble = false
                            onUp(result)
                        }
                    }
                },
            contentAlignment = Alignment.Center,
        ) {
            val icon = keyIconRes(key.code)
            if (icon != null) {
                OgvIcon(icon, size = 20.dp, tint = if (enabled) UuKeyColors.Label else UuKeyColors.LabelDim)
            } else {
                Text(
                    text = label,
                    color = if (enabled) UuKeyColors.Label else UuKeyColors.LabelDim,
                    fontSize = if (key.style == UuKeyStyle.FUNCTIONAL) UuFuncFontSize else UuKeyFontSize,
                    fontWeight = FontWeight.Medium,
                    maxLines = 1,
                    textAlign = TextAlign.Center,
                )
            }
        }
        if (bubble) {
            // UU 的上滑锁定气泡：外框 104dp 宽，标题条 52dp「上滑锁定」16sp，内容 13sp。
            Column(
                modifier = Modifier
                    .align(Alignment.TopCenter)
                    .offset(y = -92.dp)
                    .requiredWidth(104.dp)
                    .requiredHeight(80.dp)
                    .clip(RoundedCornerShape(8.dp))
                    .background(Color(0xF2121316)),
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                Box(modifier = Modifier.fillMaxWidth().height(52.dp), contentAlignment = Alignment.Center) {
                    Text("上滑锁定", color = Color.White, fontSize = 16.sp)
                }
                Box(modifier = Modifier.fillMaxWidth().height(28.dp), contentAlignment = Alignment.Center) {
                    Text(label, color = Color(0xB3FFFFFF), fontSize = 13.sp, maxLines = 1)
                }
            }
        }
    }
}
