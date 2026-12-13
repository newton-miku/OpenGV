package com.opengv.controller.account

import java.util.Locale
import java.util.UUID
import java.util.concurrent.TimeUnit

// Only state transitions and mobileapi's local Connect admission hold this monitor.
// Login, directory HTTP, remote revocation and UI delivery never run on it synchronously.
internal class AccountDirectoryPolicy<C : DirectoryConnection>(
    private val background: ((() -> Unit) -> Unit),
    private val publish: (DirectoryState) -> Unit,
    private val now: () -> Long = { TimeUnit.NANOSECONDS.toMillis(System.nanoTime()) },
) {
    companion object {
        // Shorter than the broker's 65-second online heartbeat horizon. Never poll or dial on expiry.
        const val SNAPSHOT_MS = 60_000L
        private const val TICKET_MS = 15_000L
    }

    private var view = DirectoryState()
    private var owner: Any? = null
    private var client: C? = null
    private var identity: Pair<String, String>? = null
    private data class Ticket(val value: String, val target: String, val until: Long)
    private var ticket: Ticket? = null

    @Synchronized fun state() = view

    private fun update(next: DirectoryState) {
        view = next.copy(version = view.version + 1)
        publish(view)
    }

    @Synchronized fun attach(page: Any) {
        if (owner === page) return
        if (owner != null) deactivate()
        owner = page
    }

    @Synchronized fun detach(page: Any) {
        if (owner !== page) return
        owner = null
        deactivate()
    }

    private fun deactivate() {
        ticket = null
        when (view.phase) {
            DirectoryPhase.SIGNING_IN -> retire("已取消登录。")
            DirectoryPhase.REFRESHING -> update(view.copy(phase = DirectoryPhase.READY, snapshot = null,
                validUntil = 0, entered = false, message = "已取消刷新。请手动重新获取设备目录。"))
            DirectoryPhase.READY -> update(view.copy(entered = false))
            else -> Unit
        }
    }

    @Synchronized fun login(page: Any, version: Long, rawOrigin: String, username: String, password: String,
                            open: (String) -> C) {
        if (owner !== page || view.version != version || view.phase != DirectoryPhase.SIGNED_OUT) return
        val origin = accountOrigin(rawOrigin)
        if (origin == null) { update(view.copy(message = DirectoryMessage.ORIGIN)); return }
        val name = username.trim().lowercase(Locale.ROOT)
        if (!name.matches(Regex("[a-z0-9@._-]{3,64}")) || password.toByteArray(Charsets.UTF_8).size !in 8..128) {
            update(view.copy(message = DirectoryMessage.CREDENTIALS)); return
        }
        update(DirectoryState(phase = DirectoryPhase.SIGNING_IN, origin = origin))
        val operation = view.version
        background {
            try {
                val fresh = open(origin)
                val installed = synchronized(this) {
                    if (matches(page, operation)) { client = fresh; true } else false
                }
                if (!installed) { fresh.close(); return@background }
                fresh.login(name, password) // native API owns the bearer; not returned to the UI
                if (!synchronized(this) { matches(page, operation) }) return@background
                val snapshot = fresh.devices()
                synchronized(this) {
                    if (matches(page, operation)) {
                        require(snapshot.username == name) { DirectoryMessage.INVALID_SNAPSHOT }
                        identity = snapshot.username to snapshot.self
                        verified(snapshot)
                    }
                }
            } catch (e: Exception) {
                failLogin(page, operation, DirectoryMessage.safe(e, DirectoryMessage.LOGIN))
            } catch (_: LinkageError) { failLogin(page, operation, DirectoryMessage.LOGIN) }
        }
    }

    private fun matches(page: Any, operation: Long) = owner === page && view.version == operation

    @Synchronized private fun failLogin(page: Any, operation: Long, message: String) {
        if (matches(page, operation)) retire(message)
    }

    private fun verified(snapshot: DirectorySnapshot) {
        ticket = null
        update(view.copy(phase = DirectoryPhase.READY, snapshot = snapshot, validUntil = now() + SNAPSHOT_MS,
            entered = false, message = ""))
    }

    @Synchronized fun refresh(page: Any, version: Long) {
        if (owner !== page || view.version != version || view.phase != DirectoryPhase.READY) return
        val active = client ?: return
        ticket = null
        update(view.copy(phase = DirectoryPhase.REFRESHING, snapshot = null, validUntil = 0, entered = false, message = ""))
        val operation = view.version
        background {
            try {
                if (!synchronized(this) { matches(page, operation) }) return@background
                val snapshot = active.devices()
                synchronized(this) {
                    if (matches(page, operation)) {
                        require(identity == (snapshot.username to snapshot.self)) { DirectoryMessage.INVALID_SNAPSHOT }
                        verified(snapshot)
                    }
                }
            } catch (e: Exception) {
                failRefresh(page, operation, DirectoryMessage.safe(e, DirectoryMessage.REFRESH))
            } catch (_: LinkageError) { failRefresh(page, operation, DirectoryMessage.REFRESH) }
        }
    }

    @Synchronized private fun failRefresh(page: Any, operation: Long, message: String) {
        if (!matches(page, operation)) return
        if (message in listOf(DirectoryMessage.EXPIRED, DirectoryMessage.BLOCKED, DirectoryMessage.INVALID_SNAPSHOT)) {
            retire(message)
        } else update(view.copy(phase = DirectoryPhase.READY, message = message))
    }

    @Synchronized fun logout(page: Any, version: Long) {
        if (owner === page && view.version == version && view.phase !in listOf(DirectoryPhase.SIGNED_OUT, DirectoryPhase.SIGNING_OUT)) {
            retire("本机已退出登录。")
        }
    }

    // Revoke only this precise native client, never a later account. Local authority
    // is removed before starting I/O; Close follows Logout even on a transport failure.
    private fun retire(message: String) {
        val retired = client
        client = null; identity = null; ticket = null
        if (retired == null) { update(DirectoryState(message = message)); return }
        update(DirectoryState(phase = DirectoryPhase.SIGNING_OUT))
        val operation = view.version
        background {
            var revoked = false
            try { retired.logout(); revoked = true } catch (_: Exception) { } catch (_: LinkageError) { }
            finally { try { retired.close() } catch (_: Exception) { } catch (_: LinkageError) { } }
            synchronized(this) {
                if (view.version == operation) {
                    val note = if (revoked) message else listOf(message, DirectoryMessage.REMOTE_LOGOUT).distinct().joinToString(" ")
                    update(DirectoryState(message = note))
                }
            }
        }
    }

    @Synchronized fun issue(page: Any, version: Long, id: String): String? {
        val time = now()
        if (!matches(page, version) || view.phase != DirectoryPhase.READY || view.entered ||
            view.snapshot?.canRequest(id) != true || time >= view.validUntil || client == null) return null
        val value = UUID.randomUUID().toString() // process-local action nonce, NOT a broker grant
        ticket = Ticket(value, id, minOf(time + TICKET_MS, view.validUntil))
        update(view.copy(entered = true)) // reject a second tap against the same display
        return value
    }

    @Synchronized fun enter(target: String, value: String): DirectoryAttempt<C> {
        val t = ticket
        val active = client
        if (active == null || t == null || t.value != value || t.target != target || now() >= t.until ||
            view.phase != DirectoryPhase.READY || view.snapshot?.canRequest(target) != true) {
            throw IllegalStateException(DirectoryMessage.TICKET)
        }
        ticket = null // consume before Connect; failure and Activity recreation cannot replay it
        val id = try { active.connectDirectory(target) } catch (e: Exception) {
            throw IllegalStateException(DirectoryMessage.safe(e, DirectoryMessage.CONNECT))
        } catch (_: LinkageError) { throw IllegalStateException(DirectoryMessage.CONNECT) }
        if (id <= 0L) throw IllegalStateException(DirectoryMessage.CONNECT)
        return DirectoryAttempt(active, id)
    }
}
