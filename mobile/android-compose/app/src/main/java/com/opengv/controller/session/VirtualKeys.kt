package com.opengv.controller.session

import com.opengv.desktop.bridge.Mods
import android.content.Context
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectDragGestures
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalClipboardManager
import java.text.Normalizer
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.opengv.controller.ui.OverlayDim
import com.opengv.controller.ui.OverlayInk
import kotlin.math.roundToInt

/** 一枚虚拟按键：位置是画面上的相对坐标（0..1）。 */
data class VkKey(
    val id: Int,
    val label: String,
    val vk: Int,
    val mods: Int,
    val x: Float,
    val y: Float,
)

/** 虚拟按键方案的本地存储。 */
object VkStore {
    private const val PREFS = "ogv_vk"

    fun load(ctx: Context): List<VkKey> {
        val raw = ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE).getString("keys", "") ?: ""
        if (raw.isEmpty()) return emptyList()
        return raw.split(';').mapNotNull { row ->
            val p = row.split('|')
            if (p.size < 6) return@mapNotNull null
            VkKey(
                id = p[0].toIntOrNull() ?: return@mapNotNull null,
                label = p[1],
                vk = p[2].toIntOrNull() ?: 0,
                mods = p[3].toIntOrNull() ?: 0,
                x = p[4].toFloatOrNull() ?: 0.5f,
                y = p[5].toFloatOrNull() ?: 0.5f,
            )
        }
    }

    fun save(ctx: Context, keys: List<VkKey>) {
        val raw = keys.joinToString(";") {
            listOf(it.id, it.label, it.vk, it.mods, it.x, it.y).joinToString("|")
        }
        ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE).edit().putString("keys", raw).apply()
    }

    fun enabled(ctx: Context): Boolean =
        ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE).getBoolean("enabled", true)

    fun setEnabled(ctx: Context, on: Boolean) {
        ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE).edit().putBoolean("enabled", on).apply()
    }

    private const val CODE_PREFIX = "OGVK1:"

    /** 方案分享码：紧凑文本，粘到另一台设备即可还原这套按键。 */
    fun exportCode(keys: List<VkKey>): String {
        val body = keys.joinToString(",") { k ->
            listOf(k.label, k.vk, k.mods, (k.x * 1000).toInt(), (k.y * 1000).toInt()).joinToString(".")
        }
        return CODE_PREFIX + body
    }

    /**
     * 分享码归一化：中文输入法与全角符号会把「.」「:」「,」变成「。」「：」「、」并夹带空格，
     * 粘贴后先折成半角再去掉所有空白，避免解析失败。
     */
    private fun normalizeCode(raw: String): String {
        val half = Normalizer.normalize(raw, Normalizer.Form.NFKC)
        val sb = StringBuilder(half.length)
        for (ch in half) {
            when {
                ch.isWhitespace() -> {}
                ch == '\u3002' || ch == '\uFF0E' || ch == '\uFF61' || ch == '\u2024' -> sb.append('.')
                ch == '\uFF1A' || ch == '\u02D0' -> sb.append(':')
                ch == '\uFF0C' || ch == '\u3001' -> sb.append(',')
                else -> sb.append(ch)
            }
        }
        return sb.toString()
    }

    /** 解析分享码；格式不符时返回 null，调用方据此提示失败。 */
    fun parseCode(raw: String): List<VkKey>? {
        val text = normalizeCode(raw)
        if (!text.startsWith(CODE_PREFIX, ignoreCase = true)) return null
        val rows = text.substring(CODE_PREFIX.length).split(',').mapNotNull { row ->
            val p = row.split('.').filter { it.isNotEmpty() }
            if (p.size < 5) return@mapNotNull null
            val vk = p[1].toIntOrNull() ?: return@mapNotNull null
            VkKey(
                id = 0,
                label = p[0].ifEmpty { "Key" },
                vk = vk,
                mods = p[2].toIntOrNull() ?: 0,
                x = ((p[3].toFloatOrNull() ?: 500f) / 1000f).coerceIn(0.02f, 0.98f),
                y = ((p[4].toFloatOrNull() ?: 500f) / 1000f).coerceIn(0.04f, 0.96f),
            )
        }
        if (rows.isEmpty()) return null
        return rows.mapIndexed { i, k -> k.copy(id = i + 1) }
    }
}

