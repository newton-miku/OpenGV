package org.opengv.controller.session

import org.json.JSONObject

internal data class DisplayChoice(val index: Long, val label: String)
internal data class SessionStatus(
    val state: String, val hint: String, val epoch: Long, val presented: Boolean, val input: Boolean,
    val canSwitch: Boolean, val active: Long, val displays: List<DisplayChoice>,
) {
    companion object {
        fun parse(raw: String): SessionStatus {
            require(raw.length in 2..32768)
            val json = JSONObject(raw)
            val state = json.getString("state")
            require(state in setOf("connecting", "streaming", "failed", "closed"))
            val epoch = json.getLong("epoch"); require(epoch >= 0)
            val arr = json.getJSONArray("displays"); require(arr.length() <= 32)
            val seen = HashSet<Long>()
            val displays = (0 until arr.length()).map { n ->
                val d = arr.getJSONObject(n); val index = d.getLong("index")
                require(index in 0L..31L && seen.add(index))
                val name = d.optString("label").filterNot { it.isISOControl() || Character.getType(it) == Character.FORMAT.toInt() }
                    .trim().take(48).ifEmpty { "显示屏 ${index + 1}" }
                DisplayChoice(index, name)
            }
            val hint = SessionText.hint(state, json.optString("message"))
            return SessionStatus(state, hint, epoch, json.getBoolean("presented"), json.getBoolean("inputEnabled"),
                json.getBoolean("switchSupported"), json.getLong("activeDisplay"), displays)
        }
    }
}

internal data class SessionViewState(val remote: SessionStatus, val mediaEpoch: Long, val rendered: Boolean, val w: Int, val h: Int) {
    val visible get() = remote.state == "streaming" && mediaEpoch > 0 && mediaEpoch == remote.epoch && remote.presented && rendered
}
