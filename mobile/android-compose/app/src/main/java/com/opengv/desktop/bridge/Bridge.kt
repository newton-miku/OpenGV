package com.opengv.desktop.bridge

import android.os.Build
import com.opengv.controller.account.AccountDirectoryRuntime
import com.opengv.controller.account.DirectoryMessage
import mobileapi.Client as ApiClient
import mobileapi.Mobileapi

/**
 * Entry points for one desktop session. The screen only knows target, password
 * and tier; this object decides whether a target is a LAN address or an account
 * device id, opens the attempt through the mobileapi binding and hands the
 * running session to [Client].
 */
object Bridge {
    const val STATE_IDLE = 0L
    const val STATE_DIALING = 1L
    const val STATE_WAITING_CONSENT = 2L
    const val STATE_STREAMING = 3L
    const val STATE_INVALIDATED = 4L
    const val STATE_FAILED = 5L
    const val STATE_CLOSED = 6L

    /** Account client owned by the login flow; id based sessions reuse it. */
    @Volatile
    var account: ApiClient? = null

    /** Label the host shows for this phone. */
    @Volatile
    var deviceName: String = defaultDeviceName()

    fun newSynthetic(listener: Listener, generation: Int = 0): Client =
        Client.synthetic(listener, generation)

    @Throws(Throwable::class)
    fun start(
        target: String,
        password: String,
        tier: Long,
        listener: Listener,
        generation: Int = 0,
    ): Client {
        val t = target.trim()
        if (t.isEmpty()) throw IllegalArgumentException("请填写电脑地址或设备 ID")
        return if (looksLikeAddress(t)) {
            startLAN(t, password, tier, listener, generation)
        } else {
            val method = if (password.isBlank()) "consent" else "password"
            startAccount(t, method, password, tier, listener, generation)
        }
    }

    @Throws(Throwable::class)
    fun startLAN(
        address: String,
        password: String,
        tier: Long,
        listener: Listener,
        generation: Int = 0,
    ): Client {
        val api = Mobileapi.newLANClient() ?: throw IllegalStateException("无法初始化局域网连接组件")
        val id = try {
            api.connectLAN(address, password, deviceName, false)
        } catch (e: Throwable) {
            api.close()
            throw e
        }
        if (id <= 0L) {
            api.close()
            throw IllegalStateException("无法连接 $address")
        }
        return Client.live(listener, api, id, generation, ownsApi = true).also { it.start(tier) }
    }

    @Throws(Throwable::class)
    fun startAccount(
        target: String,
        method: String,
        credential: String,
        tier: Long,
        listener: Listener,
        generation: Int = 0,
    ): Client {
        val api = account ?: throw IllegalStateException("请先登录账户")
        val id = api.connect(target, method, credential)
        if (id <= 0L) throw IllegalStateException("无法连接设备 $target")
        return Client.live(listener, api, id, generation, ownsApi = false).also { it.start(tier) }
    }

    /** Explicit, one-use directory action; never falls back to LAN, consent or a password. */
    @Throws(Exception::class)
    fun startDirectory(
        target: String,
        ticket: String,
        tier: Long,
        listener: Listener,
        generation: Int = 0,
    ): Client {
        val attempt = AccountDirectoryRuntime.policy.enter(target, ticket)
        val api = attempt.client.api
        val link = Client.live(listener, api, attempt.id, generation, ownsApi = false)
        return try {
            link.also { it.start(tier) }
        } catch (_: Exception) {
            link.close()
            throw IllegalStateException(DirectoryMessage.CONNECT)
        }
    }

    private fun looksLikeAddress(raw: String): Boolean {
        if (raw.contains(':') || raw.contains('.')) return true
        return raw.length != 9
    }

    private fun defaultDeviceName(): String {
        val model = (Build.MODEL ?: "").trim()
        return if (model.isEmpty()) "OpenGV 手机" else "$model (OpenGV)"
    }
}
