package com.opengv.controller

import android.os.Bundle
import android.os.SystemClock
import com.opengv.desktop.bridge.Client
import com.opengv.desktop.bridge.Listener
import mobileapi.Mobileapi
import org.json.JSONObject
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit

/** Only the dedicated loopback hands this control stream to the instrumentation thread. */
internal class ClipboardChannel(
    private val text: (Int, String) -> Unit,
    private val read: () -> Int,
    private val blob: () -> ByteArray,
    val expectEnd: () -> Unit,
) {
    companion object {
        // Same synthetic SPS/PPS/IDR headers as mobile/mobileapi/clipboard_test.go.
        const val WIDTH = 158
        const val HEIGHT = 92
        val accessUnit = intArrayOf(
            0, 0, 0, 1, 0x67, 0x42, 0, 0x1e, 0x25, 0xa0, 0xa3, 0x7a, 0xb4,
            0, 0, 1, 0x68, 0x29, 0x0e, 0x3c, 0x80,
            0, 0, 1, 0x65, 0xb2, 0xc0,
        ).map { it.toByte() }.toByteArray()
    }

    fun report(json: String) = text(32, json) // CtrlPeerInfo
    fun send(value: String) = text(22, value) // CtrlClipText

    fun expect(value: String) {
        var type = read()
        while (type == 28) type = read() // Keyframe request before the first AU.
        check(type == 22 && blob().contentEquals(value.toByteArray()))
    }
}

// A deliberately invalid index is rejected locally by mobileapi. Hold its
// completion on the same executor used by outbound clipboard writes.
private fun checkImmediateOptOut(link: Client, epoch: Long) {
    val busy = CountDownLatch(1)
    val release = CountDownLatch(1)
    val finished = CountDownLatch(1)
    link.switchDisplay(Int.MAX_VALUE, epoch) {
        busy.countDown()
        try {
            release.await(3, TimeUnit.SECONDS)
        } finally {
            finished.countDown()
        }
    }
    try {
        check(busy.await(2, TimeUnit.SECONDS))
        check(link.revokeClipboard())
        val status = link.clipboardStatus()
        check(status.available && !status.enabled && status.grant == 0L && finished.count == 1L)
    } finally {
        release.countDown()
        check(finished.await(2, TimeUnit.SECONDS))
    }
}

/** No Android clipboard, UI, account client or saved settings. Only report fixed stage names. */
internal fun checkSessionClipboard(result: Bundle): Boolean {
    var stage = "LAN handshake"
    val outcome = runCatching {
        LoopbackStream(clipboardOnly = true).use { peer ->
            val api = checkNotNull(Mobileapi.newLANClient())
            var id = 0L
            var bridge: Client? = null
            try {
                id = api.connectLAN(peer.address, peer.code, "Synthetic", false)
                check(id > 0)
                val until = SystemClock.elapsedRealtime() + 10000
                fun <T : Any> await(poll: () -> T?): T {
                    while (true) {
                        check(peer.error == null && SystemClock.elapsedRealtime() < until)
                        poll()?.let { return it }
                        SystemClock.sleep(10)
                    }
                }
                fun clip() = JSONObject(api.clipboardStatus(id))

                // Synthetic presentation receipts for the exact frame offered by the AAR.
                val frame = await { api.nextFrame(id) }
                val wire = checkNotNull(peer.clipboard)
                val epoch = frame.epoch()
                val pts = frame.timeUs()
                check(frame.key() && api.submitted(id, epoch, pts) && api.rendered(id, epoch, pts))
                check(!api.setClipboardSync(id, epoch, true)) // No LAN scope report yet.

                fun checkOff(hz: Int, available: Boolean, sent: Int, received: Int) {
                    wire.send("合成·禁收")
                    // A distinct later report on the same ordered stream fences the negative check.
                    wire.report("""{"displayRefreshHz":$hz}""")
                    val live = await { JSONObject(api.status(id)).takeIf { it.getInt("peerHz") == hz } }
                    check(live.getLong("epoch") == epoch && live.getBoolean("presented") && !live.getBoolean("inputEnabled"))
                    check(!api.sendClipboard(id, epoch, "合成·禁发"))
                    val off = clip()
                    check(off.getBoolean("available") == available && !off.getBoolean("enabled"))
                    check(off.getLong("grant") == 0L)
                    check(off.getInt("sent") == sent && off.getInt("received") == received)
                    check(off.getInt("pending") == 0 && api.nextClipboard(id).isEmpty())
                }

                stage = "default off"
                wire.report("{}")
                checkOff(60, available = true, sent = 0, received = 0)

                stage = "send text"
                check(api.setClipboardSync(id, epoch, true) && clip().getBoolean("enabled"))
                val grant = clip().getLong("grant")
                check(grant > 0L && clip().getLong("epoch") == epoch)
                val outgoing = "合成·发出\nA🙂"
                check(api.sendClipboardForGrant(id, epoch, grant, outgoing))
                wire.expect(outgoing)

                stage = "receive text"
                val incoming = "合成·收到\nB🖥️"
                wire.send(incoming)
                wire.send("合成·关闭前待取")
                await { clip().takeIf { it.getInt("pending") == 2 } }
                check(api.nextClipboardForGrant(id, epoch, grant) == incoming && clip().getInt("pending") == 1)
                // Re-announcing the same synthetic value is accepted but must not echo on the wire.
                check(api.sendClipboard(id, epoch, incoming) && clip().getInt("sent") == 1)

                stage = "opt out with busy control queue"
                // Keep the frame pump stopped. Synthetic presentation above owns this attempt.
                val link = Client.live(object : Listener {
                    override fun onState(state: Long, detail: String?, reason: String) = Unit
                    override fun onFrame(source: Client, gen: Long, epoch: Long, pts: Long, key: Boolean, au: ByteArray) = Unit
                }, api, id, generation = 0, ownsApi = false)
                bridge = link
                checkImmediateOptOut(link, epoch)
                checkOff(90, available = true, sent = 1, received = 2)

                stage = "permission revoked"
                check(api.setClipboardSync(id, epoch, true) && api.nextClipboard(id).isEmpty())
                check(clip().getLong("grant") != grant)
                check(!api.sendClipboardForGrant(id, epoch, grant, "合成·旧授权禁发"))
                wire.send("合成·撤权前待取")
                await { clip().takeIf { it.getInt("pending") == 1 } }
                check(api.nextClipboardForGrant(id, epoch, grant).isEmpty() && clip().getInt("pending") == 1)
                wire.report("""{"limitedAssist":true}""")
                checkOff(120, available = false, sent = 1, received = 3)
                check(!api.setClipboardSync(id, epoch, true))
                stage = "disconnect"
            } finally {
                try {
                    if (id > 0) api.disconnect(id)
                } finally {
                    bridge?.close()
                    api.close()
                }
            }
            // EOF after the one expected text rules out echoes and sends after opt-out/revocation.
            checkNotNull(peer.clipboard).expectEnd()
        }
    }
    result.putString("clipboard", if (outcome.isSuccess) "PASS" else "FAIL: $stage")
    return outcome.isSuccess
}
