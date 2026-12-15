package com.opengv.controller.session

import com.opengv.desktop.bridge.Mods
import android.content.Context
import androidx.compose.foundation.background
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.zIndex
import androidx.compose.material3.Slider
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectDragGestures
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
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
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.opengv.controller.ui.OverlayDim
import com.opengv.controller.ui.OverlayInk
import kotlin.math.roundToInt

enum class VkKind(val diameter: Int) {
    KEY(48), LEFT(56), RIGHT(56), STICK(136), LOOK(196)
}

/** 一枚虚拟按键：位置是画面上的相对坐标（0..1）。 */
data class VkKey(
    val id: Int,
    val label: String,
    val vk: Int,
    val mods: Int,
    val x: Float,
    val y: Float,
    val kind: VkKind = VkKind.KEY,
    val scale: Int = 100,
    val opacity: Int = 100,
)

/** Saved snapshots are independent of the active, auto-saved workspace. */
internal class VkProfiles(private val prefs: android.content.SharedPreferences) {
    fun read(): Map<String, String> = prefs.all.mapNotNull { (name, value) ->
        if (value is String && VkStore.parseCode(value) != null) name to value else null
    }.toMap().toSortedMap()

    fun save(name: String, keys: List<VkKey>): Boolean {
        if (name.isBlank() || name.length > 16 || name.any { it.isISOControl() }) return false
        if (!prefs.contains(name) && prefs.all.size >= 12) return false
        val code = VkStore.exportCode(keys)
        if (VkStore.parseCode(code) == null) return false
        prefs.edit().putString(name, code).apply()
        return true
    }

    fun remove(name: String) = prefs.edit().remove(name).apply()
}

/** Bindings never leave this phone and never replace the manual workspace. */
internal class GameBindings(private val prefs: android.content.SharedPreferences) {
    private val valid = Regex("[0-9a-f]{32}")

    fun bind(tag: String, title: String) {
        if (!valid.matches(tag)) return
        if (title.isEmpty()) prefs.edit().remove(tag).apply()
        else prefs.edit().putString(tag, title).apply()
    }

    fun title(tag: String) = if (valid.matches(tag)) prefs.getString(tag, null) else null

    fun forget(title: String) {
        val editor = prefs.edit()
        prefs.all.forEach { (key, value) -> if (value == title) editor.remove(key) }
        editor.apply()
    }

    fun resolve(tag: String, profiles: VkProfiles): List<VkKey>? {
        val name = title(tag) ?: return null
        return profiles.read()[name]?.let(VkStore::parseCode)
    }
}

internal fun Context.gameBindings() = GameBindings(getSharedPreferences("ogv_game_layouts", Context.MODE_PRIVATE))
internal fun Context.keyProfiles() = VkProfiles(getSharedPreferences("ogv_vk_profiles", Context.MODE_PRIVATE))

/** 虚拟按键方案的本地存储。 */
object VkStore {
    private const val PREFS = "ogv_vk"

