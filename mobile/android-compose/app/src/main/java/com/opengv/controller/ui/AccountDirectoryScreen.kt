package com.opengv.controller.account

import android.os.SystemClock
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.opengv.controller.ui.*
import kotlinx.coroutines.delay

@Composable
fun AccountDirectoryScreen(
    onBack: () -> Unit,
    onEnterDesktop: (id: String, name: String, ticket: String) -> Unit,
) {
    val context = LocalContext.current
    val authority = AccountDirectoryRuntime.policy
    val page = remember { Any() }
    // Capture the state that actually rendered these buttons; a late click cannot adopt a newer version.
    val state = AccountDirectoryRuntime.state.collectAsState().value
    DisposableEffect(page) {
        authority.attach(page)
        onDispose { authority.detach(page) }
    }
    var origin by remember { mutableStateOf(com.opengv.controller.BuildConfig.ACCOUNT_ORIGIN) }
    var confirmExit by remember { mutableStateOf<Long?>(null) }
    var fresh by remember(state.validUntil) { mutableStateOf(SystemClock.elapsedRealtime() < state.validUntil) }
    LaunchedEffect(state.validUntil) {
        if (fresh) { delay((state.validUntil - SystemClock.elapsedRealtime()).coerceAtLeast(0)); fresh = false }
    }

    Column(Modifier.fillMaxSize().background(Bg).imePadding()) {
        TopBar("账号设备", onBack = onBack)
        Column(
            Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 16.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            if (state.message.isNotBlank()) CardBox { Text(state.message, color = Ink, fontSize = 14.sp) }
            when (state.phase) {
                DirectoryPhase.SIGNED_OUT -> LoginForm(origin, { origin = it }) { service, name, password ->
                    AccountDirectoryRuntime.login(context, page, state.version, service, name, password)
                }
                DirectoryPhase.SIGNING_IN -> CardBox {
                    Text("正在登录并验证设备目录…", color = Ink)
                    TextButton(onClick = { authority.logout(page, state.version) }) { Text("取消登录") }
                }
                DirectoryPhase.SIGNING_OUT -> CardBox { Text("本机已清除登录，正在向服务确认撤销…", color = Ink) }
                else -> {
                    CardBox {
                        Text("我的设备", color = Ink, fontSize = 20.sp, fontWeight = FontWeight.SemiBold)
                        state.snapshot?.let { Text("当前账号 · ${it.username}", color = Ink, fontSize = 14.sp) }
                        Text(state.origin, color = InkDim, fontSize = 13.sp)
                        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                            TextButton(onClick = { authority.refresh(page, state.version) },
                                enabled = state.phase == DirectoryPhase.READY) {
                                Text(if (state.phase == DirectoryPhase.REFRESHING) "正在刷新…" else "刷新设备")
                            }
                            TextButton(onClick = { confirmExit = state.version }) { Text("退出账号") }
                        }
                    }
                    DeviceCards(state, fresh) { device ->
                        authority.issue(page, state.version, device.id)?.let { ticket ->
                            onEnterDesktop(device.id, device.name, ticket)
                        }
                    }
                }
            }
            Spacer(Modifier.height(10.dp))
        }
    }
    if (confirmExit == state.version && state.phase in listOf(DirectoryPhase.READY, DirectoryPhase.REFRESHING)) {
        AlertDialog(
            onDismissRequest = { confirmExit = null }, title = { Text("退出账号？") },
            text = { Text("会结束此账号的桌面会话，并尝试撤销服务端登录。之后可重新登录或切换账号。") },
            confirmButton = { TextButton(onClick = { confirmExit = null; authority.logout(page, state.version) }) { Text("退出") } },
            dismissButton = { TextButton(onClick = { confirmExit = null }) { Text("取消") } },
        )
    }
}

