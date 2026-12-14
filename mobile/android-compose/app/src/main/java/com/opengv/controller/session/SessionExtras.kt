package com.opengv.controller.session

import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.ui.unit.dp

/** 「指针设置」：直接/触摸板、右键模式、指针灵敏度。 */
@Composable
fun PointerPanel(
    gameMouse: Boolean,
    onGameMouse: (Boolean) -> Unit,
    mouseMode: Int,
    rightClick: Boolean,
    onMouseMode: (Int) -> Unit,
    onRightClick: (Boolean) -> Unit,
    onClose: () -> Unit,
) {
    SheetHeader("指针与鼠标", onClose)
    SheetLabel("指针模式")
    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        ChoicePill("屏幕触控", mouseMode == MOUSE_DIRECT, Modifier.weight(1f)) { onMouseMode(MOUSE_DIRECT) }
        ChoicePill("鼠标指针", mouseMode == MOUSE_TRACKPAD, Modifier.weight(1f)) { onMouseMode(MOUSE_TRACKPAD) }
    }
    NoteLine("屏幕触控：手指落点就是指针位置；鼠标指针：拖动移动指针，轻点单击，双指轻点发右键。")
    SheetLabel("右键")
    ToggleRow(
        title = "右键操作模式",
        desc = "手指轻点和长按拖动使用右键，直到手动关闭。实体鼠标不受影响。",
        checked = rightClick,
    ) { onRightClick(it) }
    SheetLabel("滚轮")
    FactRow("双指滑动", "上下滚动")
    FactRow("实体鼠标", "自动识别 · 左右键、中键和滚轮")
    ToggleRow("智能游戏鼠标", "电脑提示游戏场景时，点击画面捕获实体鼠标并发送相对位移。按 Esc 或触摸屏幕释放。", gameMouse, onGameMouse)
    NoteLine("未收到游戏提示时，蓝牙或 USB 鼠标按桌面坐标定位。此开关仅影响本次会话。")
}

internal data class AnnotationStroke(
    val points: List<Offset>,
    val color: Color,
    val widthDp: Float,
)

internal val AnnotationPalette = listOf(
    Color(0xFFFF5252), Color(0xFFFFC107), Color(0xFF40C4FF),
    Color(0xFF69F0AE), Color.White,
)

/** 本地批注覆盖层；主动绘制时消费触摸，不向被控电脑发送鼠标操作。 */
@Composable
internal fun AnnotationLayer(
    enabled: Boolean,
    strokes: List<AnnotationStroke>,
    activeStroke: AnnotationStroke?,
    modifier: Modifier = Modifier,
    onStart: (Offset) -> Unit,
    onMove: (Offset) -> Unit,
    onFinish: () -> Unit,
    onActivity: () -> Unit,
) {
    Canvas(
        modifier = modifier.then(
            if (enabled) Modifier.pointerInput(enabled) {
                awaitEachGesture {
                    val down = awaitFirstDown(requireUnconsumed = false)
                    val gestureSize = size
                    fun normalized(point: Offset) = Offset(
                        point.x / gestureSize.width.coerceAtLeast(1),
                        point.y / gestureSize.height.coerceAtLeast(1),
                    )
                    onActivity()
                    down.consume()
                    onStart(normalized(down.position))
                    try {
                        var pressed = true
                        while (pressed) {
                            val event = awaitPointerEvent()
                            val change = event.changes.firstOrNull { it.id == down.id } ?: break
                            change.consume()
                            onMove(normalized(change.position))
                            pressed = change.pressed
                        }
                    } finally {
                        onFinish()
                    }
                }
            } else Modifier,
        ),
    ) {
        (strokes + listOfNotNull(activeStroke)).forEach { stroke ->
            if (stroke.points.isEmpty()) return@forEach
            val width = stroke.widthDp.dp.toPx()
            if (stroke.points.size == 1) {
                val point = stroke.points.first()
                drawCircle(stroke.color, radius = width / 2f, center = Offset(point.x * size.width, point.y * size.height))
            } else {
                val path = Path().apply {
                    moveTo(stroke.points.first().x * size.width, stroke.points.first().y * size.height)
                    stroke.points.drop(1).forEach { lineTo(it.x * size.width, it.y * size.height) }
                }
                drawPath(
                    path,
                    stroke.color,
                    style = Stroke(width = width, cap = StrokeCap.Round, join = StrokeJoin.Round),
                )
            }
        }
    }
}