    fun load(ctx: Context): List<VkKey> {
        val raw = ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE).getString("keys", "") ?: ""
        if (raw.isEmpty()) return emptyList()
        if (raw.startsWith("OGVK")) return parseCode(raw).orEmpty()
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
        val raw = if (keys.isEmpty()) "" else exportCode(keys)
        ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE).edit().putString("keys", raw).apply()
    }

    // A single rollback snapshot survives panel closure, rotation and process exit.
    // Keep the previous raw layout, including an empty or legacy workspace.
    internal fun replace(prefs: android.content.SharedPreferences, keys: List<VkKey>) {
        val raw = if (keys.isEmpty()) "" else exportCode(keys)
        val old = prefs.getString("keys", "").orEmpty()
        val enabled = prefs.getBoolean("enabled", true)
        if (raw == old && enabled) return
        prefs.edit().putString("undoKeys", old).putBoolean("undoEnabled", enabled)
            .putString("keys", raw).putBoolean("enabled", true).apply()
    }

    internal fun workspace(ctx: Context) = ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE)

    internal fun undo(prefs: android.content.SharedPreferences): Boolean {
        val old = prefs.getString("undoKeys", null) ?: return false
        prefs.edit().putString("keys", old).putBoolean("enabled", prefs.getBoolean("undoEnabled", true))
            .remove("undoKeys").remove("undoEnabled").apply()
        return true
    }

    fun enabled(ctx: Context): Boolean =
        ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE).getBoolean("enabled", true)

    fun setEnabled(ctx: Context, on: Boolean) {
        ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE).edit().putBoolean("enabled", on).apply()
    }

    private const val CODE_PREFIX = "OGVK1:"

    /** 方案分享码：紧凑文本，粘到另一台设备即可还原这套按键。 */
    fun exportCode(keys: List<VkKey>): String {
        val extended = keys.any { it.kind != VkKind.KEY || it.scale != 100 || it.opacity != 100 }
        val body = keys.joinToString(",") { k ->
            val base = listOf(k.label, k.vk, k.mods, (k.x * 1000).roundToInt(), (k.y * 1000).roundToInt()).joinToString(".")
            if (extended) "$base.${k.kind.name}.${k.scale}.${k.opacity}" else base
        }
        return (if (extended) "OGVK2:" else CODE_PREFIX) + body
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
        if (raw.length > 8192) return null
        val text = normalizeCode(raw)
        val extended = text.startsWith("OGVK2:", ignoreCase = true)
        if (!extended && !text.startsWith(CODE_PREFIX, ignoreCase = true)) return null
        val rows = text.substring(CODE_PREFIX.length).split(',')
        if (rows.size !in 1..32) return null
        return rows.mapIndexed { i, row ->
            val p = row.split('.')
            if (p.size != (if (extended) 8 else 5) || p[0].length !in 1..16 || p[0].any { it == '|' || it == ';' || it.isISOControl() }) return null
            val kind = if (extended) VkKind.entries.find { it.name == p[5] } ?: return null else VkKind.KEY
            val scale = if (extended) p[6].toIntOrNull()?.takeIf { it in 75..175 } ?: return null else 100
            val opacity = if (extended) p[7].toIntOrNull()?.takeIf { it in 10..100 } ?: return null else 100
            val vk = p[1].toIntOrNull() ?: return null
            val mods = p[2].toIntOrNull()?.takeIf { it in 0..19 || it == 91 || it == 92 } ?: return null
            if (if (kind == VkKind.KEY) vk !in 1..255 else vk != 0 || mods != 0) return null
            val x = p[3].toIntOrNull()?.takeIf { it in 0..1000 } ?: return null
            val y = p[4].toIntOrNull()?.takeIf { it in 0..1000 } ?: return null
            VkKey(i + 1, p[0], vk, mods, (x / 1000f).coerceIn(.02f, .98f), (y / 1000f).coerceIn(.04f, .96f), kind, scale, opacity)
        }
    }
}

internal const val TOUCH_LAYOUT = "OGVK2:摇杆.0.0.175.660.STICK.100.85,视角.0.0.665.465.LOOK.110.25," +
    "左键.0.0.885.640.LEFT.125.90,右键.0.0.875.350.RIGHT.100.90,跳跃.32.0.750.825.KEY.120.90," +
    "Shift.16.0.330.815.KEY.100.85,R.82.0.530.825.KEY.100.85,Esc.27.0.100.155.KEY.100.80"

internal const val GAME_LAYOUT = "OGVK1:W.87.0.190.480,A.65.0.105.660,S.83.0.190.660,D.68.0.275.660,Shift.16.0.105.840,Ctrl.17.0.275.840,Space.32.0.810.800,E.69.0.730.600,R.82.0.830.430,Esc.27.0.110.160"
internal const val OFFICE_LAYOUT = "OGVK1:复制.67.1.120.800,粘贴.86.1.240.800,撤销.90.1.360.800,保存.83.1.480.800,切换.9.2.650.800,回车.13.0.800.800"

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
    Triple("Q", 0x51, 0),
    Triple("E", 0x45, 0),
    Triple("R", 0x52, 0),
    Triple("F", 0x46, 0),
    Triple("1", 0x31, 0),
    Triple("2", 0x32, 0),
    Triple("F1", 0x70, 0),
    Triple("任务管理器", 0x1B, Mods.CTRL or Mods.SHIFT),
    Triple("↑", 0x26, 0),
    Triple("←", 0x25, 0),
    Triple("↓", 0x28, 0),
    Triple("→", 0x27, 0),
    Triple("Alt", 0x12, 0),
    Triple("退格", 0x08, 0),
    Triple("复制", 0x43, Mods.CTRL),
    Triple("粘贴", 0x56, Mods.CTRL),
    Triple("撤销", 0x5A, Mods.CTRL),
)

private val VkFill = Color(0x33FFFFFF)
private val VkEditFill = Color(0x66FF8A3D)

