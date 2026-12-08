package org.opengv.controller.session

import android.app.Activity
import android.content.res.ColorStateList
import android.graphics.Color
import android.graphics.drawable.RippleDrawable
import android.view.Gravity
import android.view.View
import android.widget.FrameLayout
import android.widget.LinearLayout

import kotlin.math.max
import kotlin.math.min

/**
 * 「悬浮菜单」样式浮层：贴着 4 格菜单弹出的小列表，当前项打勾并高亮，选中即生效并收起。
 * 位置用菜单的左上角做锚点（对应 §3.1 getFirstItemLocation 的思路），横向与菜单对齐，纵向贴在
 * 菜单上方；越界时先贴边，再让开刘海/状态栏/导航条/输入法，所以窄屏与横屏都不会溢出。
 * 点浮层外部收起（整层 FrameLayout 兜住点按），返回键由 SessionScreen 转给 [SessionChrome.back]。
 */
internal class MenuPicker(private val activity: Activity, private val skin: SessionSkin,
    private val choose: (MenuStyle) -> Unit) {
    val view: FrameLayout = FrameLayout(activity).apply {
        visibility = View.GONE
        isClickable = true          // 浮层外的一次点按只用来收起
        setOnClickListener { close() }
    }
    private val card = LinearLayout(activity)
    private var anchor: View? = null
    private var insets = intArrayOf(0, 0, 0, 0)
    var opened = false
        private set

    init {
        card.orientation = LinearLayout.VERTICAL
        card.background = skin.fill(Color.argb(240, 19, 55, 66), 14)
        card.elevation = skin.dp(12).toFloat()
        card.isClickable = true
        skin.pad(card, 6, 6, 6, 6)
        view.addView(card, FrameLayout.LayoutParams(-2, -2).apply { gravity = Gravity.TOP or Gravity.START })
    }

    fun open(current: MenuStyle, anchor: View) {
        this.anchor = anchor
        fill(current)
        opened = true
        view.visibility = View.VISIBLE
        place()
        card.announceForAccessibility("悬浮菜单，当前 ${current.label}")
    }

    fun close() {
        if (!opened) return
        opened = false; anchor = null
        view.visibility = View.GONE
    }

    /** 刘海、系统栏与输入法的内边距一变，就重新贴一次边。 */
    fun setInsets(left: Int, top: Int, right: Int, bottom: Int) {
        insets = intArrayOf(left, top, right, bottom)
        if (opened) place()
    }

    private fun fill(current: MenuStyle) {
        card.removeAllViews()
        val title = skin.label(12f, skin.pale)
        title.text = "悬浮菜单"
        title.isAccessibilityHeading = true
        skin.pad(title, 10, 4, 10, 4)
        card.addView(title, LinearLayout.LayoutParams(-1, -2))
        for (style in MenuStyle.values()) {
            val row = skin.column()
            row.isClickable = true
            row.minimumHeight = skin.dp(44)
            row.background = RippleDrawable(ColorStateList.valueOf(Color.argb(60, 255, 255, 255)),
                skin.fill(if (style == current) Color.argb(56, 255, 255, 255) else Color.TRANSPARENT, 10), null)
            skin.pad(row, 12, 7, 12, 7)
            val label = skin.label(14f, Color.WHITE)
            label.text = if (style == current) "✓ ${style.label}" else "   ${style.label}"
            row.addView(label, LinearLayout.LayoutParams(-1, -2))
            row.addView(skin.label(11f, skin.pale).apply { text = style.hint }, LinearLayout.LayoutParams(-1, -2))
            row.contentDescription = if (style == current) "${style.label}，${style.hint}，当前"
                else "${style.label}，${style.hint}"
            row.setOnClickListener { choose(style) }
            card.addView(row, LinearLayout.LayoutParams(-1, -2))
        }
    }

    private fun place() {
        val target = anchor ?: return
        val host = target.parent as? View ?: return
        if (host.width <= 0 || host.height <= 0) { view.post { place() }; return }
        card.measure(View.MeasureSpec.makeMeasureSpec(host.width, View.MeasureSpec.AT_MOST),
            View.MeasureSpec.makeMeasureSpec(host.height, View.MeasureSpec.AT_MOST))
        val w = card.measuredWidth; val h = card.measuredHeight
        val gap = skin.dp(6); val edge = skin.dp(8)
        var x = target.left
        var y = target.top - gap - h
        x = min(x, host.width - insets[2] - edge - w)   // 先贴右边缘
        x = max(x, insets[0] + edge)                    // 再贴左边缘（刘海/挖孔在左）
        if (y < insets[1] + edge) {
            // 上方塞不下（横屏或大字号）：翻到菜单下方，仍不够就贴底。
            y = min(target.bottom + gap, host.height - insets[3] - edge - h)
        }
        y = max(y, insets[1] + edge)
        (card.layoutParams as FrameLayout.LayoutParams).apply {
            gravity = Gravity.TOP or Gravity.START
            leftMargin = x; topMargin = y
        }
        card.requestLayout()
    }
}
