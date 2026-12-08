package org.opengv.controller.session

import android.app.Activity
import android.graphics.Color
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.util.TypedValue
import android.view.Gravity
import android.view.View
import android.view.WindowInsets
import android.view.WindowInsetsController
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
 * 画面保持 edge-to-edge，只有控件按真实窗口内边距（displayCutout / systemBars / ime）让开；
 * 菜单在 [IDLE_MS] 无操作后淡出，任一浮层打开时不会被收走。
 */
internal class SessionChrome(private val activity: Activity, val actions: SessionActions,
    /** 需要露面的浮层（文本面板、密码、键盘、重连卡片）是否正在显示。 */
    private val panelOpen: () -> Boolean = { false }) {
    private val skin = SessionSkin(activity)
    val root = FrameLayout(activity)
    val viewport = DesktopViewport(activity)

    private val head = skin.row()
    private val title = skin.label(19f, Color.WHITE, bold = true)
    private val status = skin.label(14f, skin.pale).apply { accessibilityLiveRegion = View.ACCESSIBILITY_LIVE_REGION_POLITE }
    private val leaveButton = skin.button("结束") { actions.leave() }
    private val menu = SessionMenu(activity, skin)
    private val picker = MenuPicker(activity, skin, ::chooseStyle)
    private val centre: ControlCenter = ControlCenter(activity, skin, { openCentre(false) }) { id -> actions.togglePin(id) }

    private val ui = Handler(Looper.getMainLooper())
    private val idle = Runnable { if (!holdsMenu()) hideMenu() }
    private var insets = intArrayOf(-1, -1, -1, -1)
    private var current: ChromeState? = null
    private var style = MenuPreference.style
    private var menuShown = true
    private var timerStarted = false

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
        root.addView(picker.view, FrameLayout.LayoutParams(-1, -1))
        root.addView(centre.view, FrameLayout.LayoutParams(-1, -1))
        menu.onTouch = { wake() }
    }

    /** Called once the window is attached: decorate edge to edge, then inset the two layers. */
    fun attachWindow() {
        if (Build.VERSION.SDK_INT >= 30) {
            val window = activity.window
            window.setDecorFitsSystemWindows(false)
            // 系统栏保持可见但透明、图标取反色：画面铺到栏下，控件自己让开，全程不切换栏的可见性，布局不跳。
            window.statusBarColor = Color.TRANSPARENT
            window.navigationBarColor = Color.TRANSPARENT
            lightSystemBarIcons(false)
            root.fitsSystemWindows = false
            root.setOnApplyWindowInsetsListener { _, windowInsets ->
                val bars = windowInsets.getInsets(
                    WindowInsets.Type.systemBars() or WindowInsets.Type.displayCutout())
                val ime = windowInsets.getInsets(WindowInsets.Type.ime())
                applyInsets(bars.left, bars.top, bars.right, max(bars.bottom, ime.bottom))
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
            val window = activity.window
            window.setDecorFitsSystemWindows(true)
            window.statusBarColor = themeColor(android.R.attr.statusBarColor)
            window.navigationBarColor = themeColor(android.R.attr.navigationBarColor)
            lightSystemBarIcons(true)
        }
        root.fitsSystemWindows = true
        applyInsets(0, 0, 0, 0)
        ui.removeCallbacks(idle)
        picker.close()
        menu.view.animate().cancel()
        menu.view.alpha = 1f
        menu.view.visibility = View.VISIBLE
        menuShown = true
    }

    /** 主题里原本的栏色：会话结束后原样还回去，不写死颜色。 */
    private fun themeColor(attr: Int): Int {
        val value = TypedValue()
        if (!activity.theme.resolveAttribute(attr, value, true)) return Color.TRANSPARENT
        return if (value.resourceId != 0) activity.getColor(value.resourceId) else value.data
    }

    /** 深色画面配浅色图标；离开会话时按主题的浅色栏取回深色图标。 */
    private fun lightSystemBarIcons(light: Boolean) {
        if (Build.VERSION.SDK_INT < 30) return
        val controller = activity.window.insetsController ?: return
        val mask = WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS or
            WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS
        controller.setSystemBarsAppearance(if (light) mask else 0, mask)
    }

    private fun applyInsets(left: Int, top: Int, right: Int, bottom: Int) {
        if (insets[0] == left && insets[1] == top && insets[2] == right && insets[3] == bottom) return
        insets = intArrayOf(left, top, right, bottom)
        // root 不再整体内缩：画面保持 edge-to-edge，只有控件让开刘海与系统栏。
        head.setPadding(skin.dp(14) + left, top + skin.dp(8), skin.dp(10) + right, skin.dp(6))
        (menu.view.layoutParams as FrameLayout.LayoutParams).apply {
            leftMargin = max(skin.dp(10), left + skin.dp(10))
            rightMargin = max(skin.dp(10), right + skin.dp(10))
            bottomMargin = max(skin.dp(14), bottom + skin.dp(8))
        }
        menu.view.requestLayout()
        centre.setInsets(left, top, right, bottom)
        picker.setInsets(left, top, right, bottom)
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
        val all = cells(state)
        val grid = if (style == MenuStyle.FULL) all else all.take(1)
        val pinned = if (style == MenuStyle.FULL) {
            state.sections
                .flatMap { it.rows }
                .filter { it.id in state.pinned && it.action != null }
                .map { MenuCell(it.title, it.enabled, "${it.title}，${it.value}", it.action) }
        } else emptyList()
        menu.render(grid, MenuCell("菜单", true, "悬浮菜单样式，当前${style.label}", ::openPicker), pinned)
        centre.render(state.sections, state.pinned)
        if (!timerStarted) {
            timerStarted = true
            if (style == MenuStyle.HIDDEN) hideMenu() else wake()
        }
    }

    fun openCentre(open: Boolean) {
        if (open) picker.close()
        centre.open(open)
        wake()
    }

    fun announce(text: String) { root.announceForAccessibility(text) }

    /**
     * 画面上的一次按下：任何按到画面上的手势都算一次操作，顺带把菜单唤回来。
     * 返回 true 表示这次按下只用来唤出菜单、不转发给被控端 —— 只有「菜单本来是收起的、且
     * 手指是从左/底边带滑进来」这种纯唤出手势才吞掉；画面中间的轻点照常转发，点一下就是点一下。
     */
    fun touchPicture(edge: Boolean): Boolean {
        val hidden = !menuShown
        wake()
        return hidden && edge
    }

    /** 返回键先收样式浮层；true 表示这次返回已被浮层吃掉，不结束会话。 */
    fun back(): Boolean {
        if (!picker.opened) return false
        picker.close()
        wake()
        return true
    }

    /** 任一次操作：保证菜单看得见，并把 [IDLE_MS] 的计时重新起算。 */
    fun wake() {
        if (!menuShown) showMenu()
        schedule()
    }

    private fun schedule() {
        ui.removeCallbacks(idle)
        ui.postDelayed(idle, IDLE_MS)
    }

    /** 浮层打开期间绝不能把菜单抽走：控制中心、样式浮层、文本/密码/重连对话框都算。 */
    private fun holdsMenu() = picker.opened || centre.opened || panelOpen()

    private fun showMenu() {
        menuShown = true
        menu.view.animate().cancel()
        menu.view.alpha = 0f
        menu.view.visibility = View.VISIBLE
        menu.view.animate().alpha(1f).setDuration(FADE_MS).start()
    }

    private fun hideMenu() {
        if (!menuShown) return
        menuShown = false
        menu.view.animate().cancel()
        menu.view.animate().alpha(0f).setDuration(FADE_MS).withEndAction {
            if (!menuShown) menu.view.visibility = View.GONE
        }.start()
    }

    private fun openPicker() {
        wake()                                  // 浮层贴着菜单出现，菜单得先在
        picker.open(style, menu.view)
        schedule()
    }

    /** 幂等：同一档位只收起浮层，不重排格位、不重发任何边。 */
    private fun chooseStyle(next: MenuStyle) {
        picker.close()
        if (next != style) {
            style = next
            MenuPreference.style = next
            current?.let { render(it) }
            announce("悬浮菜单已改为${next.label}")
        }
        if (style == MenuStyle.HIDDEN) hideMenu() else wake()
    }

    private fun cells(state: ChromeState): List<MenuCell> {
        val operate = MenuCell("操作", true, "打开控制中心", { openCentre(true) })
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

    private companion object {
        /** 无操作多久把悬浮菜单淡出；§9 P0-7 要求自动隐藏，这里取 4s。 */
        const val IDLE_MS = 4_000L
        const val FADE_MS = 140L
    }
}