/** 画面上叠加的虚拟按键层；编辑模式下可拖动改位置。 */
@Composable
fun VkLayer(
    keys: List<VkKey>,
    editing: Boolean,
    onMove: (Int, Float, Float) -> Unit,
    onLook: (Long, Long) -> Unit = { _, _ -> },
    onPress: (VkKey, Boolean) -> Unit,
) {
    if (keys.isEmpty()) return
    BoxWithConstraints(Modifier.fillMaxSize()) {
        val w = constraints.maxWidth.toFloat()
        val h = constraints.maxHeight.toFloat()
        keys.forEach { key ->
            val look = key.kind == VkKind.LOOK
            val stick = key.kind == VkKind.STICK
            val ball = (key.kind.diameter * key.scale / 100f).dp.coerceAtMost(minOf(maxWidth, maxHeight))
            val ballPx = with(LocalDensity.current) { ball.toPx() }
            var thumb by remember(key) { mutableStateOf(Offset.Zero) }
            var held by remember(key) { mutableStateOf(false) }
            var dx by remember(key.id) { mutableStateOf(0f) }
            var dy by remember(key.id) { mutableStateOf(0f) }
            val maxX = (w - ballPx).coerceAtLeast(0f)
            val maxY = (h - ballPx).coerceAtLeast(0f)
            val baseX = (key.x * w - ballPx / 2f).coerceIn(0f, maxX)
            val baseY = (key.y * h - ballPx / 2f).coerceIn(0f, maxY)
            val ox = (baseX + dx).coerceIn(0f, maxX)
            val oy = (baseY + dy).coerceIn(0f, maxY)
            Box(
                modifier = Modifier
                    .offset { IntOffset(ox.roundToInt(), oy.roundToInt()) }
                    .size(ball)
                    .zIndex(if (look) -1f else 0f)
                    .alpha(if (editing) 1f else key.opacity / 100f)
                    .background(if (editing) VkEditFill else if (held) Color(0x99157AEF) else VkFill,
                        if (look) RoundedCornerShape(16.dp) else CircleShape)
                    .pointerInput(key, editing, w, h) {
                        if (!editing) return@pointerInput
                        detectDragGestures(
                            onDrag = { change, amount ->
                                change.consume()
                                dx += amount.x
                                dy += amount.y
                            },
                            onDragEnd = {
                                if (editing && (dx != 0f || dy != 0f)) {
                                    val nx = ((baseX + dx).coerceIn(0f, maxX) + ballPx / 2f) / w
                                    val ny = ((baseY + dy).coerceIn(0f, maxY) + ballPx / 2f) / h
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
                    .pointerInput(key, editing, w, h) {
                        if (editing) return@pointerInput
                        awaitEachGesture {
                            val first = awaitFirstDown()
                            first.consume()
                            held = true
                            val motion = RelativeMotion(onLook)
                            val directions = StickDirections { vk, down -> onPress(key.copy(vk = vk), down) }
                            fun moveStick(position: Offset) {
                                val delta = position - Offset(ballPx / 2f, ballPx / 2f)
                                val range = ballPx * .33f
                                thumb = delta * (range / delta.getDistance().coerceAtLeast(range))
                                directions.update(delta.x / range, delta.y / range)
                            }
                            try {
                                if (stick) moveStick(first.position)
                                else if (!look) onPress(key, true)
                                while (true) {
                                    val change = awaitPointerEvent().changes.firstOrNull { it.id == first.id } ?: break
                                    if (change.isConsumed) break
                                    change.consume()
                                    if (!change.pressed) break
                                    if (stick) moveStick(change.position)
                                    if (look) {
                                        val delta = change.position - change.previousPosition
                                        motion.add(delta.x, delta.y)
                                    }
                                }
                            } finally {
                                held = false
                                thumb = Offset.Zero
                                if (stick) directions.update(0f, 0f)
                                else if (!look) onPress(key, false)
                            }
                        }
                    },
                contentAlignment = Alignment.Center,
            ) {
                if (stick) {
                    Text("W", Modifier.align(Alignment.TopCenter).padding(6.dp), color = OverlayInk)
                    Text("A", Modifier.align(Alignment.CenterStart).padding(6.dp), color = OverlayInk)
                    Text("S", Modifier.align(Alignment.BottomCenter).padding(6.dp), color = OverlayInk)
                    Text("D", Modifier.align(Alignment.CenterEnd).padding(6.dp), color = OverlayInk)
                    Box(Modifier.offset { IntOffset(thumb.x.roundToInt(), thumb.y.roundToInt()) }
                        .size(ball * .34f).background(Color(0x99FFFFFF), CircleShape))
                } else Text(key.label, color = OverlayInk, fontSize = 12.sp)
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
    gameTag: String,
    onStyle: (VkKey) -> Unit,
    onAdd: (String, Int, Int, VkKind) -> Unit,
    onRemove: (Int) -> Unit,
    onShare: () -> String,
    onImport: (String) -> Boolean,
    onUndo: () -> Unit,
    onClose: () -> Unit,
) {
    var confirm by remember(keys) { mutableStateOf("") }
    var extraKeys by remember { mutableStateOf(false) }
    var shareCode by remember(keys) { mutableStateOf("") }
    var importCode by remember { mutableStateOf("") }
    var importNote by remember { mutableStateOf("") }
    val context = LocalContext.current
    val profiles = remember(context) { context.keyProfiles() }
    val bindings = remember(context) { context.gameBindings() }
    var bound by remember(gameTag) { mutableStateOf(bindings.title(gameTag)) }
    var styling by remember { mutableStateOf<Int?>(null) }
    var saved by remember(profiles) { mutableStateOf(profiles.read()) }
    var name by remember { mutableStateOf("") }
    var profileNote by remember { mutableStateOf("") }
    val clip = LocalClipboardManager.current
    SheetHeader("虚拟按键", onClose)
    ToggleRow(
        title = "启用按键映射",
        desc = "开启远程操作后，按住持续生效，松手释放。支持多指组合。",
        checked = enabled,
    ) { onToggle(it) }
    LayoutLibrary { code ->
        confirm = ""
        onImport(code)
    }
    val prefs = remember(context) { VkStore.workspace(context) }
    var canUndo by remember(prefs) { mutableStateOf(prefs.contains("undoKeys")) }
    androidx.compose.runtime.DisposableEffect(prefs) {
        val listener = android.content.SharedPreferences.OnSharedPreferenceChangeListener { store, _ ->
            canUndo = store.contains("undoKeys")
        }
        prefs.registerOnSharedPreferenceChangeListener(listener)
        onDispose { prefs.unregisterOnSharedPreferenceChangeListener(listener) }
    }
    if (canUndo) {
        QuickTile(if (confirm == "undo") "确认还原（放弃当前编辑）" else "撤销上次替换", Modifier.fillMaxWidth()) {
            if (confirm == "undo") {
                onUndo()
                confirm = ""
                profileNote = "已还原替换前的布局和开关"
            } else confirm = "undo"
        }
    }
    listOf("摇杆" to VkKind.STICK, "视角" to VkKind.LOOK, "左键" to VkKind.LEFT, "右键" to VkKind.RIGHT)
        .chunked(2).forEach { pair ->
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                pair.forEach { (label, kind) ->
                    QuickTile("添加$label", Modifier.weight(1f)) { onAdd(label, 0, 0, kind) }
                }
            }
        }
    NoteLine("摇杆控制 WASD，视角区仅在主机检测到鼠标锁定时显示并发送相对位移。下方可逐键调整大小和透明度。")
    SheetLabel("我的方案 · ${saved.size}/12")
    CodeField(name, "方案名称，例如：游戏横屏") { name = it.take(16); confirm = ""; profileNote = "" }
    val title = name.trim()
    QuickTile(if (confirm == "save" && title in saved) "确认覆盖「$title」" else "保存当前布局", Modifier.fillMaxWidth()) {
        when {
            title.isEmpty() -> profileNote = "请填写方案名称"
            keys.isEmpty() -> profileNote = "请先添加按键或选择预设"
            title in saved && confirm != "save" -> confirm = "save"
            profiles.save(title, keys) -> {
                saved = profiles.read()
                profileNote = "已保存「$title」"
                name = ""
                confirm = ""
            }
            else -> profileNote = "保存失败，请检查方案数量或按键内容"
        }
    }
    if (profileNote.isNotEmpty()) NoteLine(profileNote)
    if (gameTag.isEmpty()) NoteLine("自动切换：在支持的主机进入锁定鼠标的游戏，开启远程操作后回来绑定。")
    else NoteLine(if (bound == null) "已识别游戏，选择方案绑定到本机。" else "自动使用「$bound」。下方编辑的是手动布局，退出游戏后恢复。")
    saved.forEach { (label, code) ->
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            QuickTile(if (confirm == "use:$label") "确认使用「$label」" else label, Modifier.weight(2f)) {
                if (keys.isEmpty() || confirm == "use:$label") {
                    if (onImport(code)) profileNote = "已载入「$label」"
                    confirm = ""
                } else confirm = "use:$label"
            }
            if (gameTag.isNotEmpty()) {
                QuickTile(if (bound == label) "解绑" else "绑定", Modifier.weight(1f)) {
                    val target = if (bound == label) "" else label
                    bindings.bind(gameTag, target)
                    bound = bindings.title(gameTag)
                    confirm = ""
                }
            }
            QuickTile(if (confirm == "remove:$label") "确认删除" else "删除", Modifier.weight(1f)) {
                if (confirm == "remove:$label") {
                    bindings.forget(label)
                    bound = bindings.title(gameTag)
                    profiles.remove(label)
                    saved = profiles.read()
                    profileNote = "已删除「$label」，当前布局未变"
                    confirm = ""
                } else confirm = "remove:$label"
            }
        }
    }
    if (confirm.isNotEmpty()) NoteLine("再次点击同一按钮确认。切换前可先保存当前布局。")
    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        QuickTile(if (editing) "结束编辑" else "编辑布局", Modifier.weight(1f)) { onEdit(!editing) }
        QuickTile(if (confirm == "clear") "确认清空" else "清空方案", Modifier.weight(1f)) {
            if (confirm == "clear") keys.forEach { onRemove(it.id) } else confirm = "clear"
        }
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
    CodeField(importCode, "分享码：在此粘贴 OGVK1: 或 OGVK2: 开头的文本") { importCode = it.take(8192) }
    if (importNote.isNotEmpty()) NoteLine(importNote)
    NoteLine("添加后关闭面板即可拖动；点画面上方「完成布局」后开始使用。")
    SheetLabel("添加按键")
    VK_PRESETS.chunked(3).forEach { row ->
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            row.forEach { p ->
                QuickTile(p.first, Modifier.weight(1f)) { onAdd(p.first, p.second, p.third, VkKind.KEY) }
            }
            repeat(3 - row.size) { Box(Modifier.weight(1f)) }
        }
    }
    QuickTile(if (extraKeys) "收起更多按键" else "更多字母、数字与功能键", Modifier.fillMaxWidth()) {
        extraKeys = !extraKeys
    }
    if (extraKeys) {
        val more = remember {
            val existing = VK_PRESETS.filter { it.third == 0 }.map { it.second }.toSet()
            (('A'..'Z').map { it.toString() to it.code } +
                ('0'..'9').map { it.toString() to it.code } +
                (1..12).map { "F$it" to 0x6F + it }).filterNot { it.second in existing }
        }
        more.chunked(4).forEach { row ->
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                row.forEach { (label, code) ->
                    QuickTile(label, Modifier.weight(1f)) { onAdd(label, code, 0, VkKind.KEY) }
                }
                repeat(4 - row.size) { Box(Modifier.weight(1f)) }
            }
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
            if (key.kind == VkKind.KEY) Text("  VK 0x" + Integer.toHexString(key.vk), color = OverlayDim, fontSize = 10.sp)
            Box(Modifier.weight(1f))
            Text("大小 ${key.scale}% · 不透明度 ${key.opacity}%", color = OverlayInk, fontSize = 12.sp,
                modifier = Modifier.clickable { styling = if (styling == key.id) null else key.id }.padding(10.dp))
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
        if (styling == key.id) {
            NoteLine("大小 · ${key.scale}%")
            Slider(key.scale.toFloat(), { onStyle(key.copy(scale = it.roundToInt())) }, valueRange = 75f..175f, steps = 19)
            NoteLine("不透明度 · ${key.opacity}%")
            Slider(key.opacity.toFloat(), { onStyle(key.copy(opacity = it.roundToInt())) }, valueRange = 10f..100f, steps = 17)
        }
    }
}

/** 分享码输入框：单行文本，支持粘贴；占位文字放在内容槽里，才会进入语义树。 */
@Composable
private fun CodeField(value: String, hint: String, onChange: (String) -> Unit) {
    BasicTextField(
        value = value,
        singleLine = true,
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
                    Text(hint, color = OverlayDim, fontSize = 11.sp)
                }
                inner()
            }
        },
    )
}