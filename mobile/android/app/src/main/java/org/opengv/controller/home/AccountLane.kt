package org.opengv.controller.home

import android.content.Context
import android.os.Handler
import android.os.Looper
import mobileapi.Client
import mobileapi.Mobileapi
import java.util.concurrent.Executors

/** Serialize account / vault operations across recreations. Desktop attempts are never restored. */
internal class AccountLane(context: Context) {
    private val vault = AccountVault(context.applicationContext)
    private val main = Handler(Looper.getMainLooper())
    private val lease = ForegroundLease<Client>()
    companion object {
        private val worker = Executors.newSingleThreadExecutor()
        // Native close must not queue behind the account operation it is meant to cancel.
        private val teardown = NativeTeardown<Client>(Executors.newSingleThreadExecutor(),
            { it.close() }, { client, attempt -> client.disconnect(attempt) })
    }

    fun resume(): Long = lease.resume()
    fun pause() = teardown.pause(lease)
    fun disconnect(client: Client, attempt: Long) = teardown.disconnect(client, attempt)
    fun client(ticket: Long): Client? = lease.get(ticket)
    private fun close(client: Client?) { try { client?.close() } catch (_: Exception) {} }
    private fun attach(ticket: Long, origin: String): Client {
        check(lease.current(ticket))
        val candidate = Mobileapi.newClient(origin)
        if (!lease.bind(ticket, candidate)) { close(candidate); throw IllegalStateException() }
        return candidate
    }

    // A LAN host is an address plus the host's own password: no account, directory or relay involved.
    // One client is leased per foreground session, so a retry reuses it rather than
    // failing to bind a second one.
    fun connectLAN(ticket: Long, address: String, password: String, device: String, show: (Long, String?) -> Unit) = worker.execute {
        if (!lease.current(ticket)) return@execute
        var attempt = 0L
        val client: Client? = lease.get(ticket) ?: try {
            val fresh = Mobileapi.newLANClient()
            if (lease.bind(ticket, fresh)) fresh else { close(fresh); null }
        } catch (_: Exception) { null }
        val note = if (client == null) "未能初始化局域网连接组件，请返回后重试。" else try {
            attempt = client.connectLAN(address, password, device, false)
            if (attempt <= 0L) "未能发起连接，请检查地址与端口。" else null
        } catch (e: Exception) { AccountPolicy.message(e.message, "未能发起局域网连接。") }
        main.post { if (lease.current(ticket)) show(attempt, note) }
    }

    private fun deliver(ticket: Long, result: AccountPage, show: (AccountPage) -> Unit) {
        main.post { if (lease.current(ticket)) show(result) }
    }

    private fun failure(ticket: Long, origin: String?, saved: Boolean, e: Exception): AccountPage {
        close(lease.detach(ticket))
        if (e is VaultFault) return AccountPage.Saved(origin, AccountPolicy.STORAGE)
        if (saved && e.message == AccountPolicy.EXPIRED && lease.current(ticket)) {
            return try { vault.forget(); AccountPage.Login(origin, AccountPolicy.EXPIRED) }
                catch (_: VaultFault) { AccountPage.Saved(origin, AccountPolicy.STORAGE) }
        }
        val note = AccountPolicy.message(e.message)
        return if (saved) AccountPage.Saved(origin, note) else AccountPage.Login(origin, note)
    }

    fun load(ticket: Long, show: (AccountPage) -> Unit) = worker.execute {
        if (!lease.current(ticket)) return@execute
        var origin: String? = null
        var saved = false
        val result = try {
            origin = vault.lastOrigin()
            saved = vault.hasBearer()
            if (!saved) AccountPage.Login(origin)
            else {
                val exact = checkNotNull(origin)
                val token = vault.bearer(exact)
                val client = attach(ticket, exact)
                client.restore(token) // Uses the actual directory, not just the presence of local ciphertext.
                AccountPage.Ready(exact, HomeDirectory.parse(client.devices()))
            }
        } catch (e: Exception) { failure(ticket, origin, saved, e) }
        deliver(ticket, result, show)
    }

    fun login(ticket: Long, origin: String, name: String, password: String, device: String, show: (AccountPage) -> Unit) = worker.execute {
        if (!lease.current(ticket)) return@execute
        var saved = false
        val result = try {
            check(!vault.hasBearer())
            val installation = vault.installation(origin)
            val client = attach(ticket, origin)
            val token = client.login(name, password, installation, device)
            // This token came from this exact canonical origin, not from a restored/edited field.
            if (!lease.current(ticket)) { revoke(origin, token); return@execute }
            try {
                if (!vault.save(origin, token) { write -> lease.commitCurrent(ticket, write) }) {
                    revoke(origin, token); return@execute
                }
            } catch (e: VaultFault) {
                try { vault.forget() } catch (_: VaultFault) {}
                revoke(origin, token)
                throw e
            }
            saved = true
            AccountPage.Ready(origin, HomeDirectory.parse(client.devices()))
        } catch (e: Exception) { failure(ticket, origin, saved, e) }
        deliver(ticket, result, show)
    }

    fun refresh(ticket: Long, origin: String, previous: HomeDirectory, show: (AccountPage) -> Unit) = worker.execute {
        if (!lease.current(ticket)) return@execute
        val result = try {
            val fresh = HomeDirectory.parse(checkNotNull(lease.get(ticket)).devices())
            check(previous.username == fresh.username && previous.deviceId == fresh.deviceId)
            AccountPage.Ready(origin, fresh)
        } catch (e: Exception) { failure(ticket, origin, true, e) }
        deliver(ticket, result, show)
    }

    private fun revoke(origin: String, token: String): Boolean = try {
        require(AccountPolicy.origin(origin) == origin && AccountPolicy.validSecret(token))
        Mobileapi.revokeSaved(origin, token); true
    } catch (_: Exception) { false }

    // This explicitly requested deletion must still run if the Activity rotates immediately afterwards.
    fun logout(ticket: Long, origin: String?, show: (AccountPage) -> Unit) {
        val live = lease.detach(ticket)
        worker.execute {
            // On a locked/offline page use only the authenticated persisted origin, never a UI parameter.
            val saved = if (live != null) null else try {
                vault.lastOrigin()?.let { exact -> exact to vault.bearer(exact) }
            } catch (_: VaultFault) { null }
            var localOK = true
            try { vault.forget() } catch (_: VaultFault) { localOK = false }
            val revoked = try {
                if (live != null) { live.logout(); true } else saved?.let { revoke(it.first, it.second) } ?: false
            } catch (_: Exception) { false } finally { close(live) }
            val result = if (!localOK) AccountPage.Saved(origin, AccountPolicy.STORAGE)
                else AccountPage.Login(origin, if (revoked) "已退出登录。" else "已在本机退出；服务器未确认注销。")
            deliver(ticket, result, show)
        }
    }
}
