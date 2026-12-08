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
import android.widget.LinearLayout
import android.widget.TextView
import kotlin.math.roundToInt

/** One palette and one widget factory so every session surface stays visually identical. */
internal class SessionSkin(private val activity: Activity) {
    val ink = Color.rgb(24, 52, 66)
    val dark = Color.rgb(19, 55, 66)
    val teal = Color.rgb(10, 101, 92)
    val paper = Color.rgb(243, 246, 248)
    val muted = Color.rgb(218, 228, 232)
    val off = Color.rgb(61, 82, 92)
    val pale = Color.rgb(205, 235, 230)
    private val density = activity.resources.displayMetrics.density

    fun dp(value: Int): Int = (density * value).roundToInt()
    fun row() = LinearLayout(activity).apply { orientation = LinearLayout.HORIZONTAL; gravity = Gravity.CENTER_VERTICAL }
    fun column() = LinearLayout(activity).apply { orientation = LinearLayout.VERTICAL }
    fun label(size: Float, color: Int, bold: Boolean = false) = TextView(activity).apply {
        textSize = size
        setTextColor(color)
        if (bold) setTypeface(Typeface.DEFAULT, Typeface.BOLD)
    }
    fun fill(color: Int, radius: Int) = GradientDrawable().apply { cornerRadius = dp(radius).toFloat(); setColor(color) }
    fun pad(view: View, left: Int, top: Int, right: Int, bottom: Int) { view.setPadding(dp(left), dp(top), dp(right), dp(bottom)) }

    /** 48dp touch target, three-state colours (见 §3.1 的 d/e/f 三态), no elevation. */
    fun button(name: String, primary: Boolean = false, action: () -> Unit): Button = Button(activity).apply {
        text = name
        isAllCaps = false
        textSize = 14f
        minHeight = dp(48); minimumHeight = dp(48); minWidth = dp(52); minimumWidth = dp(52)
        setPadding(dp(13), dp(4), dp(13), dp(4))
        stateListAnimator = null
        backgroundTintList = null
        val states = arrayOf(intArrayOf(-android.R.attr.state_enabled), intArrayOf())
        setTextColor(ColorStateList(states, intArrayOf(off, if (primary) Color.WHITE else ink)))
        val shape = GradientDrawable().apply {
            cornerRadius = dp(9).toFloat()
            color = ColorStateList(states, intArrayOf(muted, if (primary) teal else Color.WHITE))
        }
        background = RippleDrawable(ColorStateList.valueOf(Color.argb(45, 90, 157, 149)), shape, null)
        setOnClickListener { action() }
    }

    fun slot(weight: Float = 0f) = LinearLayout.LayoutParams(if (weight > 0f) 0 else -2, -2, weight).apply {
        marginStart = dp(3); marginEnd = dp(3)
    }
}