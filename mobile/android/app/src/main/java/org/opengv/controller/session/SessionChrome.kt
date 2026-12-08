package org.opengv.controller.session

import android.app.Activity
import android.content.res.ColorStateList
import android.graphics.Color
import android.graphics.Typeface
import android.graphics.drawable.GradientDrawable
import android.graphics.drawable.RippleDrawable
import android.view.Gravity
import android.view.View
import android.widget.Button
import android.widget.HorizontalScrollView
import android.widget.LinearLayout
import android.widget.TextView
import kotlin.math.roundToInt

/** Native accessible chrome; the viewport alone gets the remaining height in portrait or landscape. */
internal class SessionChrome(activity: Activity, leave: () -> Unit, consent: () -> Unit, displays: () -> Unit,
    tap: (Long) -> Unit, wheel: (Long) -> Unit, keys: () -> Unit) {
    val root = LinearLayout(activity).apply { orientation = LinearLayout.VERTICAL; fitsSystemWindows = true }
    val viewport = DesktopViewport(activity)
    private val ink = Color.rgb(24, 52, 66); private val dark = Color.rgb(19, 55, 66)
    private val teal = Color.rgb(10, 101, 92); private val paper = Color.rgb(243, 246, 248)
    private val muted = Color.rgb(218, 228, 232); private val off = Color.rgb(61, 82, 92)
    private val density = activity.resources.displayMetrics.density
    private fun dp(value: Int) = (density * value).roundToInt()
    private fun row() = LinearLayout(root.context).apply { orientation = LinearLayout.HORIZONTAL; gravity = Gravity.CENTER_VERTICAL }
    private fun button(name: String, action: () -> Unit, primary: Boolean = false) = Button(root.context).apply {
        text = name; isAllCaps = false; textSize = 14f; minHeight = dp(48); minimumHeight = dp(48)
        minWidth = dp(52); minimumWidth = dp(52); setPadding(dp(13), dp(4), dp(13), dp(4))
        stateListAnimator = null; backgroundTintList = null
        val states = arrayOf(intArrayOf(-android.R.attr.state_enabled), intArrayOf())
        val fill = ColorStateList(states, intArrayOf(muted, if (primary) teal else Color.WHITE))
        setTextColor(ColorStateList(states, intArrayOf(off, if (primary) Color.WHITE else ink)))
        val shape = GradientDrawable().apply { cornerRadius = dp(9).toFloat(); color = fill }
        background = RippleDrawable(ColorStateList.valueOf(Color.argb(45, 90, 157, 149)), shape, null)
        setOnClickListener { action() }
    }
    private fun slot(weight: Float = 0f) = LinearLayout.LayoutParams(if (weight > 0) 0 else -2, -2, weight).apply {
        marginStart = dp(3); marginEnd = dp(3)
    }
    private val status = TextView(activity).apply {
        textSize = 14f; setTextColor(Color.rgb(205, 235, 230)); accessibilityLiveRegion = View.ACCESSIBILITY_LIVE_REGION_POLITE
    }
    private val consentButton = button("启用控制", consent, true)
    private val displayButton = button("显示屏", displays)
    private val deck = HorizontalScrollView(activity).apply { isHorizontalScrollBarEnabled = true; isFillViewport = false }
    init {
        root.setBackgroundColor(paper)
        val head = row().apply { setBackgroundColor(dark); setPadding(dp(12), dp(6), dp(8), dp(6)) }
        val text = LinearLayout(activity).apply { orientation = LinearLayout.VERTICAL }
        text.addView(TextView(activity).apply {
            this.text = "远程桌面"; textSize = 19f; setTextColor(Color.WHITE); setTypeface(Typeface.DEFAULT, Typeface.BOLD)
            isAccessibilityHeading = true
        })
        text.addView(status); head.addView(text, slot(1f)); head.addView(button("结束", leave).apply { contentDescription = "结束并返回设备列表" }, slot())
        root.addView(head, LinearLayout.LayoutParams(-1, -2))
        root.addView(viewport, LinearLayout.LayoutParams(-1, 0, 1f))
        val actions = row().apply { setPadding(dp(5), dp(4), dp(5), dp(4)) }
        actions.addView(consentButton, slot(1f)); actions.addView(displayButton, slot(1f)); root.addView(actions)
        val tools = row().apply { setPadding(dp(5), 0, dp(5), dp(4)) }
        tools.addView(button("远程键盘", keys).apply { contentDescription = "打开远程键盘，发送英文字母、数字和常用键" }, slot())
        listOf("左键" to 1L, "右键" to 2L, "中键" to 3L).forEach { (name, id) ->
            tools.addView(button(name, { tap(id) }).apply { contentDescription = "在当前指针位置点击$name" }, slot())
        }
        tools.addView(button("上滚", { wheel(120) }).apply { contentDescription = "向上滚动一格" }, slot())
        tools.addView(button("下滚", { wheel(-120) }).apply { contentDescription = "向下滚动一格" }, slot())
        deck.addView(tools); root.addView(deck)
        show("正在准备会话", "等待授权和画面", false, false, false, "显示屏")
    }
    fun show(label: String, cover: String?, eligible: Boolean, controlling: Boolean, canSwitch: Boolean, display: String) {
        if (status.text != label) status.text = label
        viewport.showWaiting(cover)
        val title = if (controlling) "关闭控制" else "启用控制"
        if (consentButton.text != title) consentButton.text = title
        consentButton.isEnabled = eligible; displayButton.isEnabled = canSwitch
        if (displayButton.text != display) displayButton.text = display
        deck.visibility = if (controlling) View.VISIBLE else View.GONE
        viewport.contentDescription = if (controlling)
            "远程桌面。轻点左击，单指拖动，长按右击，双指上下滑动可滚动。可使用远程键盘或实体键盘。" else "远程桌面，只读"
    }
}