@Composable
private fun LoginForm(origin: String, onOrigin: (String) -> Unit, submit: (String, String, String) -> Unit) {
    var name by remember { mutableStateOf("") }
    var password by remember { mutableStateOf("") } // no rememberSaveable / SavedStateHandle / preferences
    var confirm by remember { mutableStateOf(false) }
    val service = accountOrigin(origin)
    CardBox {
        Text("登录账号设备目录", color = Ink, fontSize = 20.sp, fontWeight = FontWeight.SemiBold)
        Text("填写你信任的 OpenGV 部署，与电脑使用同一账号服务。", color = InkDim, fontSize = 14.sp)
        Spacer(Modifier.height(14.dp))
        OutlinedTextField(origin, onOrigin, modifier = Modifier.fillMaxWidth(), singleLine = true,
            label = { Text("HTTPS 服务源地址") }, placeholder = { Text("https://your-server.example") },
            isError = origin.isNotBlank() && service == null,
            supportingText = { Text(if (origin.isNotBlank() && service == null) DirectoryMessage.ORIGIN else "域名和可选端口，不含路径。") },
            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri))
        OutlinedTextField(name, { name = it }, modifier = Modifier.fillMaxWidth(), singleLine = true,
            label = { Text("账号") }, keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Email))
        Spacer(Modifier.height(8.dp))
        OutlinedTextField(password, { password = it }, modifier = Modifier.fillMaxWidth(), singleLine = true,
            visualTransformation = PasswordVisualTransformation(), label = { Text("账号密码") },
            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Password))
        Spacer(Modifier.height(14.dp))
        PrimaryAction("登录", enabled = service != null && name.isNotBlank() && password.isNotEmpty()) { confirm = true }
    }
    Text("登录只获取目录，不会连接电脑。密码和登录令牌不会写入本机存储；应用进程结束或更新后须重新登录。", color = InkDim, fontSize = 13.sp)
    if (confirm && service != null) AlertDialog(
        onDismissRequest = { confirm = false }, title = { Text("确认账号服务") },
        text = { Text("将向 $service 提交登录。请核对这是你信任的 OpenGV 部署；若不认识这个地址，请取消。") },
        confirmButton = { TextButton(onClick = {
            confirm = false; val submitted = password; password = ""; submit(service, name, submitted)
        }) { Text("确认登录") } },
        dismissButton = { TextButton(onClick = { confirm = false }) { Text("取消") } },
    )
}

@Composable
private fun DeviceCards(state: DirectoryState, fresh: Boolean, enter: (DirectoryDevice) -> Unit) {
    val snapshot = state.snapshot ?: return
    if (!fresh || state.entered) {
        Text(if (!fresh) "设备状态已过期。请刷新后再进入桌面。" else "进入请求已发出。如需再次进入，请先刷新设备。", color = Ink, fontSize = 14.sp)
    }
    if (snapshot.devices.size == 1) Text("账号下目前只有本机。请在电脑上登录同一服务与账号，并开启远程协助接收。", color = InkDim, fontSize = 14.sp)
    val rows = snapshot.devices.sortedWith(compareBy<DirectoryDevice> { it.id == snapshot.self }.thenByDescending { it.online })
    for (device in rows) {
        val self = device.id == snapshot.self
        CardBox {
            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                TinyIcon(if (self) IconKind.Device else IconKind.Screen, Brand, size = 23)
                Column(Modifier.weight(1f)) {
                    Text(device.name, fontWeight = FontWeight.Medium, color = Ink)
                    Text("ID ${device.id.chunked(3).joinToString(" ")}", color = InkDim, fontSize = 13.sp)
                }
                Pill(when { self -> "本机"; !fresh -> "待刷新"; device.online -> "在线"; else -> "离线" },
                    if (fresh && device.online && !self) Good else InkDim)
            }
            if (!self) {
                Spacer(Modifier.height(8.dp))
                Button(onClick = { enter(device) }, enabled = fresh && !state.entered && device.online,
                    modifier = Modifier.fillMaxWidth()) { Text("进入桌面") }
            }
        }
    }
    Text("在线不代表已获控制权。点击进入桌面后，仍以电脑的接收设置和实际授权结果为准。", color = InkDim, fontSize = 13.sp)
}
