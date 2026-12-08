package org.opengv.controller.home

import org.json.JSONObject

internal sealed interface AccountPage {
    class Login(val origin: String?, val note: String = "") : AccountPage
    class Saved(val origin: String?, val note: String) : AccountPage
    class Ready(val origin: String, val directory: HomeDirectory) : AccountPage
}

internal class HomeDevice(val id: String, val name: String, val online: Boolean)
internal class HomeDirectory(val username: String, val deviceId: String, val devices: List<HomeDevice>) {
    companion object {
        /** The Go client has already validated the server snapshot. Only read current account directory fields. */
        fun parse(json: String): HomeDirectory {
            require(json.length <= 65536)
            val root = JSONObject(json)
            val username = root.get("username") as String
            val self = root.get("deviceId") as String
            require(AccountPolicy.username(username) == username && AccountPolicy.deviceId(self))
            val list = root.getJSONArray("devices")
            require(list.length() in 1..32)
            val ids = HashSet<String>()
            val rows = (0 until list.length()).map { index ->
                val item = list.getJSONObject(index)
                val id = item.get("id") as String
                val name = item.get("name") as String
                val online = item.get("online") as Boolean
                require(AccountPolicy.deviceId(id) && ids.add(id) && name.isNotBlank() &&
                    name.toByteArray(Charsets.UTF_8).size <= 128 && name.none { it.isISOControl() })
                val label = name.filterNot { Character.getType(it) == Character.FORMAT.toInt() }.ifBlank { "未命名设备" }
                HomeDevice(id, label, online)
            }
            require(self in ids)
            return HomeDirectory(username, self, rows)
        }
    }
}
