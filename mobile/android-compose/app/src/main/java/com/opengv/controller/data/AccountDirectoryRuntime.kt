package com.opengv.controller.account

import android.content.Context
import android.os.SystemClock
import com.opengv.controller.data.SecretBox
import com.opengv.desktop.bridge.Bridge
import java.security.SecureRandom
import java.util.Base64
import java.util.concurrent.Executors
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import mobileapi.Client as ApiClient
import mobileapi.Mobileapi
import org.json.JSONObject

// Keep only the installation marker in private, non-backed-up preferences. Never
// substitute the locally displayed device number or a hardware identifier for it.
private object AccountInstallation {
    @Synchronized fun read(context: Context): String {
        val prefs = context.getSharedPreferences("ogv-account-installation-v1", Context.MODE_PRIVATE)
        val encoder = Base64.getUrlEncoder().withoutPadding()
        val stored = prefs.getString("marker", null)
        if (stored != null) {
            val plain = SecretBox.open(stored)
            val bytes = try { Base64.getUrlDecoder().decode(plain) } catch (_: IllegalArgumentException) { null }
            check(bytes != null && bytes.size == 32 && encoder.encodeToString(bytes) == plain) { DirectoryMessage.STORAGE }
            return plain // corruption must not silently enroll a different installation
        }
        val bytes = ByteArray(32).also { SecureRandom().nextBytes(it) }
        val plain = encoder.encodeToString(bytes)
        val sealed = SecretBox.seal(plain)
        check(sealed.isNotEmpty() && prefs.edit().putString("marker", sealed).commit()) { DirectoryMessage.STORAGE }
        return plain
    }
}

internal class NativeDirectory(val api: ApiClient, private val context: Context, origin: String) : DirectoryConnection {
    private val qr = QrLoginSession(origin, ::postQrLogin)

    override fun login(username: String, password: String) {
        // Keep the existing login only in this instance, never in the directory snapshot or UI.
        qr.install(api.login(username, password, AccountInstallation.read(context), Bridge.deviceName))
    }

    fun openQrLogin(
        background: (() -> Unit) -> Unit,
        current: () -> Boolean,
        canInspect: () -> Boolean,
        sessionExpired: () -> Unit,
    ) = qr.open(background, current, SystemClock::elapsedRealtime, canInspect, sessionExpired)

    override fun devices(): DirectorySnapshot {
        val raw = qr.directoryRequest { _, _ -> api.devices() }
        val obj = JSONObject(raw)
        val array = obj.getJSONArray("devices")
        val self = obj.getString("deviceId")
        val supportsProfiles = obj.optJSONObject("profileSharing") != null
        require(array.length() in 1..32) { DirectoryMessage.INVALID_SNAPSHOT }
        val devices = List(array.length()) { index ->
            val item = array.getJSONObject(index)
            val id = item.getString("id")
            val profile = if (supportsProfiles && id != self) {
                item.optJSONObject("sharedProfile")?.let { DirectoryProfile.read(it::opt) }
            } else null
            DirectoryDevice(id, item.getString("name"), item.get("online") as Boolean, profile)
        }
        return DirectorySnapshot(obj.getString("username"), self, devices)
    }

    override fun removeDevice(target: String) {
        qr.directoryRequest { origin, token -> deleteAccountDevice(origin, token, target) }
    }

    override fun connectDirectory(target: String): Long = api.connect(target, "directory", "")
    override fun logout() { qr.clear(); api.logout() }
    override fun close() { qr.clear(); api.close() }
}

// One process, one authority; construction and collection are intentionally inert.
// The separate IO workers allow a local sign-out to cancel a blocked Login or Devices call.
internal object AccountDirectoryRuntime {
    private val workers = Executors.newCachedThreadPool { task ->
        Thread(task, "opengv-account").apply { isDaemon = true }
    }
    private val mutable = MutableStateFlow(DirectoryState())
    val state: StateFlow<DirectoryState> = mutable
    val policy = AccountDirectoryPolicy<NativeDirectory>(
        background = { task -> workers.execute { task() } },
        publish = { mutable.value = it },
        now = SystemClock::elapsedRealtime,
    )

    fun login(context: Context, page: Any, version: Long, origin: String, name: String, password: String) {
        val application = context.applicationContext
        policy.login(page, version, origin, name, password) { verifiedOrigin ->
            NativeDirectory(Mobileapi.newClient(verifiedOrigin) ?: error(DirectoryMessage.LOGIN), application, verifiedOrigin)
        }
    }

    fun openQrLogin(page: Any, version: Long): QrLoginFlow? {
        val client = policy.qrClient(page, version) ?: return null
        return client.openQrLogin(
            background = { task -> workers.execute { task() } },
            current = { policy.qrCurrent(page, version) },
            canInspect = { policy.qrClient(page, version) === client },
            sessionExpired = { policy.qrSessionExpired(page, version) },
        )
    }
}
