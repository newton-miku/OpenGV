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
    private val header = skin.row()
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

    /**
     * Edge to edge 时让开刘海与系统栏：表头与内容左右内缩，最后一行不会被导航条或输入法压住。
     */
    fun setInsets(left: Int, top: Int, right: Int, bottom: Int) {
        skin.pad(header, 16 + left, 10, 8 + right, 6)
        content.setPadding(skin.dp(10) + left, 0, skin.dp(10) + right, skin.dp(18) + bottom)
    }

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
/**
 * 「声音」与「剪贴板同步」两行。两个开关默认关闭；行尾只写真实状态：没有解码块就是「无音频轨」，
 * 剪贴板写入被前台限制挡住就写「写入受限」，都不预告功能。
 */
internal fun soundControlSection(
    audio: AudioView?, audioOn: Boolean, clip: ClipView?, clipOn: Boolean,
    clipWriteBlocked: Boolean, allowed: Boolean, onAudio: () -> Unit, onClip: () -> Unit,
): ControlSection {
    val audioValue = when {
        !audioOn -> "已关闭"
        audio == null -> "正在开启"
        audio.muted -> "已静音"
        !audio.ready -> "无音频轨"
        else -> "已开启"
    }
    val audioNote = when {
        audio == null -> "默认关闭；开启后播放被控端声音"
        audio.blocks == 0L -> "被控端尚未发送声音块"
        else -> "已解码 ${audio.blocks} 块" + if (audio.dropped > 0) " · 丢弃 ${audio.dropped} 块" else ""
    }
    val clipValue = when {
        !clipOn -> "已关闭"
        clip == null -> "正在开启"
        clipWriteBlocked -> "写入受限"
        clip.received > 0 -> "已收 ${clip.received} 条"
        else -> "等待对端"
    }
    val clipNote = when {
        !clipOn -> "默认关闭；开启即代表你同意同步剪贴板文本"
        clipWriteBlocked -> "本应用不在前台，无法写入本机剪贴板"
        clip == null -> "仅同步文本"
        else -> "已发送 ${clip.sent} 条" + if (clip.rejected > 0) " · 拒收 ${clip.rejected} 条" else " · 仅同步文本"
    }
    return ControlSection("声音", listOf(
        ControlRow("audio.sink", "声音", audioValue, audioNote, enabled = allowed, pinnable = true) { onAudio() },
        ControlRow("clipboard.sync", "剪贴板同步", clipValue, clipNote, enabled = allowed) { onClip() },
    ))
}