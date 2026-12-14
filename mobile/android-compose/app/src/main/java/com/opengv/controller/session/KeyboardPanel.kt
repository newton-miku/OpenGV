package com.opengv.controller.session

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.opengv.controller.ui.OverlayInk
import com.opengv.desktop.bridge.Mods

/** 修饰键状态：轻点生效一次；在键上向上滑 48dp 出现「上滑锁定」气泡，松手即锁定；再轻点一次清除。 */
private enum class UuModState { NONE, ONCE, LOCKED }

/**
 * UU 远控键盘面板：顶部一行中文输入区 + UU 的 main / symbol / fn 三套按键布局。
 *
 * 宿主把它铺满宽度放在屏幕底部、60dp 工具条之上；高度自适应（输入区 48dp + 键盘区 252dp * 缩放），
 * 不画标题栏 / 关闭按钮 / 圆角卡片。
 *
 * 按键事件按 UU 拆成按下 / 抬起：按下发 [onKeyDown]，抬起发 [onKeyUp]，每次按压有独立的所有者
 * （宿主按「按下顺序 down、松开逆序 up」把标志位展开成真实的修饰键事件）。
 */
@Composable
fun KeyboardPanel(
    onSendText: (String, (Boolean) -> Unit) -> Unit,
    canType: Boolean,
    onKeyDown: (Int, Int, Int) -> Unit,
    onKeyUp: (Int, Int) -> Unit,
    onClose: () -> Unit,
) {
    var panel by remember { mutableStateOf(UuPanel.MAIN) }
    var capsOn by remember { mutableStateOf(false) }
    val modStates = remember { mutableStateMapOf<Int, UuModState>() }
    val previous = remember { mutableMapOf<Int, UuModState>() }
    val used = remember { mutableSetOf<Int>() }
    val owners = remember { java.util.IdentityHashMap<UuKey, Int>() }
    var nextOwner by remember { androidx.compose.runtime.mutableIntStateOf(10000) }
    val currentDown by rememberUpdatedState(onKeyDown)
    val currentUp by rememberUpdatedState(onKeyUp)
    var typing by remember { mutableStateOf(false) }
    val focus = LocalFocusManager.current
    val ime = LocalSoftwareKeyboardController.current
    fun finishTyping() {
        focus.clearFocus()
        ime?.hide()
        typing = false
    }

    fun stateOf(code: Int): UuModState = modStates[code] ?: UuModState.NONE

    fun modsOf(code: Int): Int = when (code) {
        UuVk.SHIFT, UuVk.RSHIFT -> Mods.SHIFT
        UuVk.CTRL, UuVk.RCTRL -> Mods.CTRL
        UuVk.ALT, UuVk.RALT -> Mods.ALT
        UuVk.WIN, UuVk.RWIN -> Mods.WIN
        else -> 0
    }

    fun currentMods(): Int {
        var m = 0
        for ((code, state) in modStates) if (state != UuModState.NONE) m = m or modsOf(code)
        return m
    }

    /** 清除未锁定的修饰态（按普通键 / 切换布局时调用）。 */
    fun clearUnlocked() {
        val once = modStates.filterValues { it == UuModState.ONCE }.keys.filterNot { it in previous }
        once.forEach { modStates.remove(it) }
    }

    val onDown: (UuKey) -> Unit = { key ->
        when {
            key.code == UuVk.HIDE -> onClose()
            key.code == UuVk.SYMBOL -> {
                panel = if (panel == UuPanel.SYMBOL) UuPanel.MAIN else UuPanel.SYMBOL
                clearUnlocked()
            }
            key.code == UuVk.MORE -> {
                panel = if (panel == UuPanel.FN) UuPanel.MAIN else UuPanel.FN
                clearUnlocked()
            }
            key.style == UuKeyStyle.DISABLED || key.code == 0 -> Unit
            UuVk.isModifier(key.code) -> {
                previous[key.code] = stateOf(key.code)
                if (stateOf(key.code) == UuModState.NONE) modStates[key.code] = UuModState.ONCE
            }
            else -> {
                val vk = UuVk.vk(key.code)
                if (vk > 0 && !owners.containsKey(key)) {
                    val id = ++nextOwner
                    owners[key] = id
                    val caps = key.code == UuVk.CAPS
                    if (caps) capsOn = !capsOn
                    val flags = if (caps) 0 else currentMods() or (if (key.shiftRequired) Mods.SHIFT else 0)
                    currentDown(id, vk, flags)
                    if (!caps) {
                        used.addAll(previous.keys)
                        clearUnlocked()
                    }
                }
            }
        }
    }

    val onUp: (UuKey, Boolean?) -> Unit = { key, swiped ->
        if (UuVk.isModifier(key.code)) {
            val prior = previous.remove(key.code) ?: UuModState.NONE
            val chord = used.remove(key.code)
            val next = when {
                swiped == true -> UuModState.LOCKED
                chord -> if (prior == UuModState.LOCKED) prior else UuModState.NONE
                swiped == null -> prior
                prior != UuModState.NONE -> UuModState.NONE
                else -> UuModState.ONCE
            }
            if (next == UuModState.NONE) modStates.remove(key.code) else modStates[key.code] = next
        } else {
            owners.remove(key)?.let { currentUp(it, UuVk.vk(key.code)) }
        }
    }

    val activeMods = modStates.filterValues { it != UuModState.NONE }.keys
    // UU 的按键标签只跟 Shift 走，Caps 只影响 Caps 键自己的选中态。
    val shiftOn = currentMods() and Mods.SHIFT != 0
    val layout = remember(panel) { uuLayout(panel) }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .background(UuKeyColors.Panel)
            .imePadding()
            // 面板内的触摸全部吃掉，不穿透到远控画面
            .pointerInput(Unit) {
                awaitPointerEventScope {
                    while (true) {
                        val event = awaitPointerEvent(PointerEventPass.Final)
                        event.changes.forEach { it.consume() }
                    }
                }
            },
    ) {
        UuInputBar(canType, typing, { typing = it; if (it) clearUnlocked() }, ::finishTyping, onSendText)
        if (!typing) androidx.compose.runtime.key(panel) {
            UuKeyboardView(
                layout = layout,
                shiftOn = shiftOn,
                capsOn = capsOn,
                activeMods = activeMods,
                onKeyDown = onDown,
                onKeyUp = onUp,
            )
        }
    }
}

