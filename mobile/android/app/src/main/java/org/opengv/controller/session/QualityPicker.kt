package org.opengv.controller.session

import android.app.Activity
import android.text.InputType
import android.view.View
import android.view.ViewGroup
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.ScrollView

/**
 * 画质/帧率选择器：所有受支持的档位都可见；被控端能力不足的档位置灰并写明原因，
 * 用户能看出「为什么不能用」，而不是列表里悄悄少了一项。
 */
internal object QualityPicker {
    fun tiers(activity: Activity, q: QualityView, pick: (QualityTier) -> Unit, custom: () -> Unit): View {
        val skin = SessionSkin(activity)
        val list = body(skin)
        for (tier in QualityCatalog.tiers) {
            val block = q.tierBlock(tier)
            val current = q.appliedKbps == tier.kbps && (q.appliedFps == tier.fps || q.appliedFps == 0)
            list.addView(line(skin, "${tier.label} · ${QualityCatalog.detail(tier)}",
                block ?: if (current) "当前方案" else null,
                enabled = block == null, mark = if (current) "✓" else null) { pick(tier) })
        }
        list.addView(line(skin, "自定义码率", "手动填写 ${QualityCatalog.MIN_KBPS} - ${QualityCatalog.MAX_KBPS} kbps",
            enabled = q.supported, mark = null) { custom() })
        return wrap(activity, list)
    }

    fun frames(activity: Activity, q: QualityView, pick: (Int) -> Unit): View {
        val skin = SessionSkin(activity)
        val list = body(skin)
        val base = if (q.knownKbps > 0) q.knownKbps else q.requestedKbps
        for (fps in QualityCatalog.frameRates) {
            val supported = QualityCatalog.fpsSupported(fps, q.limit)
            val current = q.appliedFps == fps
            val reason = when {
                !q.supported -> "被控端不支持画质调整"
                !supported -> "被控端最高 ${q.limit} fps"
                base <= 0 -> "请先选择一次预设画质"
                else -> null
            }
            list.addView(line(skin, if (fps == 0) "跟随被控端" else "$fps fps",
                reason ?: if (current) "当前帧率" else null,
                enabled = reason == null, mark = if (current) "✓" else null) { pick(fps) })
        }
        return wrap(activity, list)
    }

    fun custom(activity: Activity, q: QualityView, apply: (Int) -> Unit): View {
        val skin = SessionSkin(activity)
        val list = body(skin)
        val head = skin.label(13f, skin.off)
        head.text = "码率范围 ${QualityCatalog.MIN_KBPS} - ${QualityCatalog.MAX_KBPS} kbps；" +
            (if (q.appliedFps > 0) "帧率沿用当前 ${q.appliedFps} fps" else "帧率沿用当前设置")
        list.addView(head)

        val field = EditText(activity)
        field.inputType = InputType.TYPE_CLASS_NUMBER
        field.hint = "例如 12000"
        field.setTextSize(16f)
        field.setSingleLine(true)
        field.minHeight = skin.dp(52)
        field.setText(if (q.knownKbps > 0) q.knownKbps.toString() else "")
        skin.pad(field, 12, 0, 12, 0)
        list.addView(field)

        val error = skin.label(12f, skin.teal)
        error.visibility = View.GONE
        list.addView(error)

        val action = skin.button("应用码率", primary = true) {
            val kbps = field.text?.toString()?.trim()?.toIntOrNull()
            if (kbps == null || kbps < QualityCatalog.MIN_KBPS || kbps > QualityCatalog.MAX_KBPS) {
                error.text = "请输入 ${QualityCatalog.MIN_KBPS} - ${QualityCatalog.MAX_KBPS} 之间的整数"
                error.visibility = View.VISIBLE
                field.requestFocus()
            } else {
                apply(kbps)
            }
        }
        list.addView(action, LinearLayout.LayoutParams(-1, -2))
        return wrap(activity, list)
    }

    private fun body(skin: SessionSkin) = skin.column().also { skin.pad(it, 4, 0, 4, 0) }

    private fun wrap(activity: Activity, body: LinearLayout): View {
        val scroll = ScrollView(activity)
        scroll.addView(body, ViewGroup.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT,
            ViewGroup.LayoutParams.WRAP_CONTENT))
        scroll.isVerticalScrollBarEnabled = true
        return scroll
    }

    private fun line(skin: SessionSkin, title: String, detail: String?, enabled: Boolean,
        mark: String?, click: () -> Unit): View {
        val card = skin.column()
        card.minimumHeight = skin.dp(56)
        skin.pad(card, 12, 8, 10, 8)
        val head = skin.row()
        head.addView(skin.label(15f, if (enabled) skin.ink else skin.off).apply { text = title },
            skin.slot(1f))
        if (mark != null) head.addView(skin.label(13f, skin.teal).apply { text = mark })
        card.addView(head)
        if (detail != null) card.addView(skin.label(12f, skin.off).apply { text = detail })
        if (enabled) {
            card.isClickable = true
            card.isFocusable = true
            card.background = skin.fill(skin.muted, 10)
            card.setOnClickListener { click() }
        }
        val wrap = skin.column()
        skin.pad(wrap, 0, 2, 0, 2)
        wrap.addView(card, LinearLayout.LayoutParams(-1, -2))
        return wrap
    }
}