package org.opengv.controller.session

import android.app.Activity
import android.content.res.ColorStateList
import android.graphics.Color
import android.graphics.drawable.RippleDrawable
import android.view.Gravity
import android.view.View
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.ScrollView

/** One line of the control center: 图标位（本阶段用分区标题代替）+ 标题 + 行尾现值 + 箭头。 */
internal data class ControlRow(
    val id: String,
    val title: String,
    val value: String,
    val note: String? = null,
    val enabled: Boolean = true,
    val pinnable: Boolean = false,
    val action: (() -> Unit)? = null,
)

internal data class ControlSection(val title: String, val rows: List<ControlRow>) {
    fun signature() = title + rows.joinToString("|") {
        "${it.id}:${it.title}:${it.value}:${it.note}:${it.enabled}:${it.pinnable}"
    }
}

/**
 * §3.2: 控制中心是一个可滚动分区行列表，不是 tab、不是二级菜单。行尾显示现值，
 * 长按可把高频行置顶到悬浮菜单旁（对应「在【操作】顶部快捷栏显示」）。
 */
internal class ControlCenter(private val activity: Activity, private val skin: SessionSkin,
    private val close: () -> Unit, private val pin: (String) -> Unit) {
    val view = FrameLayout(activity)
    private val scrim = View(activity)
    private val sheet = LinearLayout(activity)
    private val content = LinearLayout(activity)
    private val scroll = ScrollView(activity)
    private var signature = ""
    var opened = false
        private set

    init {
        scrim.setBackgroundColor(Color.argb(168, 10, 26, 32))
        scrim.isClickable = true
        scrim.setOnClickListener { close() }
        view.addView(scrim, FrameLayout.LayoutParams(-1, -1))

        sheet.orientation = LinearLayout.VERTICAL
        sheet.background = skin.fill(skin.paper, 18)
        sheet.elevation = skin.dp(14).toFloat()
        val header = skin.row()
        skin.pad(header, 16, 10, 8, 6)
        header.addView(skin.label(18f, skin.ink, bold = true).apply {
            text = "控制中心"
            isAccessibilityHeading = true
        }, skin.slot(1f))
        header.addView(skin.button("关闭") { close() }.apply { contentDescription = "关闭控制中心" }, skin.slot())
        sheet.addView(header, LinearLayout.LayoutParams(-1, -2))

        content.orientation = LinearLayout.VERTICAL
        skin.pad(content, 10, 0, 10, 18)
        scroll.addView(content)
        scroll.isVerticalScrollBarEnabled = true
        sheet.addView(scroll, LinearLayout.LayoutParams(-1, 0, 1f))

        val height = (activity.resources.displayMetrics.heightPixels * 0.72f).toInt()
        view.addView(sheet, FrameLayout.LayoutParams(-1, height, Gravity.BOTTOM))
        view.visibility = View.GONE
    }

    /** Keep the last row clear of the gesture/navigation bar once the window is edge to edge. */
    fun setBottomInset(bottom: Int) { sheet.setPadding(0, 0, 0, bottom) }

    fun render(sections: List<ControlSection>, pinned: Set<String>) {
        val key = pinned.joinToString(",") + "#" + sections.joinToString(";") { it.signature() }
        if (key == signature) return
        signature = key
        content.removeAllViews()
        for (section in sections) {
            val head = skin.label(12f, skin.off, bold = true)
            head.text = section.title
            skin.pad(head, 8, 14, 8, 6)
            content.addView(head)
            for (row in section.rows) content.addView(rowView(row, pinned.contains(row.id)))
        }
    }

    fun open(show: Boolean) {
        opened = show
        view.visibility = if (show) View.VISIBLE else View.GONE
        if (show) sheet.announceForAccessibility("控制中心已打开")
    }

    private fun rowView(row: ControlRow, pinnedNow: Boolean): View {
        val card = skin.column()
        card.minimumHeight = skin.dp(56)
        skin.pad(card, 12, 8, 10, 8)
        card.background = RippleDrawable(ColorStateList.valueOf(Color.argb(30, 10, 101, 92)),
            skin.fill(Color.WHITE, 10), null)
        val head = skin.row()
        head.addView(skin.label(15f, if (row.enabled) skin.ink else skin.off).apply { text = row.title }, skin.slot(1f))
        head.addView(skin.label(13f, if (row.enabled) skin.teal else skin.off).apply {
            text = if (pinnedNow) "${row.value} · 已置顶" else row.value
        }, skin.slot())
        if (row.action != null) head.addView(skin.label(18f, skin.off).apply { text = "›" })
        card.addView(head)
        if (row.note != null) card.addView(skin.label(12f, skin.off).apply { text = row.note })

        if (row.action != null && row.enabled) {
            card.isClickable = true
            card.isFocusable = true
            card.setOnClickListener { row.action?.invoke() }
        }
        if (row.pinnable) {
            card.isLongClickable = true
            card.contentDescription = "${row.title}，${row.value}。长按可置顶到悬浮菜单。"
            card.setOnLongClickListener {
                pin(row.id)
                card.announceForAccessibility(if (pinnedNow) "已取消置顶" else "已置顶到悬浮菜单")
                true
            }
        }
        val wrap = skin.column()
        skin.pad(wrap, 0, 2, 0, 2)
        wrap.addView(card, LinearLayout.LayoutParams(-1, -2))
        return wrap
    }
}