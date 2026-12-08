package org.opengv.controller.session

import android.app.Activity
import android.app.AlertDialog
import android.view.View
import android.widget.Button
import android.widget.CheckBox
import android.widget.LinearLayout
import android.widget.RadioButton
import android.widget.RadioGroup
import android.widget.ScrollView
import android.widget.Space
import android.widget.TextView
import kotlin.math.roundToInt

/** Explicit, individually focusable native keys. No text field, IME, paste, or repeat timer. */
internal fun remoteKeyPad(activity: Activity, onKey: (PadKey, Boolean) -> Unit): AlertDialog.Builder {
    val dialog = AlertDialog.Builder(activity).setTitle("远程键盘").setPositiveButton("完成", null)
    val c = dialog.context
    fun dp(n: Int) = (n * c.resources.displayMetrics.density).roundToInt()
    fun column() = LinearLayout(c).apply { orientation = LinearLayout.VERTICAL }
    fun cell() = LinearLayout.LayoutParams(0, -2, 1f)
    val content = column().apply { setPadding(dp(8), dp(4), dp(8), 0) }
    content.addView(TextView(c).apply { text = "逐键发送；实际字符取决于电脑的键盘布局和输入法。" })
    val tabs = RadioGroup(c).apply { orientation = RadioGroup.HORIZONTAL }
    fun tab(name: String) = RadioButton(c).apply {
        id = View.generateViewId(); text = name; minHeight = dp(48)
        tabs.addView(this, RadioGroup.LayoutParams(0, -2, 1f))
    }.id
    val letters = tab("字母"); val digits = tab("数字"); tab("常用键")
    content.addView(tabs)
    val shift = CheckBox(c).apply { text = "下一字母大写 (Shift)"; minHeight = dp(48) }
    content.addView(shift)
    val grid = column(); content.addView(grid)
    val config = c.resources.configuration
    val keyWidthDp = (48 * config.fontScale.coerceAtLeast(1f)).roundToInt()
    val columns = ((config.screenWidthDp - 64) / keyWidthDp).coerceIn(3, 8)
    val visibleKeys = mutableListOf<Pair<PadKey, Button>>()
    fun label(key: PadKey, button: Button) {
        button.text = key.caption(shift.isChecked)
        button.contentDescription = if (shift.isChecked && key.isLetter) "发送 Shift 加 ${button.text}" else "发送 ${key.spoken}"
    }
    shift.setOnCheckedChangeListener { _, _ -> visibleKeys.forEach { (key, button) -> label(key, button) } }
    tabs.setOnCheckedChangeListener { _, page ->
        visibleKeys.clear(); grid.removeAllViews(); shift.isChecked = false
        shift.visibility = if (page == letters) View.VISIBLE else View.GONE
        val keys = when (page) { letters -> PadKey.letters; digits -> PadKey.digits; else -> PadKey.editing }
        val count = if (page == letters || page == digits) columns else minOf(columns, 4)
        keys.chunked(count).forEach { group ->
            val row = LinearLayout(c).apply { orientation = LinearLayout.HORIZONTAL }
            group.forEach { key ->
                val button = Button(c).apply {
                    isAllCaps = false; textSize = 16f; minWidth = 0; minimumWidth = 0
                    minHeight = dp(48); minimumHeight = dp(48); setPadding(dp(2), 0, dp(2), 0)
                    setOnClickListener { onKey(key, shift.isChecked); shift.isChecked = false }
                }
                visibleKeys.add(key to button); label(key, button); row.addView(button, cell())
            }
            repeat(count - group.size) { row.addView(Space(c), cell()) }
            grid.addView(row)
        }
    }
    tabs.check(letters)
    return dialog.setView(ScrollView(c).apply { addView(content) })
}
