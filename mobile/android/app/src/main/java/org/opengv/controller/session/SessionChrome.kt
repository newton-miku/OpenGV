package org.opengv.controller.session

import android.app.Activity
import android.graphics.Color
import android.os.Build
import android.view.Gravity
import android.view.View
import android.view.WindowInsets
import android.widget.FrameLayout
import android.widget.LinearLayout

import kotlin.math.max

/** Everything the chrome can ask the orchestrator to do; the chrome never talks to the wire itself. */
internal interface SessionActions {
    fun leave()
    fun chooseConsent()
    fun chooseQuality()
    fun chooseFrameRate()
    fun switchDisplay(index: Long)
    fun keyboard()
    fun showDesktop()
    fun allWindows()
    fun togglePin(id: String)
}

/** §3.1 的 mode，本阶段只实现桌面控制 / 带声音 / 仅控制中心三种。 */
internal enum class MenuMode { DESKTOP, AUDIO, CONTROL_CENTER }

internal data class ChromeState(
    val label: String,
    val cover: String?,
    val controlling: Boolean,
    val mode: MenuMode,
    val sections: List<ControlSection>,
    val pinned: Set<String>,
)

/**
 * The session surface, in the two layers §3 asks for: a 4 格悬浮菜单（首格恒为「操作」）
 * floating over the picture, and the 控制中心 as a single-entry 分区行列表 behind it.
 * Both layers avoid the cutout and the navigation bar through real window insets.
 */
internal class SessionChrome(private val activity: Activity, val actions: SessionActions) {
    private val skin = SessionSkin(activity)
    val root = FrameLayout(activity)
    val viewport = DesktopViewport(activity)

    private val head = skin.row()
    private val title = skin.label(19f, Color.WHITE, bold = true)
    private val status = skin.label(14f, skin.pale).apply { accessibilityLiveRegion = View.ACCESSIBILITY_LIVE_REGION_POLITE }
    private val leaveButton = skin.button("结束") { actions.leave() }
    private val menu = SessionMenu(activity, skin)
    private val centre: ControlCenter = ControlCenter(activity, skin, { openCentre(false) }) { id -> actions.togglePin(id) }

    private var insets = intArrayOf(0, 0, 0, 0)
    private var current: ChromeState? = null

    init {
        root.setBackgroundColor(skin.ink)
        root.fitsSystemWindows = true

        val column = skin.column()
        column.addView(head, LinearLayout.LayoutParams(-1, -2))
        column.addView(viewport, LinearLayout.LayoutParams(-1, 0, 1f))
        root.addView(column, FrameLayout.LayoutParams(-1, -1))

        head.setBackgroundColor(skin.dark)
        head.setPadding(skin.dp(14), skin.dp(8), skin.dp(10), skin.dp(6))
        title.text = "远程桌面"
        status.text = "正在连接"
        head.addView(title, skin.slot())
        head.addView(status, skin.slot(1f))
        head.addView(leaveButton, skin.slot())

        root.addView(menu.view, FrameLayout.LayoutParams(-1, -2, Gravity.BOTTOM).apply {
            leftMargin = skin.dp(10)
            rightMargin = skin.dp(10)
            bottomMargin = skin.dp(14)
        })
        root.addView(centre.view, FrameLayout.LayoutParams(-1, -1))
    }

    /** Called once the window is attached: decorate edge to edge, then inset the two layers. */
    fun attachWindow() {
        if (Build.VERSION.SDK_INT >= 30) {
            activity.window.setDecorFitsSystemWindows(false)
            root.fitsSystemWindows = false
            root.setOnApplyWindowInsetsListener { _, windowInsets ->
                val bars = windowInsets.getInsets(
                    WindowInsets.Type.systemBars() or WindowInsets.Type.displayCutout())
                applyInsets(bars.left, bars.top, bars.right, bars.bottom)
                windowInsets
            }
        } else {
            // API 29: no WindowInsets.Type; fitsSystemWindows keeps every layer inside the bars.
            root.fitsSystemWindows = true
        }
        root.requestApplyInsets()
    }

    /** Undo [attachWindow] so the next screen inherits the app's normal layout. */
    fun restoreSystemBars() {
        if (Build.VERSION.SDK_INT >= 30) {
            root.setOnApplyWindowInsetsListener(null)
            activity.window.setDecorFitsSystemWindows(true)
        }
        root.fitsSystemWindows = true
        applyInsets(0, 0, 0, 0)
    }

    private fun applyInsets(left: Int, top: Int, right: Int, bottom: Int) {
        if (insets[0] == left && insets[1] == top && insets[2] == right && insets[3] == bottom) return
        insets = intArrayOf(left, top, right, bottom)
        root.setPadding(left, 0, right, 0)
        head.setPadding(skin.dp(14), top + skin.dp(8), skin.dp(10), skin.dp(6))
        (menu.view.layoutParams as FrameLayout.LayoutParams).apply {
            bottomMargin = max(skin.dp(14), bottom + skin.dp(8))
        }
        menu.view.requestLayout()
        centre.setBottomInset(bottom)
    }

    fun render(state: ChromeState) {
        current = state
        status.text = state.label
        viewport.showWaiting(state.cover)
        viewport.contentDescription = if (state.controlling) {
            "远程桌面画面，轻点左击，拖动移动指针，长按右击，双指滚动"
        } else {
            "远程桌面画面，只读"
        }
        val grid = cells(state)
        val pinned = state.sections
            .flatMap { it.rows }
            .filter { it.id in state.pinned && it.action != null }
            .map { MenuCell(it.title, it.enabled, "${it.title}，${it.value}", it.action) }
        menu.render(grid, pinned)
        centre.render(state.sections, state.pinned)
    }

    fun openCentre(open: Boolean) = centre.open(open)

    fun announce(text: String) { root.announceForAccessibility(text) }

    private fun cells(state: ChromeState): List<MenuCell> {
        val operate = MenuCell("操作", true, "打开控制中心", { centre.open(true) })
        val keyboard = MenuCell("键盘", state.controlling,
            if (state.controlling) "打开远程键盘" else "启用控制后才能发送按键",
            if (state.controlling) ({ actions.keyboard() }) else null)
        return when (state.mode) {
            MenuMode.CONTROL_CENTER -> listOf(operate)
            MenuMode.AUDIO -> listOf(
                operate,
                MenuCell("声音", false, "被控端声音回传将在下一阶段接入", null),
                keyboard)
            MenuMode.DESKTOP -> listOf(
                operate,
                keyboard,
                MenuCell("显示桌面", state.controlling,
                    if (state.controlling) "最小化被控端所有窗口" else "启用控制后才能操作对方桌面",
                    if (state.controlling) ({ actions.showDesktop() }) else null),
                MenuCell("所有窗口", state.controlling,
                    if (state.controlling) "查看被控端打开的窗口" else "启用控制后才能操作对方桌面",
                    if (state.controlling) ({ actions.allWindows() }) else null))
        }
    }
}