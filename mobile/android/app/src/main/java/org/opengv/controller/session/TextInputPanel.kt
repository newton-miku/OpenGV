package org.opengv.controller.session

import android.app.Activity
import android.app.AlertDialog
import android.text.Editable
import android.text.InputType
import android.text.TextWatcher
import android.widget.Button
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import kotlin.math.roundToInt

/**
 * 文本通道的本地规则：一段文字按 UTF-8 字节装进单条消息，超长时按行分条，绝不切开一个
 * 代理对（emoji 在 UTF-16 里是两个 char）。行尾统一成 0x0D，Windows 只把回车当换行。
 */
internal object TextWire {
    /** proto.MaxTextInputBytes：被控端整条拒绝、不做截断，所以本地必须先按上限切。 */
    const val LIMIT = 4096

    fun normalize(value: String): String = value.replace("\r\n", "\r").replace('\n', '\r')

    fun utf8Bytes(value: String): Int {
        var bytes = 0
        var i = 0
        while (i < value.length) {
            bytes += codeSize(value.codePointAt(i))
            i += Character.charCount(value.codePointAt(i))
        }
        return bytes
    }

    /** 按码点切分而不是按 char：代理对永远落在同一条消息里。空文本不产生消息。 */
    fun split(value: String, limit: Int = LIMIT): List<String> {
        if (value.isEmpty()) return emptyList()
        val out = ArrayList<String>()
        val current = StringBuilder()
        var bytes = 0
        var i = 0
        while (i < value.length) {
            val cp = value.codePointAt(i)
            val size = codeSize(cp)
            if (bytes + size > limit && current.isNotEmpty()) {
                out.add(current.toString())
                current.setLength(0)
                bytes = 0
            }
            current.appendCodePoint(cp)
            bytes += size
            i += Character.charCount(cp)
        }
        if (current.isNotEmpty()) out.add(current.toString())
        return out
    }

    private fun codeSize(cp: Int): Int = when {
        cp < 0x80 -> 1
        cp < 0x800 -> 2
        cp < 0x10000 -> 3
        else -> 4
    }
}

/**
 * 软键盘文本面板：提交时整段发送，超过上限按行分条；每条都要等控制端确认，中途失败就
 * 停在失败的那条，不把剩下的说成已发送。
 */
internal fun textInputPanel(
    activity: Activity,
    send: (String, (Boolean) -> Unit) -> Unit,
): AlertDialog.Builder {
    val dialog = AlertDialog.Builder(activity).setTitle("文本输入").setPositiveButton("完成", null)
    val c = dialog.context
    fun dp(n: Int) = (n * c.resources.displayMetrics.density).roundToInt()
    val content = LinearLayout(c).apply {
        orientation = LinearLayout.VERTICAL
        setPadding(dp(12), dp(6), dp(12), 0)
    }
    content.addView(TextView(c).apply {
        textSize = 13f
        setText("按原样在电脑上键入；中文与 emoji 不需要逐键映射。")
    })
    val input = EditText(c).apply {
        inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_FLAG_MULTI_LINE
        minLines = 3
        maxLines = 8
        hint = "输入要发送的文本"
        setPadding(dp(8), dp(6), dp(8), dp(6))
    }
    content.addView(input, LinearLayout.LayoutParams(-1, -2))
    val counter = TextView(c).apply { textSize = 12f }
    val status = TextView(c).apply { textSize = 12f }
    content.addView(counter)
    content.addView(status)
    val button = Button(c).apply { setText("发送"); minHeight = dp(48) }
    content.addView(button, LinearLayout.LayoutParams(-1, -2))

    fun refresh() {
        val bytes = TextWire.utf8Bytes(input.text.toString())
        counter.text = if (bytes > TextWire.LIMIT) {
            "已输入 $bytes 字节，超过 ${TextWire.LIMIT} 字节，将按行分条发送"
        } else {
            "已输入 $bytes / ${TextWire.LIMIT} 字节"
        }
    }
    input.addTextChangedListener(object : TextWatcher {
        override fun beforeTextChanged(s: CharSequence?, start: Int, count: Int, after: Int) = Unit
        override fun onTextChanged(s: CharSequence?, start: Int, before: Int, count: Int) = Unit
        override fun afterTextChanged(s: Editable?) = refresh()
    })
    refresh()
    button.setOnClickListener {
        val chunks = TextWire.split(TextWire.normalize(input.text.toString()))
        if (chunks.isEmpty()) {
            status.text = "没有可发送的文本"
            return@setOnClickListener
        }
        button.isEnabled = false
        fun step(index: Int) {
            if (index >= chunks.size) {
                status.text = "已发送 ${chunks.size} 条"
                input.setText("")
                button.isEnabled = true
                return
            }
            status.text = "正在发送 ${index + 1}/${chunks.size}"
            send(chunks[index]) { ok ->
                if (ok) {
                    step(index + 1)
                } else {
                    status.text = "第 ${index + 1} 条发送失败：控制已暂停或文本超出上限"
                    button.isEnabled = true
                }
            }
        }
        step(0)
    }
    return dialog.setView(ScrollView(c).apply { addView(content) })
}
