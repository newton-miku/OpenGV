package com.opengv.controller.session

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.opengv.controller.ui.OgvIcon
import com.opengv.controller.ui.OgvIcons

internal val UuToolbarColor = Color(0xB2000000)
private val UuToolbarInk = Color(0xB3FFFFFF)
private val UuToolbarOff = Color(0x40FFFFFF)

/**
 * UU screen_toolbar：60dp 厚，条目沿主轴等分。
 * 条目与顺序照 UU：操作 / 显示桌面 / 展示所有窗口 / 键盘 / 批注 / 小窗。
 */
@Composable
fun UuScreenToolbar(
    landscape: Boolean,
    controlOpen: Boolean,
    keyboardOpen: Boolean,
    annotateOpen: Boolean,
    inputOn: Boolean,
    onOperations: () -> Unit,
    onShowDesktop: () -> Unit,
    onShowWindows: () -> Unit,
    onKeyboard: () -> Unit,
    onAnnotate: () -> Unit,
    onPip: () -> Unit,
) {
    if (landscape) {
        Column(
            modifier = Modifier.width(60.dp).fillMaxHeight().background(UuToolbarColor),
            verticalArrangement = Arrangement.Center,
        ) {
            UuToolbarCell(OgvIcons.icToolbarControlCenter24, "操作", controlOpen, true, onOperations)
            UuToolbarCell(OgvIcons.icToolbarDesktop24, "显示\n桌面", false, inputOn, onShowDesktop)
            UuToolbarCell(OgvIcons.icToolbarWindows24, "展示所有\n窗口", false, inputOn, onShowWindows)
            UuToolbarCell(OgvIcons.icToolbarKeyboard24, "键盘", keyboardOpen, true, onKeyboard)
            UuToolbarCell(OgvIcons.icToolbarAnnotation24, "批注", annotateOpen, true, onAnnotate)
            UuToolbarCell(OgvIcons.icToolbarFloatwindow24, "小窗", false, true, onPip)
        }
    } else {
        Row(
            modifier = Modifier.fillMaxWidth().height(60.dp).background(UuToolbarColor),
            horizontalArrangement = Arrangement.SpaceEvenly,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            UuToolbarCell(OgvIcons.icToolbarControlCenter24, "操作", controlOpen, true, onOperations)
            UuToolbarCell(OgvIcons.icToolbarDesktop24, "显示桌面", false, inputOn, onShowDesktop)
            UuToolbarCell(OgvIcons.icToolbarWindows24, "展示所有窗口", false, inputOn, onShowWindows)
            UuToolbarCell(OgvIcons.icToolbarKeyboard24, "键盘", keyboardOpen, true, onKeyboard)
            UuToolbarCell(OgvIcons.icToolbarAnnotation24, "批注", annotateOpen, true, onAnnotate)
            UuToolbarCell(OgvIcons.icToolbarFloatwindow24, "小窗", false, true, onPip)
        }
    }
}

@Composable
private fun UuToolbarCell(
    icon: Int,
    label: String,
    selected: Boolean,
    enabled: Boolean,
    onClick: () -> Unit,
) {
    val ink = when {
        !enabled -> UuToolbarOff
        selected -> Color.White
        else -> UuToolbarInk
    }
    Column(
        modifier = Modifier
            .clickable(
                enabled = enabled,
                interactionSource = remember { MutableInteractionSource() },
                indication = null,
                onClick = onClick,
            )
            .padding(horizontal = 4.dp, vertical = 7.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        OgvIcon(icon, size = 24.dp, tint = ink)
        Text(
            label,
            color = ink,
            fontSize = 9.sp,
            lineHeight = 11.sp,
            maxLines = 2,
            textAlign = TextAlign.Center,
            modifier = Modifier.padding(top = 3.dp),
        )
    }
}
