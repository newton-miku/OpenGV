package org.opengv.controller.home

internal enum class Method(val wire: String) { DIRECTORY("directory"), CONSENT("consent"), PASSWORD("password") }

/** A short-lived, single-use local confirmation. Never contains a credential or starts I/O. */
internal class DesktopChoice {
    class Prompt internal constructor(val generation: Long, val self: String, val target: String, val method: Method)
    private var shown: Prompt? = null
    fun clear() { shown = null }
    fun isShown(prompt: Prompt): Boolean = shown === prompt
    fun choose(generation: Long, self: String, target: String, method: Method, onlineInDirectory: Boolean): Prompt? {
        clear()
        if (!AccountPolicy.deviceId(self) || !AccountPolicy.deviceId(target) || self == target || generation <= 0 ||
            method == Method.DIRECTORY && !onlineInDirectory) return null
        return Prompt(generation, self, target, method).also { shown = it }
    }
    fun accept(prompt: Prompt, generation: Long, self: String, credential: String, onlineInDirectory: Boolean): Boolean {
        if (shown !== prompt) return false
        clear()
        if (prompt.generation != generation || prompt.self != self) return false
        return when (prompt.method) {
            Method.DIRECTORY -> onlineInDirectory && credential.isEmpty()
            Method.CONSENT -> credential.isEmpty()
            Method.PASSWORD -> AccountPolicy.partnerPassword(credential)
        }
    }
}
