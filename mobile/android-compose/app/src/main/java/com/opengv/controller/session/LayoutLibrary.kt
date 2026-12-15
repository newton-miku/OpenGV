package com.opengv.controller.session

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

internal data class LayoutTemplate(val title: String, val hint: String, val code: String) {
    fun preview(mirror: Boolean): List<VkKey> {
        val keys = checkNotNull(VkStore.parseCode(code))
        return if (!mirror) keys else keys.map { it.copy(x = 1f - it.x) }
    }
}

internal val layoutTemplates = listOf(
    LayoutTemplate("触屏射击", "摇杆模拟 WASD，视角区需锁定鼠标。", TOUCH_LAYOUT),
    LayoutTemplate("键鼠移动", "分离的 WASD，配合冲刺、跳跃和交互。", GAME_LAYOUT),
    LayoutTemplate("横版动作", "摇杆移动，搭配 J、K、L 和空格。",
        "OGVK2:移动.0.0.180.680.STICK.100.85,J.74.0.650.720.KEY.125.90,K.75.0.780.570.KEY.125.90," +
            "L.76.0.890.750.KEY.110.90,空格.32.0.490.820.KEY.110.85,Esc.27.0.120.140.KEY.90.80"),
    LayoutTemplate("策略经营", "方向键移动，F1–F4 和鼠标双键。",
        "OGVK2:F1.112.0.130.140.KEY.100.90,F2.113.0.270.140.KEY.100.90,F3.114.0.410.140.KEY.100.90,F4.115.0.550.140.KEY.100.90," +
            "上.38.0.200.490.KEY.100.90,左.37.0.090.690.KEY.100.90,下.40.0.200.690.KEY.100.90,右.39.0.310.690.KEY.100.90," +
            "左键.0.0.720.780.LEFT.115.90,右键.0.0.880.600.RIGHT.115.90,空格.32.0.490.820.KEY.100.85"),
    LayoutTemplate("办公快捷键", "复制、粘贴、撤销、保存、切换与回车。", OFFICE_LAYOUT),
)

@Composable
internal fun LayoutLibrary(onApply: (String) -> Boolean) {
    var selected by remember { mutableStateOf<LayoutTemplate?>(null) }
    var mirror by remember { mutableStateOf(false) }
    var result by remember { mutableStateOf("") }
    SheetLabel("方案库 · 点击预览")
    layoutTemplates.chunked(2).forEach { pair ->
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            pair.forEach { item ->
                QuickTile(item.title, Modifier.weight(1f)) {
                    selected = if (selected == item) null else item
                    mirror = false
                    result = ""
                }
            }
            if (pair.size == 1) Spacer(Modifier.weight(1f))
        }
    }
    selected?.let { template ->
        val keys = remember(template, mirror) { template.preview(mirror) }
        NoteLine(template.title + " · " + template.hint)
        BoxWithConstraints(Modifier.fillMaxWidth().aspectRatio(16f / 9f)
            .background(Color(0xFF172337), RoundedCornerShape(12.dp))) {
            keys.forEach { key ->
                val width = if (key.label.length > 2) 40.dp else 28.dp
                Box(Modifier.offset((maxWidth * key.x - width / 2).coerceIn(0.dp, (maxWidth - width).coerceAtLeast(0.dp)),
                    (maxHeight * key.y - 10.dp).coerceIn(0.dp, (maxHeight - 20.dp).coerceAtLeast(0.dp)))
                    .size(width, 20.dp).background(Color(0xFF365984), RoundedCornerShape(6.dp)), Alignment.Center) {
                    Text(key.label, color = Color.White, fontSize = 10.sp, maxLines = 1)
                }
            }
        }
        NoteLine("仅示意位置。应用将替换手动布局并启用映射，可撤销一次。")
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            QuickTile(if (mirror) "恢复位置" else "左右镜像", Modifier.weight(1f)) { mirror = !mirror }
            QuickTile("应用并启用", Modifier.weight(1f)) {
                if (onApply(VkStore.exportCode(keys))) {
                    result = "已应用「" + template.title + "」" + if (mirror) "（镜像）" else ""
                    selected = null
                } else result = "应用失败，原布局未改变"
            }
        }
    }
    if (result.isNotEmpty()) NoteLine(result)
}
