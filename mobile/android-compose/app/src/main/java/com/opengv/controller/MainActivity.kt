package com.opengv.controller

import android.content.Intent
import android.widget.Toast
import android.net.Uri
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.mutableStateMapOf
import java.net.InetSocketAddress
import java.net.Socket
import java.util.concurrent.Future
import java.util.concurrent.LinkedBlockingQueue
import java.util.concurrent.ThreadPoolExecutor
import java.util.concurrent.TimeUnit
import androidx.navigation.NavType
import androidx.navigation.compose.NavHost
import androidx.navigation.compose.composable
import androidx.navigation.compose.rememberNavController
import androidx.navigation.navArgument
import com.opengv.controller.account.AccountDirectoryScreen
import com.opengv.controller.data.Device
import com.opengv.controller.data.Store
import com.opengv.controller.data.favoriteForConnection
import com.opengv.controller.data.isDesktopAddress
import com.opengv.controller.data.normalizeAddress
import com.opengv.controller.session.SessionActivity
import com.opengv.controller.ui.AppScaffold
import com.opengv.controller.ui.AssistScreen
import com.opengv.controller.ui.Bad
import com.opengv.controller.ui.ConnectScreen
import com.opengv.controller.ui.DeviceEditScreen
import com.opengv.controller.ui.HomeScreen
import com.opengv.controller.ui.MessagesScreen
import com.opengv.controller.ui.RecentConnectionsSheet
import com.opengv.controller.ui.OgvPageTheme
import com.opengv.controller.ui.ProfileScreen
import com.opengv.controller.ui.SettingsScreen

class MainActivity : ComponentActivity() {

    private lateinit var store: Store
    private var devices by mutableStateOf(emptyList<Device>())

    // 设备在线状态：id -> online / offline / checking（探测中）。探测只做 TCP 连通性检查；
    // 被控端逐个接受连接，探测不会打断已有会话。
    private val statuses = mutableStateMapOf<String, String>()
    private val probe = ThreadPoolExecutor(4, 4, 0L, TimeUnit.MILLISECONDS, LinkedBlockingQueue())
    private val probeTickets = mutableMapOf<String, Long>()
    private val probeAddresses = mutableMapOf<String, String>()
    private val probeRequests = mutableMapOf<String, ProbeRequest>()
    private var nextProbeTicket = 0L
    private var activityDestroyed = false

    private class ProbeRequest {
        @Volatile var future: Future<*>? = null
        @Volatile var socket: Socket? = null

        fun cancel() {
            future?.cancel(true)
            try { socket?.close() } catch (_: Exception) { }
        }
    }

    /** Each active endpoint gets one probe; tickets prevent late results from changing a newer state. */
    private fun probeDevices(force: Boolean = false) {
        if (activityDestroyed) return
        val list = devices
        val alive = list.map { it.id }.toSet()
        statuses.keys.filter { it !in alive }.forEach { id ->
            statuses.remove(id)
            probeTickets.remove(id)
            probeAddresses.remove(id)
            probeRequests.remove(id)?.cancel()
        }
        list.forEach { d ->
            val address = normalizeAddress(d.address)
            val addressChanged = probeAddresses[d.id] != address
            if (!force && !addressChanged && statuses[d.id] == "checking") return@forEach

            probeRequests.remove(d.id)?.cancel()
            val ticket = ++nextProbeTicket
            probeTickets[d.id] = ticket
            probeAddresses[d.id] = address
            statuses[d.id] = "checking"
            val request = ProbeRequest()
            probeRequests[d.id] = request
            request.future = probe.submit {
                val ok = reachable(address, request)
                runOnUiThread {
                    if (activityDestroyed) return@runOnUiThread
                    val current = devices.firstOrNull { it.id == d.id }
                    if (probeTickets[d.id] == ticket && current != null && normalizeAddress(current.address) == address) {
                        statuses[d.id] = if (ok) "online" else "offline"
                        probeRequests.remove(d.id)
                    }
                }
            }
        }
        probe.purge()
    }

    private fun reachable(address: String, request: ProbeRequest): Boolean {
        val target = normalizeAddress(address)
        if (!isDesktopAddress(target)) return false
        val host = target.substringBefore(':')
        val port = target.substringAfter(':', "47000").toIntOrNull() ?: return false
        val socket = Socket()
        request.socket = socket
        return try {
            if (Thread.currentThread().isInterrupted) false
            else { socket.connect(InetSocketAddress(host, port), 2000); true }
        } catch (_: Exception) {
            false
        } finally {
            request.socket = null
            try { socket.close() } catch (_: Exception) { }
        }
    }

