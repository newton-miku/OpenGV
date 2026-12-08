package org.opengv.controller.home

import android.app.Activity
import android.content.Context
import android.content.res.ColorStateList
import android.graphics.Color
import android.graphics.Typeface
import android.graphics.drawable.GradientDrawable
import android.graphics.drawable.RippleDrawable
import android.text.InputFilter
import android.text.InputType
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.view.inputmethod.EditorInfo
import android.view.inputmethod.InputMethodManager
import android.widget.Button
import android.widget.EditText
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import kotlin.math.min
import kotlin.math.roundToInt

/** Small, native control kit: scalable text, real labels, no fixed-height forms or credential view state. */
internal class HomeViews(private val activity: Activity) {
    private val ink = Color.rgb(24, 52, 66)
    private val mute = Color.rgb(65, 90, 102)
    private val teal = Color.rgb(10, 101, 92)
    private val sea = Color.rgb(212, 238, 233)
    private val line = Color.rgb(203, 216, 221)
    private val paper = Color.rgb(243, 246, 248)
    private val white = Color.WHITE
    private val match = ViewGroup.LayoutParams.MATCH_PARENT
    private val wrap = ViewGroup.LayoutParams.WRAP_CONTENT
    private val secrets = mutableListOf<EditText>()
    fun dp(n: Int) = (n * activity.resources.displayMetrics.density).roundToInt()
    private fun shape(color: Int, radius: Int, edge: Int? = null) = GradientDrawable().apply {
        cornerRadius = dp(radius).toFloat(); setColor(color); if (edge != null) setStroke(dp(1), edge)
    }
    private fun block(p: Int = 0) = LinearLayout(activity).apply {
        orientation = LinearLayout.VERTICAL; setPadding(dp(p), dp(p), dp(p), dp(p))
    }
    fun stack(parent: LinearLayout, view: View, gap: Int = 0) {
        parent.addView(view, LinearLayout.LayoutParams(match, wrap).apply { topMargin = dp(gap) })
    }
    fun clear() {
        secrets.forEach { it.text?.clear() }; secrets.clear()
        activity.currentFocus?.windowToken?.let { token ->
            activity.getSystemService(InputMethodManager::class.java)?.hideSoftInputFromWindow(token, 0)
        }
    }

    fun page(kicker: String, title: String, description: String): LinearLayout {
        clear()
        val scroll = ScrollView(activity).apply {
            isFillViewport = true; setBackgroundColor(paper); isSaveEnabled = false
            importantForAutofill = View.IMPORTANT_FOR_AUTOFILL_NO_EXCLUDE_DESCENDANTS
        }
        val frame = FrameLayout(activity)
        val body = object : LinearLayout(activity) {
            override fun onMeasure(widthMeasureSpec: Int, heightMeasureSpec: Int) {
                val width = min(MeasureSpec.getSize(widthMeasureSpec), dp(640))
                super.onMeasure(MeasureSpec.makeMeasureSpec(width, MeasureSpec.EXACTLY), heightMeasureSpec)
            }
        }.apply {
            orientation = LinearLayout.VERTICAL; setPadding(dp(16), dp(18), dp(16), dp(30))
            isFocusableInTouchMode = true; descendantFocusability = ViewGroup.FOCUS_BEFORE_DESCENDANTS
        }
        frame.addView(body, FrameLayout.LayoutParams(match, wrap, Gravity.TOP or Gravity.CENTER_HORIZONTAL))
        scroll.addView(frame); activity.setContentView(scroll); body.requestFocus()
        val hero = block(20).apply { background = shape(ink, 20) }
        stack(body, hero)
        val mark = text("OpenGV  /  $kicker", 13, Color.rgb(167, 226, 215), true)
        mark.letterSpacing = 0.04f; stack(hero, mark)
        stack(hero, text(title, 29, white, true).apply { isAccessibilityHeading = true }, 10)
        stack(hero, text(description, 15, Color.rgb(215, 231, 235)), 6)
        return body
    }

