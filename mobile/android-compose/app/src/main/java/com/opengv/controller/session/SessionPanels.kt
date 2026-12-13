package com.opengv.controller.session

import com.opengv.desktop.bridge.Mods
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Switch
import androidx.compose.material3.SwitchDefaults
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.opengv.controller.ui.Brand
import com.opengv.controller.ui.OverlayDim
import com.opengv.controller.ui.OverlayInk
import com.opengv.controller.ui.Scrim
import com.opengv.controller.ui.ScrimSoft
import com.opengv.controller.ui.OgvIcon
import com.opengv.controller.ui.OgvIcons

/** 会话页当前展开的面板；横屏下从右侧滑出，遮盖画面但不影响顶层工具栏。 */
const val PANEL_NONE = 0
const val PANEL_CONTROL = 1
const val PANEL_KEYBOARD = 2
const val PANEL_DISPLAY = 3
const val PANEL_INFO = 4
const val PANEL_POINTER = 5
const val PANEL_ANNOTATE = 6
const val PANEL_FILE = 7
const val PANEL_PRIVACY = 8
const val PANEL_SCREENS = 10
const val PANEL_VK = 11

/** 0 = 手指直接当鼠标指针，1 = 触摸板式相对移动。 */
const val MOUSE_DIRECT = 0
const val MOUSE_TRACKPAD = 1

typealias ColumnScopeAlias = androidx.compose.foundation.layout.ColumnScope

/** 面板内的任何触摸（滚动、点击）都算一次操作，用来续上自动隐藏的计时。 */
internal fun Modifier.onTouchActivity(onActivity: () -> Unit): Modifier = this.pointerInput(onActivity) {
    awaitPointerEventScope {
        while (true) {
            awaitPointerEvent()
            onActivity()
        }
    }
}

internal val PanelBg = Color(0xF2121316)
internal val TileBg = Color(0x14FFFFFF)
internal val TileEdge = Color(0x1FFFFFFF)
internal val PanelScrim = Color(0xB3101114)
internal val GuideScrim = Color(0xD0101114)

/** 「自动隐藏工具栏」三档；设置页与控制中心共用同一份文案。 */
internal val AUTO_HIDE_LABELS = listOf("按键映射启用时隐藏", "全局隐藏", "不隐藏")

/** 侧边面板：遮罩吞掉本该落到桌面的触摸，面板自身可滚动。 */
@Composable
fun PanelSheet(
    onDismiss: () -> Unit,
    onActivity: () -> Unit = {},
    content: @Composable ColumnScopeAlias.() -> Unit,
) {
    BoxWithConstraints(
        modifier = Modifier
            .fillMaxSize()
            .background(PanelScrim)
            .clickable(
                interactionSource = remember { MutableInteractionSource() },
                indication = null,
                onClick = onDismiss,
            ),
    ) {
        // Phones get 42% of the width, tablets stop growing at 520dp.
        val sheetWidth = (maxWidth * 0.42f).coerceIn(340.dp, 520.dp)
        Column(
            modifier = Modifier
                .align(Alignment.CenterEnd)
                .fillMaxHeight()
                .width(sheetWidth)
                .clickable(
                    interactionSource = remember { MutableInteractionSource() },
                    indication = null,
                ) {}
                .onTouchActivity(onActivity)
                .background(PanelBg, RoundedCornerShape(topStart = 20.dp, bottomStart = 20.dp))
                .verticalScroll(rememberScrollState())
                .padding(start = 20.dp, end = 20.dp, top = 14.dp, bottom = 24.dp),
            content = content,
        )
    }
}

@Composable
fun SheetHeader(title: String, onClose: () -> Unit) {
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
        Text(title, color = OverlayInk, fontSize = 16.sp, fontWeight = FontWeight.SemiBold)
        Spacer(Modifier.weight(1f))
        Box(
            modifier = Modifier
                .size(30.dp)
                .background(ScrimSoft, CircleShape)
                .clickable(
                    interactionSource = remember { MutableInteractionSource() },
                    indication = null,
                    onClick = onClose,
                ),
            contentAlignment = Alignment.Center,
        ) {
            Text("×", color = OverlayInk, fontSize = 18.sp)
        }
    }
}

@Composable
fun SheetLabel(text: String) {
    Text(
        text,
        color = OverlayDim,
        fontSize = 11.sp,
        modifier = Modifier.padding(top = 16.dp, bottom = 8.dp),
    )
}

/** 面板里的一枚按钮格。 */
@Composable
fun QuickTile(label: String, modifier: Modifier = Modifier, onClick: () -> Unit) {
    Box(
        modifier = modifier
            .height(56.dp)
            .background(TileBg, RoundedCornerShape(12.dp))
            .clickable(
                interactionSource = remember { MutableInteractionSource() },
                indication = null,
                onClick = onClick,
            ),
        contentAlignment = Alignment.Center,
    ) {
        Text(label, color = OverlayInk, fontSize = 13.sp, textAlign = TextAlign.Center)
    }
}

@Composable
fun ToggleRow(title: String, desc: String, checked: Boolean, onChange: (Boolean) -> Unit) {
    Row(Modifier.fillMaxWidth().padding(vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f)) {
            Text(title, color = OverlayInk, fontSize = 14.sp)
            Spacer(Modifier.height(2.dp))
            Text(desc, color = OverlayDim, fontSize = 11.sp, lineHeight = 15.sp)
        }
        Switch(
            checked = checked,
            onCheckedChange = onChange,
            colors = SwitchDefaults.colors(checkedTrackColor = Brand),
        )
    }
}

