package org.opengv.controller.session

import android.app.Activity
import android.content.res.ColorStateList
import android.graphics.Color
import android.graphics.drawable.GradientDrawable
import android.graphics.drawable.RippleDrawable
import android.view.Gravity
import android.view.View
import android.widget.LinearLayout
import android.widget.TextView

/** One floating cell: label, whether it can be pressed right now, and why. */
internal data class MenuCell(
    val label: String,
    val enabled: Boolean,
    val hint: String,
    val action: (() -> Unit)?,
)

/**
 * §3.1 ScreenMenuToolbar, reduced to what M1 can honour: 格 1 恒为「操作」（控制中心），
 * the remaining 格位 follow the control mode. 置顶行以小胶囊排在格位上方，与「在【操作】
 * 顶部快捷栏显示」同义。
 */
internal class SessionMenu(private val activity: Activity, private val skin: SessionSkin) {
    val view = LinearLayout(activity).apply { orientation = LinearLayout.VERTICAL }
    private val chips = skin.row()
    private val cells = skin.row()
    private var signature = ""

    init {
        view.background = skin.fill(Color.argb(222, 19, 55, 66), 14)
        skin.pad(view, 4, 4, 4, 4)
        view.addView(chips, LinearLayout.LayoutParams(-1, -2))
        view.addView(cells, LinearLayout.LayoutParams(-1, -2))
        chips.visibility = View.GONE
    }

    fun render(grid: List<MenuCell>, pinned: List<MenuCell>) {
        val key = grid.joinToString("|") { "${it.label}:${it.enabled}" } + "#" +
            pinned.joinToString("|") { "${it.label}:${it.enabled}" }
        if (key == signature) return
        signature = key
        chips.removeAllViews()
        chips.visibility = if (pinned.isEmpty()) View.GONE else View.VISIBLE
        pinned.forEach { chip -> chips.addView(pill(chip), skin.slot()) }
        cells.removeAllViews()
        grid.forEach { cell -> cells.addView(cellView(cell), skin.slot(1f)) }
    }

    private fun pill(cell: MenuCell) = TextView(activity).apply {
        text = cell.label
        textSize = 12f
        gravity = Gravity.CENTER
        minHeight = skin.dp(32); minimumHeight = skin.dp(32)
        skin.pad(this, 10, 4, 10, 4)
        val states = arrayOf(intArrayOf(-android.R.attr.state_enabled), intArrayOf())
        setTextColor(ColorStateList(states, arrayOf(Color.rgb(132, 152, 160), skin.pale) as IntArray))
        background = RippleDrawable(ColorStateList.valueOf(Color.argb(60, 255, 255, 255)),
            skin.fill(Color.argb(34, 255, 255, 255), 12), null)
        isEnabled = cell.enabled && cell.action != null
        contentDescription = cell.hint
        if (isEnabled) setOnClickListener { cell.action?.invoke() }
    }

    private fun cellView(cell: MenuCell) = TextView(activity).apply {
        text = cell.label
        textSize = 13f
        gravity = Gravity.CENTER
        minHeight = skin.dp(48); minimumHeight = skin.dp(48)
        skin.pad(this, 6, 8, 6, 8)
        val states = arrayOf(intArrayOf(-android.R.attr.state_enabled), intArrayOf())
        setTextColor(ColorStateList(states, arrayOf(Color.rgb(132, 152, 160), Color.WHITE) as IntArray))
        background = RippleDrawable(ColorStateList.valueOf(Color.argb(60, 255, 255, 255)),
            GradientDrawable().apply { cornerRadius = skin.dp(10).toFloat(); setColor(Color.argb(30, 255, 255, 255)) }, null)
        isEnabled = cell.enabled && cell.action != null
        contentDescription = cell.hint
        if (isEnabled) setOnClickListener { cell.action?.invoke() }
    }
}