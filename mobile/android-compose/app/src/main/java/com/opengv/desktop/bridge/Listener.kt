package com.opengv.desktop.bridge

/** What the session screen needs from a live desktop link. */
interface Listener {
    fun onState(state: Long, detail: String?, reason: String = "")
    fun onFrame(source: Client, gen: Long, epoch: Long, pts: Long, key: Boolean, au: ByteArray)
}
