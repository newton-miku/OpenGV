package com.opengv.controller.session

import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectDragGestures
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.dp
import com.opengv.controller.ui.OgvIcon
import com.opengv.controller.ui.OgvIcons
import kotlin.math.abs

/**
 * UU 的「显示鼠标按键」浮层（res/layout/dk.xml）：
 * 左键 + 右键在底部居中，间距 20dp、距底 80dp；
 * 滚轮在右下 24×100dp（距底 200dp、距右 20dp），中键在滚轮左侧 10dp 且上下对齐。
 * 按键按下发 down、松开发 up，因此可以按住拖拽；滚轮上下拖动每 14dp 发一格。
 */
@Composable
fun UuPointerButtons(
    onButton: (Int, Boolean) -> Unit,
    onWheel: (Int) -> Unit,
    modifier: Modifier = Modifier,
) {
    val stepPx = with(LocalDensity.current) { 14.dp.toPx() }
    Box(modifier.fillMaxSize()) {
        Row(
            modifier = Modifier.align(Alignment.BottomCenter).padding(bottom = 80.dp),
            horizontalArrangement = Arrangement.spacedBy(20.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            UuPointerButton(OgvIcons.icPointerLeftMouse, OgvIcons.icPointerLeftSelected, 1, onButton)
            UuPointerButton(OgvIcons.icPointerRightMouse, OgvIcons.icPointerRightSelected, 2, onButton)
        }
        Row(
            modifier = Modifier.align(Alignment.BottomEnd).padding(end = 20.dp, bottom = 200.dp),
            horizontalArrangement = Arrangement.spacedBy(10.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            // OpenGV uses 1=left, 2=right, 3=middle, not Android button masks.
            UuPointerButton(OgvIcons.icPointerMiddleMouse, OgvIcons.icPointerMiddleSelected, 3, onButton)
            UuPointerRoller(onWheel, stepPx)
        }
    }
}

@Composable
private fun UuPointerButton(normal: Int, selected: Int, button: Int, onButton: (Int, Boolean) -> Unit) {
    var pressed by remember { mutableStateOf(false) }
    OgvIcon(
        id = if (pressed) selected else normal,
        size = 44.dp,
        tint = null,
        modifier = Modifier.pointerInput(button) {
            detectTapGestures(
                onPress = {
                    pressed = true
                    onButton(button, true)
                    try {
                        awaitRelease()
                    } finally {
                        pressed = false
                        onButton(button, false)
                    }
                },
            )
        },
    )
}

@Composable
private fun UuPointerRoller(onWheel: (Int) -> Unit, stepPx: Float) {
    var active by remember { mutableStateOf(false) }
    var accum by remember { mutableFloatStateOf(0f) }
    Box(
        modifier = Modifier
            .width(24.dp)
            .height(100.dp)
            .background(Color(0x66000000), RoundedCornerShape(12.dp))
            .pointerInput(Unit) {
                detectDragGestures(
                    onDragStart = { active = true; accum = 0f },
                    onDragEnd = { active = false },
                    onDragCancel = { active = false },
                    onDrag = { change, drag ->
                        change.consume()
                        accum += drag.y
                        while (abs(accum) >= stepPx) {
                            // 与双指滑动一致：向下拖 = 滚轮向下一格。
                            onWheel(if (accum > 0) -1 else 1)
                            accum -= if (accum > 0) stepPx else -stepPx
                        }
                    },
                )
            },
        contentAlignment = Alignment.Center,
    ) {
        OgvIcon(
            id = if (active) OgvIcons.icPointerRollerSelected else OgvIcons.icPointerRoller,
            size = 22.dp,
            tint = null,
        )
    }
}