val VK_PRESETS = listOf(
    Triple("Esc", 0x1B, 0),
    Triple("Tab", 0x09, 0),
    Triple("Enter", 0x0D, 0),
    Triple("Space", 0x20, 0),
    Triple("Ctrl", 0x11, 0),
    Triple("Shift", 0x10, 0),
    Triple("W", 0x57, 0),
    Triple("A", 0x41, 0),
    Triple("S", 0x53, 0),
    Triple("D", 0x44, 0),
    Triple("F1", 0x70, 0),
    Triple("任务管理器", 0x1B, Mods.CTRL or Mods.SHIFT),
)

private val VkFill = Color(0x33FFFFFF)
private val VkEditFill = Color(0x66FF8A3D)

/** 画面上叠加的虚拟按键层；编辑模式下可拖动改位置。 */
@Composable
fun VkLayer(
    keys: List<VkKey>,
    editing: Boolean,
    onMove: (Int, Float, Float) -> Unit,
    onPress: (VkKey) -> Unit,
) {
    if (keys.isEmpty()) return
    BoxWithConstraints(Modifier.fillMaxSize()) {
        val w = constraints.maxWidth.toFloat()
        val h = constraints.maxHeight.toFloat()
        val ball = if (editing) 56.dp else 48.dp
        val ballPx = with(LocalDensity.current) { ball.toPx() }
        keys.forEach { key ->
            var dx by remember(key.id) { mutableStateOf(0f) }
            var dy by remember(key.id) { mutableStateOf(0f) }
            val ox = (key.x * w + dx - ballPx / 2f).coerceIn(0f, (w - ballPx).coerceAtLeast(0f))
            val oy = (key.y * h + dy - ballPx / 2f).coerceIn(0f, (h - ballPx).coerceAtLeast(0f))
            Box(
                modifier = Modifier
                    .offset { IntOffset(ox.roundToInt(), oy.roundToInt()) }
                    .size(ball)
                    .background(if (editing) VkEditFill else VkFill, CircleShape)
                    .pointerInput(key.id, editing) {
                        detectDragGestures(
                            onDrag = { change, amount ->
                                change.consume()
                                dx += amount.x
                                dy += amount.y
                            },
                            onDragEnd = {
                                if (editing && (dx != 0f || dy != 0f)) {
                                    val nx = ((key.x * w + dx) / w).coerceIn(0.04f, 0.96f)
                                    val ny = ((key.y * h + dy) / h).coerceIn(0.06f, 0.94f)
                                    onMove(key.id, nx, ny)
                                }
                                dx = 0f
                                dy = 0f
                            },
                            onDragCancel = {
                                dx = 0f
                                dy = 0f
                            },
                        )
                    }
                    .pointerInput(key.id, editing) {
                        detectTapGestures { if (!editing) onPress(key) }
                    },
                contentAlignment = Alignment.Center,
            ) {
                Text(key.label, color = OverlayInk, fontSize = 12.sp)
            }
        }
    }
}

