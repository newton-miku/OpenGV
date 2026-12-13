package com.opengv.controller.data

import android.content.Context
import android.content.SharedPreferences
import org.json.JSONArray
import org.json.JSONObject
import java.util.UUID

/** Small local store: saved desktops, their sealed passwords and app settings. */
class Store(context: Context) {
    private val prefs =
        context.applicationContext.getSharedPreferences("ogv-controller", Context.MODE_PRIVATE)

    fun devices(): List<Device> {
        val raw = prefs.getString(KEY_DEVICES, "") ?: ""
        if (raw.isEmpty()) return emptyList()
        return try {
            val arr = JSONArray(raw)
            (0 until arr.length()).mapNotNull { i ->
                val o = arr.optJSONObject(i) ?: return@mapNotNull null
                val id = o.optString("id")
                val address = o.optString("address")
                if (id.isEmpty() || address.isEmpty()) return@mapNotNull null
                Device(
                    id = id,
                    name = o.optString("name", address),
                    address = address,
                    note = o.optString("note", ""),
                    lastUsedAt = o.optLong("lastUsedAt", 0L),
                )
            }.sortedByDescending { it.lastUsedAt }
        } catch (e: Exception) {
            emptyList()
        }
    }

    private fun encodedDevices(list: List<Device>): String {
        val arr = JSONArray()
        list.forEach { d ->
            arr.put(
                JSONObject()
                    .put("id", d.id)
                    .put("name", d.name)
                    .put("address", d.address)
                    .put("note", d.note)
                    .put("lastUsedAt", d.lastUsedAt),
            )
        }
        return arr.toString()
    }

    // Store instances in the home and session activities share a preference file and this lock.
    fun upsert(device: Device, passwordChange: String? = null): Device = synchronized(favoritesLock) {
        val list = devices().toMutableList()
        val saved = favoriteForSave(list, device) { UUID.randomUUID().toString() }
        val at = list.indexOfFirst { it.id == saved.id }
        val editor = prefs.edit()
        if (at >= 0) {
            if (normalizeAddress(list[at].address) != normalizeAddress(saved.address)) {
                editor.remove(pwKey(saved.id)) // Do not send the old endpoint’s code to a different computer.
            }
            list[at] = saved
        } else list.add(saved)
        editor.changePassword(saved.id, passwordChange)
        editor.putString(KEY_DEVICES, encodedDevices(list)).apply()
        saved
    }

    /** Only the current real LAN decoder calls this on its first presented frame. */
    fun markPresented(id: String, address: String, verifiedPassword: String?) {
        synchronized(favoritesLock) {
            val updated = presentedFavorites(devices(), id, address, System.currentTimeMillis()) ?: return
            val editor = prefs.edit().putString(KEY_DEVICES, encodedDevices(updated))
            editor.changePassword(id, verifiedPassword?.takeIf { it.isNotEmpty() })
            editor.apply()
        }
    }

    fun clearRecent(shown: List<Device>) = synchronized(favoritesLock) {
        val current = devices()
        val updated = clearRecentFavorites(current, shown)
        if (updated != current) prefs.edit().putString(KEY_DEVICES, encodedDevices(updated)).apply()
    }

    fun remove(id: String) {
        synchronized(favoritesLock) {
            prefs.edit().putString(KEY_DEVICES, encodedDevices(devices().filterNot { it.id == id }))
                .remove(pwKey(id)).apply()
        }
    }

    fun hasSavedPassword(id: String): Boolean = !prefs.getString(pwKey(id), null).isNullOrEmpty()

    fun passwordOf(id: String): String =
        SecretBox.open(prefs.getString(pwKey(id), "") ?: "")

    private fun SharedPreferences.Editor.changePassword(id: String, replacement: String?) {
        if (replacement == null) return
        if (replacement.isEmpty()) {
            remove(pwKey(id))
        } else {
            // A transient Keystore failure must not destroy the previously sealed code.
            val sealedCode = SecretBox.seal(replacement)
            if (sealedCode.isNotEmpty()) putString(pwKey(id), sealedCode)
        }
    }

    fun settings(): AppSettings = AppSettings(
        tier = prefs.getInt(KEY_TIER, 0),
        showStats = prefs.getBoolean(KEY_STATS, true),
        keepScreenOn = prefs.getBoolean(KEY_KEEP_ON, true),
        bitrate = prefs.getInt("bitrate", 0),
        saveMode = prefs.getInt("saveMode", 0),
        smartMouse = prefs.getBoolean("smartMouse", false),
        simulateMouse = prefs.getBoolean("simulateMouse", false),
        immersiveMouse = prefs.getBoolean("immersiveMouse", false),
        sensitivity = prefs.getInt("sensitivity", 1),
        autoHideBar = prefs.getInt("autoHideBar", 1),
        avoidCutout = prefs.getBoolean("avoidCutout", true),
        autoUnlock = prefs.getBoolean("autoUnlock", false),
        fingerprint = prefs.getBoolean("fingerprint", false),
        fullKeyboard = prefs.getBoolean("physicalKeyboardV1", false),
        hangup = prefs.getBoolean("hangup", false),
        relay = prefs.getBoolean("relay", false),
    )

    fun saveSettings(s: AppSettings) {
        prefs.edit()
            .putInt(KEY_TIER, s.tier)
            .putBoolean(KEY_STATS, s.showStats)
            .putBoolean(KEY_KEEP_ON, s.keepScreenOn)
            .putInt("bitrate", s.bitrate)
            .putInt("saveMode", s.saveMode)
            .putBoolean("smartMouse", s.smartMouse)
            .putBoolean("simulateMouse", s.simulateMouse)
            .putBoolean("immersiveMouse", s.immersiveMouse)
            .putInt("sensitivity", s.sensitivity)
            .putInt("autoHideBar", s.autoHideBar)
            .putBoolean("avoidCutout", s.avoidCutout)
            .putBoolean("autoUnlock", s.autoUnlock)
            .putBoolean("fingerprint", s.fingerprint)
            .putBoolean("physicalKeyboardV1", s.fullKeyboard)
            .putBoolean("hangup", s.hangup)
            .putBoolean("relay", s.relay)
            .apply()
    }

    private fun pwKey(id: String) = "pw-$id"

    private companion object {
        val favoritesLock = Any()
        const val KEY_DEVICES = "devices"
        const val KEY_TIER = "tier"
        const val KEY_STATS = "showStats"
        const val KEY_KEEP_ON = "keepScreenOn"
    }
}