/** 「批注」：本机画板，与 UU 的会话内画笔工具一致；不伪称同步到了被控端。 */
@Composable
fun AnnotatePanel(
    annotating: Boolean,
    colorIndex: Int,
    widthIndex: Int,
    strokeCount: Int,
    onToggle: (Boolean) -> Unit,
    onColor: (Int) -> Unit,
    onWidth: (Int) -> Unit,
    onUndo: () -> Unit,
    onClear: () -> Unit,
    onScreenshot: () -> Unit,
    onClose: () -> Unit,
) {
    SheetHeader("批注", onClose)
    ToggleRow(
        title = if (annotating) "正在本机批注" else "开启批注",
        desc = "开启后在远程画面上滑动绘制；绘制时不会发送鼠标操作",
        checked = annotating,
    ) { onToggle(it) }
    SheetLabel("画笔颜色")
    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        listOf("红", "黄", "蓝").forEachIndexed { index, label ->
            ChoicePill(label, colorIndex == index, Modifier.weight(1f)) { onColor(index) }
        }
    }
    Row(Modifier.fillMaxWidth().padding(top = 8.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        listOf("绿", "白").forEachIndexed { index, label ->
            val paletteIndex = index + 3
            ChoicePill(label, colorIndex == paletteIndex, Modifier.weight(1f)) { onColor(paletteIndex) }
        }
        Spacer(Modifier.weight(1f))
    }
    SheetLabel("画笔粗细")
    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        listOf("细", "中", "粗").forEachIndexed { index, label ->
            ChoicePill(label, widthIndex == index, Modifier.weight(1f)) { onWidth(index) }
        }
    }
    SheetLabel("笔迹 · $strokeCount")
    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        QuickTile("撤销", Modifier.weight(1f), onClick = onUndo)
        QuickTile("清空", Modifier.weight(1f), onClick = onClear)
        QuickTile("保存截图", Modifier.weight(1f), onClick = onScreenshot)
    }
    NoteLine("笔迹只叠加在本机画面，不会同步到被控电脑；退出会话后自动清除。截图保存远程画面，不包含本机批注。")
}

/** 「文件」：双向传输入口。 */
@Composable
fun FilePanel(onClose: () -> Unit) {
    var picked by remember { mutableStateOf("") }
    val launcher = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()) { uri ->
        picked = uri?.lastPathSegment?.substringAfterLast('/') ?: ""
    }
    SheetHeader("文件传输", onClose)
    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        QuickTile("上传到电脑", Modifier.weight(1f)) { launcher.launch(arrayOf("*/*")) }
        QuickTile("从电脑下载", Modifier.weight(1f)) {}
    }
    if (picked.isNotEmpty()) {
        FactRow("已选择", picked)
        NoteLine("待主机开放传输通道后，这里会显示进度、剩余时间与断点续传。")
    } else {
        NoteLine("上传：选择本机文件后，通过独立传输通道送到被控电脑的共享目录。")
    }
    SheetLabel("通道状态")
    FactRow("上传", if (picked.isEmpty()) "未选择文件" else "已选择，等待主机通道")
    FactRow("下载", "未接入")
    FactRow("断点续传", "主机未提供")
}

/** 「隐私」：被控端防窥与关闭显示屏。 */
@Composable
fun PrivacyPanel(
    inputOn: Boolean,
    onClose: () -> Unit,
) {
    SheetHeader("被控端防窥", onClose)
    FactRow("隐私屏保", "未设置")
    FactRow("关闭显示屏", "主机未提供")
    FactRow("远程锁定桌面", "未接入")
    NoteLine(
        "开启防窥后，被控端显示器进入黑屏，只把虚拟屏幕的画面推给控制端；" +
            "这项能力由被控端驱动提供，当前主机未开放。"
    )
    SheetLabel("本机关联")
    FactRow("操作闸门", if (inputOn) "已开启" else "已锁定")
}