/** 虚拟按键面板：启用、添加、布局编辑、删除。 */
@Composable
fun VkPanel(
    enabled: Boolean,
    editing: Boolean,
    keys: List<VkKey>,
    onToggle: (Boolean) -> Unit,
    onEdit: (Boolean) -> Unit,
    onAdd: (String, Int, Int) -> Unit,
    onRemove: (Int) -> Unit,
    onShare: () -> String,
    onImport: (String) -> Boolean,
    onClose: () -> Unit,
) {
    var shareCode by remember { mutableStateOf("") }
    var importCode by remember { mutableStateOf("") }
    var importNote by remember { mutableStateOf("") }
    val clip = LocalClipboardManager.current
    SheetHeader("虚拟按键", onClose)
    ToggleRow(
        title = "启用按键映射",
        desc = "把按键放在画面任意位置，点按即发送到被控端",
        checked = enabled,
    ) { onToggle(it) }
    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        QuickTile(if (editing) "结束编辑" else "编辑布局", Modifier.weight(1f)) { onEdit(!editing) }
        QuickTile("清空方案", Modifier.weight(1f)) { keys.forEach { onRemove(it.id) } }
    }
    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        QuickTile("生成分享码", Modifier.weight(1f)) { shareCode = onShare(); importNote = "" }
        QuickTile("导入分享码", Modifier.weight(1f)) {
            if (onImport(importCode)) {
                importNote = "已导入"
                importCode = ""
            } else {
                importNote = "分享码格式不正确"
            }
        }
    }
    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        QuickTile("从剪贴板导入", Modifier.weight(1f)) {
            val pasted = clip.getText()?.text.orEmpty()
            if (pasted.isBlank()) {
                importNote = "剪贴板为空"
            } else if (onImport(pasted)) {
                importNote = "已导入"
                importCode = ""
            } else {
                importNote = "分享码格式不正确"
                importCode = pasted.take(64)
            }
        }
        QuickTile("复制", Modifier.weight(1f)) {
            if (shareCode.isEmpty()) importNote = "先生成分享码" else clip.setText(AnnotatedString(shareCode))
        }
    }
    if (shareCode.isNotEmpty()) {
        SelectionContainer(Modifier.fillMaxWidth()) {
            Text(shareCode, color = OverlayInk, fontSize = 10.sp)
        }
    }
    CodeField(importCode) { importCode = it }
    if (importNote.isNotEmpty()) NoteLine(importNote)
    NoteLine("编辑布局时按键可拖动；点「结束编辑」后按键即可触发送键。")
    SheetLabel("添加按键")
    VK_PRESETS.chunked(3).forEach { row ->
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            row.forEach { p ->
                QuickTile(p.first, Modifier.weight(1f)) { onAdd(p.first, p.second, p.third) }
            }
            repeat(3 - row.size) { Box(Modifier.weight(1f)) }
        }
    }
    SheetLabel("当前方案 · " + keys.size + " 个按键")
    if (keys.isEmpty()) {
        NoteLine("请添加按键到界面。")
    }
    keys.forEach { key ->
        Row(
            Modifier.fillMaxWidth().padding(top = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(key.label, color = OverlayInk, fontSize = 12.sp)
            Text("  VK 0x" + Integer.toHexString(key.vk), color = OverlayDim, fontSize = 10.sp)
            Box(Modifier.weight(1f))
            Box(
                modifier = Modifier
                    .background(TileBg, CircleShape)
                    .clickable(
                        interactionSource = remember { MutableInteractionSource() },
                        indication = null,
                    ) { onRemove(key.id) }
                    .padding(horizontal = 10.dp, vertical = 4.dp),
            ) { Text("删除", color = OverlayDim, fontSize = 11.sp) }
        }
    }
}

/** 分享码输入框：单行文本，支持粘贴；占位文字放在内容槽里，才会进入语义树。 */
@Composable
private fun CodeField(value: String, onChange: (String) -> Unit) {
    BasicTextField(
        value = value,
        onValueChange = onChange,
        textStyle = androidx.compose.ui.text.TextStyle(color = OverlayInk, fontSize = 11.sp),
        modifier = Modifier.fillMaxWidth().padding(top = 6.dp),
        decorationBox = { inner ->
            Box(
                Modifier
                    .fillMaxWidth()
                    .background(TileBg)
                    .padding(horizontal = 10.dp, vertical = 8.dp),
            ) {
                if (value.isEmpty()) {
                    Text("分享码：在此粘贴 OGVK1: 开头的文本", color = OverlayDim, fontSize = 11.sp)
                }
                inner()
            }
        },
    )
}