@Composable
fun FactRow(key: String, value: String) {
    Row(Modifier.fillMaxWidth().padding(vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
        Text(key, color = OverlayDim, fontSize = 12.sp)
        Spacer(Modifier.weight(1f))
        Text(value, color = OverlayInk, fontSize = 13.sp)
    }
}

/** 一组快捷操作的格子，三列。 */
internal data class QuickAction(val label: String, val vk: Int, val mods: Int)

internal val QUICK = listOf(
    QuickAction("显示桌面", 0x44, Mods.WIN),
    QuickAction("开始菜单", 0x5B, 0),
    QuickAction("切换应用", 0x09, Mods.ALT),
    QuickAction("任务管理器", 0x1B, Mods.CTRL or Mods.SHIFT),
    QuickAction("关闭窗口", 0x73, Mods.ALT),
    QuickAction("运行", 0x52, Mods.WIN),
)

@Composable
internal fun ActionGrid(actions: List<QuickAction>, onKey: (Int, Int) -> Unit) {
    // 必须是 Column：直接向 Box 发射多行会把各行叠在同一位置（Windows 快捷操作页曾因此重叠）。
    Column(Modifier.fillMaxWidth()) {
        actions.chunked(3).forEach { row ->
            Row(Modifier.fillMaxWidth().padding(bottom = 8.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                row.forEach { a -> QuickTile(a.label, Modifier.weight(1f)) { onKey(a.vk, a.mods) } }
                repeat(3 - row.size) { Spacer(Modifier.weight(1f)) }
            }
        }
    }
}

/** 三页手势说明（对齐 UU GestureGuideFirst/Second/Third）：整屏遮罩，页1 三列插图，页2 左侧三色条，页3 右侧蓝色块。 */
@Composable
fun GestureGuide(page: Int, mouseMode: Int, onNext: () -> Unit, onDismiss: () -> Unit) {
    Box(
        modifier = Modifier
            .fillMaxSize()
            .background(Color(0xCC000000))
            .clickable(
                interactionSource = remember { MutableInteractionSource() },
                indication = null,
                onClick = onDismiss,
            ),
    ) {
        if (page == 1) {
            Column(modifier = Modifier.align(Alignment.CenterStart).width(72.dp).fillMaxHeight()) {
                Box(Modifier.fillMaxWidth().weight(1f).background(Color(0x4D0A80FF)))
                Box(Modifier.fillMaxWidth().weight(1f).background(Color(0x4D21A364)))
                Box(Modifier.fillMaxWidth().weight(1f).background(Color(0x4DFD8A00)))
            }
        }
        if (page == 2) {
            Box(
                modifier = Modifier
                    .align(Alignment.CenterEnd)
                    .fillMaxHeight()
                    .fillMaxWidth(0.25f)
                    .background(Color(0x4D0A80FF)),
            )
        }
        Column(
            modifier = Modifier.align(Alignment.Center).width(560.dp).padding(24.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            when (page) {
                0 -> {
                    Text(
                        "鼠标模式手势操作",
                        color = Color.White,
                        fontSize = 18.sp,
                        fontWeight = FontWeight.Bold,
                    )
                    Spacer(Modifier.height(28.dp))
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceEvenly,
                    ) {
                        GuideFigure(OgvIcons.gestureDragMouse, "按下拖动")
                        GuideFigure(OgvIcons.gestureScale, "双指放大")
                        GuideFigure(OgvIcons.gestureScrollRoller, "双指滚动")
                    }
                }
                1 -> {
                    GuideItem(OgvIcons.icPointerRightMouse, "右键操作模式", "开启期间，左键操作替换为右键", false)
                    GuideItem(OgvIcons.icToolbarMore24, "快捷操作键-2", "敬请期待", true)
                    GuideItem(OgvIcons.icToolbarMore24, "快捷操作键-3", "敬请期待", true)
                }
                else -> {
                    GuideItem(
                        OgvIcons.icToolbarVkMode24,
                        "控制中心中开启按键映射",
                        "300+ 专为游戏/软件定制的操作方案，实现手游操作体验",
                        false,
                    )
                }
            }
            Spacer(Modifier.height(32.dp))
            Box(
                modifier = Modifier
                    .width(240.dp)
                    .height(44.dp)
                    .background(Brand, RoundedCornerShape(22.dp))
                    .clickable(
                        interactionSource = remember { MutableInteractionSource() },
                        indication = null,
                        onClick = onNext,
                    ),
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    when (page) {
                        0 -> "下一步 (1/3)"
                        1 -> "下一步 (2/3)"
                        else -> "知道了 (3/3)"
                    },
                    color = Color.White,
                    fontSize = 14.sp,
                    fontWeight = FontWeight.SemiBold,
                )
            }
        }
    }
}

@Composable
private fun GuideFigure(resId: Int, label: String) {
    Column(horizontalAlignment = Alignment.CenterHorizontally) {
        OgvIcon(resId, size = 120.dp, tint = null)
        Spacer(Modifier.height(10.dp))
        Text(label, color = Color.White, fontSize = 14.sp)
    }
}

@Composable
private fun GuideItem(icon: Int, title: String, desc: String, dim: Boolean) {
    Row(
        modifier = Modifier.fillMaxWidth().padding(vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        OgvIcon(icon, size = 32.dp, tint = null, alpha = if (dim) 0.4f else 1f)
        Spacer(Modifier.width(14.dp))
        Column(Modifier.weight(1f)) {
            Text(title, color = if (dim) Color(0x99FFFFFF) else Color.White, fontSize = 15.sp)
            Text(desc, color = if (dim) Color(0x66FFFFFF) else Color(0xB3FFFFFF), fontSize = 12.sp)
        }
    }
}
