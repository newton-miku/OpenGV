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
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusProperties
import androidx.compose.ui.focus.focusRequester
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
 * 宿主把它铺满宽度放在屏幕底部、60dp 工具条之上；高度自适应（输入区 44dp + 键盘区 252dp * 缩放），
 * 不画标题栏 / 关闭按钮 / 圆角卡片。
 *
 * 按键事件按 UU 拆成按下 / 抬起：按下发 [onKeyDown]，抬起发 [onKeyUp]，参数是 Windows VK + Mods 标志位
 * （宿主按「按下顺序 down、松开逆序 up」把标志位展开成真实的修饰键事件）。
 */
@Composable
fun KeyboardPanel(
    onSendText: (String, String) -> Unit,
    onKeyDown: (Int, Int) -> Unit,
    onKeyUp: (Int, Int) -> Unit,
    onClose: () -> Unit,
) {
    var panel by remember { mutableStateOf(UuPanel.MAIN) }
    var capsOn by remember { mutableStateOf(false) }
    val modStates = remember { mutableStateMapOf<Int, UuModState>() }
    var pressPrev by remember { mutableStateOf(UuModState.NONE) }
    var pressMods by remember { mutableStateOf(0) }
    var text by remember { mutableStateOf("") }
    var sent by remember { mutableStateOf("") }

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
        val once = modStates.filterValues { it == UuModState.ONCE }.keys.toList()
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
                // 记下按下前的状态：抬起时没有上滑、而原本就生效，则这次轻点把它清掉。
                pressPrev = stateOf(key.code)
                if (pressPrev == UuModState.NONE) modStates[key.code] = UuModState.ONCE
            }
            key.code == UuVk.CAPS -> {
                capsOn = !capsOn
                pressMods = 0
                onKeyDown(UuVk.vk(UuVk.CAPS), 0)
            }
            else -> {
                val vk = UuVk.vk(key.code)
                if (vk >= 0) {
                    var m = currentMods()
                    if (key.shiftRequired) m = m or Mods.SHIFT
                    pressMods = m
                    onKeyDown(vk, m)
                }
            }
        }
    }

    val onUp: (UuKey, Boolean) -> Unit = { key, swiped ->
        when {
            key.code == UuVk.HIDE || key.code == UuVk.SYMBOL || key.code == UuVk.MORE -> Unit
            key.style == UuKeyStyle.DISABLED || key.code == 0 -> Unit
            UuVk.isModifier(key.code) -> {
                val next = when {
                    swiped -> UuModState.LOCKED
                    pressPrev != UuModState.NONE -> UuModState.NONE
                    else -> UuModState.ONCE
                }
                if (next == UuModState.NONE) modStates.remove(key.code) else modStates[key.code] = next
            }
            key.code == UuVk.CAPS -> onKeyUp(UuVk.vk(UuVk.CAPS), 0)
            else -> {
                val vk = UuVk.vk(key.code)
                if (vk >= 0) {
                    onKeyUp(vk, pressMods)
                    clearUnlocked()
                }
            }
        }
    }

    val onTextChange: (String) -> Unit = { value ->
        val old = sent
        text = value
        var i = 0
        val limit = minOf(old.length, value.length)
        while (i < limit && old[i] == value[i]) i++
        val removed = old.substring(i)
        val added = value.substring(i)
        when {
            removed.isEmpty() && added.isEmpty() -> Unit
            // 纯删除：oldText = 被删字符，newText = ""，宿主会发对应次数的退格
            added.isEmpty() -> onSendText(removed, "")
            else -> onSendText(old, value)
        }
        sent = value
    }

    val activeMods = modStates.filterValues { it != UuModState.NONE }.keys
    // UU 的按键标签只跟 Shift 走，Caps 只影响 Caps 键自己的选中态。
    val shiftOn = stateOf(UuVk.SHIFT) != UuModState.NONE
    val layout = remember(panel) { uuLayout(panel) }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .background(UuKeyColors.Panel)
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
        UuInputBar(text = text, onChange = onTextChange)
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

/** 中文输入区：点一下才聚焦并弹系统输入法（UU 同样如此），避免面板一打开就抢焦点、拉出系统导航栏盖住右侧工具条。 */
@Composable
private fun UuInputBar(text: String, onChange: (String) -> Unit) {
    val focusRequester = remember { FocusRequester() }
    var imeOn by remember { mutableStateOf(false) }
    LaunchedEffect(imeOn) { if (imeOn) focusRequester.requestFocus() }
    Box(
        modifier = Modifier
            .fillMaxWidth()
            .height(44.dp)
            .padding(horizontal = 12.dp, vertical = 6.dp)
            .clip(RoundedCornerShape(10.dp))
            .background(Color(0x1FFFFFFF))
            .border(1.dp, Color(0x33FFFFFF), RoundedCornerShape(10.dp))
            .padding(horizontal = 12.dp),
        contentAlignment = Alignment.CenterStart,
    ) {
        if (text.isEmpty()) {
            Text("在此输入，直接发给被控电脑", color = Color(0x66FFFFFF), fontSize = 14.sp)
        }
        BasicTextField(
            value = text,
            onValueChange = onChange,
            singleLine = true,
            textStyle = TextStyle(color = OverlayInk, fontSize = 14.sp),
            cursorBrush = SolidColor(OverlayInk),
            modifier = Modifier
                .fillMaxWidth()
                .focusRequester(focusRequester)
                .focusProperties { canFocus = imeOn }
                .clickable { imeOn = true },
        )
    }
}
