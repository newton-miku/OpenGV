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

internal class NativeDirectory(val api: ApiClient, private val context: Context) : DirectoryConnection {
    override fun login(username: String, password: String) {
        api.login(username, password, AccountInstallation.read(context), Bridge.deviceName)
        // Login's String result is the bearer. The native client keeps its own copy; discard ours.
    }

    override fun devices(): DirectorySnapshot {
        val obj = JSONObject(api.devices())
        val array = obj.getJSONArray("devices")
        require(array.length() in 1..32) { DirectoryMessage.INVALID_SNAPSHOT }
        val devices = List(array.length()) { index ->
            val item = array.getJSONObject(index)
            DirectoryDevice(item.getString("id"), item.getString("name"), item.get("online") as Boolean)
        }
        return DirectorySnapshot(obj.getString("username"), obj.getString("deviceId"), devices)
    }

    override fun connectDirectory(target: String): Long = api.connect(target, "directory", "")
    override fun logout() { api.logout() }
    override fun close() { api.close() }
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
            NativeDirectory(Mobileapi.newClient(verifiedOrigin) ?: error(DirectoryMessage.LOGIN), application)
        }
    }
}