    override fun onDestroy() {
        activityDestroyed = true
        probeTickets.clear()
        probeRequests.values.forEach { it.cancel() }
        probeRequests.clear()
        probe.purge()
        probe.shutdownNow()
        super.onDestroy()
    }

    override fun onResume() {
        super.onResume()
        // The session records presentation while this activity is paused.
        devices = store.devices()
        probeDevices()
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        store = Store(this)
        devices = store.devices()
        setContent {
            OgvPageTheme {
                val nav = rememberNavController()
                var settings by remember { mutableStateOf(store.settings()) }
                var recentOpen by remember { mutableStateOf(false) }
                var pendingDelete by remember { mutableStateOf<Device?>(null) }

                fun reload() {
                    devices = store.devices()
                    settings = store.settings()
                    probeDevices(force = true)
                }

                fun goTab(key: String) {
                    nav.navigate(key) {
                        launchSingleTop = true
                        popUpTo("home")
                    }
                }

                fun demo() {
                    startActivity(
                        Intent(this@MainActivity, SessionActivity::class.java)
                            .putExtra(SessionActivity.EXTRA_SYNTHETIC, true)
                            .putExtra(SessionActivity.EXTRA_NAME, "演示画面")
                            .putExtra(SessionActivity.EXTRA_TIER, settings.tier),
                    )
                }

                fun openLAN(target: String, password: String, tier: Int, saveAs: String, favoriteId: String?, rememberCode: Boolean = false) {
                    val address = normalizeAddress(target)
                    if (!isDesktopAddress(address) || password.isBlank()) return
                    val selected = favoriteForConnection(store.devices(), favoriteId, address, saveAs)
                    if (favoriteId != null && selected == null) {
                        Toast.makeText(this, "收藏已变更，请返回设备列表。", Toast.LENGTH_SHORT).show()
                        return
                    }
                    val saved = selected?.let { if (it.id.isEmpty()) store.upsert(it) else it }
                    if (selected?.id == "") reload()
                    val session = Intent(this, SessionActivity::class.java)
                        .putExtra(SessionActivity.EXTRA_TARGET, address)
                        .putExtra(SessionActivity.EXTRA_PASSWORD, password)
                        .putExtra(SessionActivity.EXTRA_TIER, tier)
                        .putExtra(SessionActivity.EXTRA_NAME, saved?.name ?: address)
                    if (saved != null) {
                        session.putExtra(SessionActivity.EXTRA_FAVORITE_ID, saved.id)
                        // This flag never applies to the directory or demo routes.
                        session.putExtra(SessionActivity.EXTRA_REMEMBER_FAVORITE_CODE, rememberCode)
                    }
                    startActivity(session)
                }

                fun clearVisits(shown: List<Device>) {
                    store.clearRecent(shown)
                    devices = store.devices()
                }

                fun connectDevice(d: Device) {
                    if (statuses[d.id] == "offline") {
                        Toast.makeText(this, "设备已离线，请刷新状态后重试。", Toast.LENGTH_SHORT).show()
                        return
                    }
                    if (!isDesktopAddress(d.address)) {
                        nav.navigate("edit/" + Uri.encode(d.id))
                        return
                    }
                    val pw = store.passwordOf(d.id)
                    if (pw.isEmpty()) {
                        nav.navigate("connect?favorite=" + Uri.encode(d.id))
                    } else {
                        openLAN(d.address, pw, settings.tier, "", d.id)
                    }
                }

                NavHost(navController = nav, startDestination = "home") {
                    composable("home") {
                        AppScaffold("home", onTab = { key -> goTab(key) }) {
                            HomeScreen(
                                devices = devices,
                                statuses = statuses,
                                onRecent = { recentOpen = true },
                                onAccountDevices = { nav.navigate("directory") { launchSingleTop = true } },
                                onRefresh = { probeDevices(force = true) },
                                onOpen = { d -> connectDevice(d) },
                                onEdit = { d -> nav.navigate("edit/" + Uri.encode(d.id)) },
                                onAdd = { nav.navigate("connect") },
                            )
                        }
                    }
                    composable("assist") {
                        AppScaffold("assist", onTab = { key -> goTab(key) }) {
                            AssistScreen(
                                initialTier = settings.tier,
                                onRecent = { recentOpen = true },
                                onStart = { target, password, tier, saveAs, rememberCode ->
                                    openLAN(target, password, tier, saveAs, null, rememberCode)
                                },
                            )
                        }
                    }
                    composable("messages") {
                        AppScaffold("messages", onTab = { key -> goTab(key) }) {
                            MessagesScreen(devices, statuses, onOpen = ::connectDevice, onClear = ::clearVisits,
                                onRefresh = { probeDevices(force = true) }, onBack = { nav.popBackStack() })
                        }
                    }
                    composable("profile") {
                        AppScaffold("profile", onTab = { key -> goTab(key) }) {
                            ProfileScreen(
                                deviceCount = devices.size,
                                version = BuildConfig.VERSION_NAME,
                                onAccount = { nav.navigate("directory") { launchSingleTop = true } },
                                onDevices = { goTab("home") },
                                onMessages = { goTab("messages") },
                                onSettings = { nav.navigate("settings") },
                            )
                        }
                    }
                    composable("directory") {
                        AccountDirectoryScreen(
                            onBack = { nav.popBackStack() },
                            onEnterDesktop = { id, name, ticket ->
                                // Keep the directory on the back stack. Only its explicit button issues a ticket.
                                startActivity(
                                    Intent(this@MainActivity, SessionActivity::class.java)
                                        .putExtra(SessionActivity.EXTRA_TARGET, id)
                                        .putExtra(SessionActivity.EXTRA_NAME, name)
                                        .putExtra(SessionActivity.EXTRA_DIRECTORY_TICKET, ticket)
                                        .putExtra(SessionActivity.EXTRA_TIER, settings.tier),
                                )
                            },
                        )
                    }
                    composable(
                        "connect?favorite={favorite}",
                        arguments = listOf(navArgument("favorite") {
                            type = NavType.StringType
                            defaultValue = ""
                        }),
                    ) { entry ->
                        val id = entry.arguments?.getString("favorite")?.takeIf { it.isNotEmpty() }
                        val existing = devices.firstOrNull { it.id == id }
                        if (id != null && existing == null) {
                            LaunchedEffect(entry) { nav.popBackStack() }
                            return@composable
                        }
                        ConnectScreen(
                            initialTarget = existing?.address.orEmpty(),
                            initialName = existing?.name.orEmpty(),
                            isFavorite = existing != null,
                            initialTier = settings.tier,
                            onBack = { nav.popBackStack() },
                            onStart = { target, password, tier, saveAs, rememberCode ->
                                openLAN(target, password, tier, saveAs, id, rememberCode)
                            },
                        )
                    }
                    composable(
                        "edit/{id}",
                        arguments = listOf(navArgument("id") { type = NavType.StringType }),
                    ) { entry ->
                        val id = entry.arguments?.getString("id") ?: "new"
                        val existing = devices.firstOrNull { it.id == id }
                        if (id != "new" && existing == null) {
                            LaunchedEffect(entry) { nav.popBackStack() }
                            return@composable
                        }
                        DeviceEditScreen(
                            device = existing,
                            hasSavedPassword = existing != null && store.hasSavedPassword(existing.id),
                            onBack = { nav.popBackStack() },
                            onSave = { d, replacement ->
                                store.upsert(d, replacement)
                                reload()
                                nav.popBackStack()
                            },
                            onDelete = { target -> pendingDelete = devices.firstOrNull { it.id == target } },
                        )
                    }
                    composable("settings") {
                        SettingsScreen(
                            settings = settings,
                            version = BuildConfig.VERSION_NAME,
                            onBack = { nav.popBackStack() },
                            onDemo = { demo() },
                            onSave = { s ->
                                store.saveSettings(s)
                                settings = s
                            },
                        )
                    }
                }

                if (recentOpen) {
                    RecentConnectionsSheet(
                        devices, statuses,
                        onOpen = { recentOpen = false; connectDevice(it) },
                        onClear = ::clearVisits,
                        onRefresh = { probeDevices(force = true) },
                        onDismiss = { recentOpen = false },
                    )
                }

                pendingDelete?.let { d ->
                    AlertDialog(
                        onDismissRequest = { pendingDelete = null },
                        title = { Text("删除设备") },
                        text = { Text("确定删除「" + d.name + "」吗？已保存的验证码会一并清除。") },
                        confirmButton = {
                            TextButton(onClick = {
                                store.remove(d.id)
                                reload()
                                pendingDelete = null
                                nav.popBackStack()
                            }) { Text("删除", color = Bad) }
                        },
                        dismissButton = {
                            TextButton(onClick = { pendingDelete = null }) { Text("取消") }
                        },
                    )
                }
            }
        }
    }
}