/** Local composition stays private until the user explicitly sends a committed draft. */
@Composable
private fun UuInputBar(
    canType: Boolean,
    typing: Boolean,
    onFocus: (Boolean) -> Unit,
    finish: () -> Unit,
    send: (String, (Boolean) -> Unit) -> Unit,
) {
    var draft by remember { mutableStateOf(TextFieldValue()) }
    var sending by remember { mutableStateOf(false) }
    var failed by remember { mutableStateOf(false) }
    val tooLong = draft.text.length > 4096 || draft.text.toByteArray().size > 4096
    val ready = canType && !sending && !tooLong && draft.text.isNotEmpty() && draft.composition == null
    Row(Modifier.fillMaxWidth().height(48.dp).padding(horizontal = 10.dp), verticalAlignment = Alignment.CenterVertically) {
        Box(Modifier.weight(1f).height(36.dp).clip(RoundedCornerShape(10.dp))
            .background(Color(0x1FFFFFFF)).border(1.dp, Color(0x33FFFFFF), RoundedCornerShape(10.dp)),
            contentAlignment = Alignment.CenterStart) {
            if (draft.text.isEmpty()) Text(if (canType) "点此使用手机输入法" else "开启远程操作后可输入",
                Modifier.padding(horizontal = 10.dp), color = Color(0xAAFFFFFF), fontSize = 14.sp)
            BasicTextField(
                value = draft,
                onValueChange = { draft = it; failed = false },
                enabled = canType,
                readOnly = sending,
                singleLine = true,
                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Done),
                textStyle = TextStyle(color = OverlayInk, fontSize = 14.sp),
                cursorBrush = SolidColor(OverlayInk),
                modifier = Modifier.fillMaxWidth().onFocusChanged { onFocus(it.isFocused) }.padding(9.dp),
            )
        }
        Text(when {
            tooLong -> "文字过长"
            sending -> "发送中"
            failed -> "重试"
            draft.composition != null -> "请选词"
            else -> "发送"
        }, color = if (ready) Color(0xFF75B8FF) else Color(0xAAFFFFFF), fontSize = 14.sp,
            modifier = Modifier.clickable(enabled = ready) {
                sending = true
                send(draft.text) { ok ->
                    sending = false
                    failed = !ok
                    if (ok) draft = TextFieldValue()
                }
            }.padding(10.dp))
        if (typing) Text("电脑键盘", color = OverlayInk, fontSize = 14.sp,
            modifier = Modifier.clickable { finish() }.padding(8.dp))
    }
}