    fun card(parent: LinearLayout, title: String, description: String = ""): LinearLayout {
        val card = block(18).apply { background = shape(white, 16, line) }; stack(parent, card, 12)
        stack(card, text(title, 19, ink, true).apply { isAccessibilityHeading = true })
        if (description.isNotBlank()) paragraph(card, description)
        return card
    }
    private fun text(value: String, size: Int, color: Int, bold: Boolean = false) = TextView(activity).apply {
        text = value; textSize = size.toFloat(); setTextColor(color)
        if (bold) setTypeface(Typeface.DEFAULT, Typeface.BOLD)
        setLineSpacing(dp(2).toFloat(), 1f)
    }
    fun paragraph(parent: LinearLayout, value: String, gap: Int = 5) = stack(parent, text(value, 15, mute), gap)
    fun tag(parent: LinearLayout, value: String) = stack(parent, text(value, 14, teal, true), 7)
    fun note(parent: LinearLayout, value: String) {
        if (value.isBlank()) return
        stack(parent, text(value, 15, ink, true).apply {
            background = shape(sea, 12); setPadding(dp(14), dp(12), dp(14), dp(12))
            accessibilityLiveRegion = View.ACCESSIBILITY_LIVE_REGION_POLITE
        }, 10)
    }

    fun field(parent: LinearLayout, label: String, hintText: String, type: Int, limit: Int,
              value: String = "", secret: Boolean = false): EditText {
        val input = EditText(activity).apply {
            id = View.generateViewId(); isSaveEnabled = false; importantForAutofill = View.IMPORTANT_FOR_AUTOFILL_NO
            setSingleLine(true)
            inputType = if (type and InputType.TYPE_MASK_CLASS == InputType.TYPE_CLASS_TEXT) type or InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS else type
            if (secret) transformationMethod = android.text.method.PasswordTransformationMethod.getInstance()
            textSize = 16f; hint = hintText; setTextColor(ink); setHintTextColor(mute)
            imeOptions = EditorInfo.IME_FLAG_NO_PERSONALIZED_LEARNING or EditorInfo.IME_FLAG_NO_EXTRACT_UI or EditorInfo.IME_ACTION_NEXT
            // Keep an overflow margin for policy validation; never silently submit a valid prefix of a pasted ID/secret.
            filters = arrayOf(InputFilter.LengthFilter(limit + 8)); minHeight = dp(48)
            setPadding(dp(12), dp(9), dp(12), dp(9)); background = shape(paper, 10, line)
            if (!secret) setText(value)
        }
        stack(parent, text(label, 15, ink, true).apply { labelFor = input.id }, 14)
        stack(parent, input, 5); if (secret) secrets += input
        return input
    }

    fun done(input: EditText, action: () -> Unit) {
        input.imeOptions = (input.imeOptions and EditorInfo.IME_MASK_ACTION.inv()) or EditorInfo.IME_ACTION_DONE
        input.setOnEditorActionListener { _, id, _ -> if (id == EditorInfo.IME_ACTION_DONE) { action(); true } else false }
    }
    fun error(input: EditText, message: String) { input.requestFocus(); input.error = message }
    fun action(parent: LinearLayout, name: String, primary: Boolean = false, label: String? = null, run: () -> Unit) {
        val base = if (primary) teal else Color.rgb(232, 242, 242)
        stack(parent, Button(activity).apply {
            text = name; isAllCaps = false; textSize = 16f; setTextColor(if (primary) white else ink)
            contentDescription = label; setTypeface(Typeface.DEFAULT, Typeface.BOLD); minHeight = dp(48)
            setPadding(dp(12), dp(10), dp(12), dp(10)); stateListAnimator = null; backgroundTintList = null
            background = RippleDrawable(ColorStateList.valueOf(Color.argb(45, 90, 157, 149)), shape(base, 11), null)
            setOnClickListener { run() }
        }, 10)
    }
}
