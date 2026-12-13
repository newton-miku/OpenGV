package com.opengv.controller.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextFieldDefaults
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.opengv.controller.session.ConnectionFeedback
import com.opengv.controller.data.isDesktopAddress
import com.opengv.controller.data.normalizeAddress

@Composable
fun ConnectScreen(
    initialTarget: String = "",
    initialName: String = "",
    initialTier: Int = 0,
    isFavorite: Boolean = false,
    embedded: Boolean = false,
    onBack: () -> Unit = {},
    onStart: (target: String, password: String, tier: Int, saveAs: String, rememberCode: Boolean) -> Unit,
) {
    var target by remember { mutableStateOf(initialTarget) }
    val validAddress = isDesktopAddress(target)
    var password by remember { mutableStateOf("") }
    var name by remember { mutableStateOf(initialName) }
    var tier by remember { mutableStateOf(initialTier) }
    var saveFavorite by remember { mutableStateOf(isFavorite) }
    val validCode = ConnectionFeedback.validLocalCode(password)
    var rememberCode by remember { mutableStateOf(false) }

    Column(Modifier.fillMaxSize().background(Bg)) {
        if (!embedded) TopBar("局域网连接", onBack = onBack)
        Column(
            Modifier
                .fillMaxSize()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 16.dp),
            verticalArrangement = Arrangement.spacedBy(if (embedded) 8.dp else 14.dp),
        ) {
            Spacer(Modifier.height(if (embedded) 0.dp else 4.dp))
            Column {
                FieldLabel("局域网电脑地址")
                OutlinedTextField(
                    value = target,
                    onValueChange = { target = it.trim() },
                    readOnly = isFavorite,
                    isError = target.isNotBlank() && !validAddress,
                    supportingText = {
                        DesktopAddressHint(target, validAddress)
                    },
                    singleLine = true,
                    placeholder = { Text("例如 192.168.1.20:47000", color = InkDim) },
                    modifier = Modifier.fillMaxWidth(),
                    shape = RoundedCornerShape(8.dp),
                    colors = fieldColors(),
                )
            }
            Column {
                FieldLabel("局域网验证码")
                OutlinedTextField(
                    value = password,
                    onValueChange = { password = it.trim() },
                    singleLine = true,
                    visualTransformation = PasswordVisualTransformation(),
                    isError = password.isNotEmpty() && !validCode,
                    supportingText = if (password.isNotEmpty() && !validCode) {
                        { Text("验证码不能包含控制字符，最长 63 个 UTF-8 字节。") }
                    } else null,
                    placeholder = { Text("电脑「安全」页显示的局域网验证码", color = InkDim) },
                    modifier = Modifier.fillMaxWidth(),
                    shape = RoundedCornerShape(8.dp),
                    colors = fieldColors(),
                )
            }
            Column {
                FieldLabel("画面档位")
                Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                    TierChip("720p 30", tier == 0, Modifier.weight(1f)) { tier = 0 }
                    TierChip("1080p 60", tier == 1, Modifier.weight(1f)) { tier = 1 }
                    TierChip("4K 144", tier == 2, Modifier.weight(1f)) { tier = 2 }
                }
            }
            if (!isFavorite) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Column(Modifier.weight(1f)) {
                        Text("收藏这台电脑", color = Ink, fontSize = 15.sp)
                        Text("保存地址，成功显示桌面后计入最近连接。", color = InkDim, fontSize = 12.sp)
                    }
                    Switch(checked = saveFavorite, onCheckedChange = {
                        saveFavorite = it
                        if (!it) rememberCode = false
                    })
                }
            }
            if (saveFavorite && !isFavorite) {
                Column {
                    FieldLabel("电脑名称")
                    OutlinedTextField(
                        value = name,
                        onValueChange = { name = it },
                        singleLine = true,
                        placeholder = { Text("办公室电脑", color = InkDim) },
                        modifier = Modifier.fillMaxWidth(),
                        shape = RoundedCornerShape(8.dp),
                        colors = fieldColors(),
                    )
                }
            }
            if (saveFavorite) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Column(Modifier.weight(1f)) {
                        Text("记住本次验证码", color = Ink, fontSize = 15.sp)
                        Text("成功显示桌面后才加密保存。", color = InkDim, fontSize = 12.sp)
                    }
                    Switch(checked = rememberCode, onCheckedChange = { rememberCode = it })
                }
            }
            PrimaryAction(
                text = "进入桌面",
                enabled = validAddress && password.isNotBlank() && validCode,
            ) {
                val clean = normalizeAddress(target)
                val saveAs = if (saveFavorite && !isFavorite) name.trim().ifEmpty { clean } else ""
                onStart(clean, password, tier, saveAs, saveFavorite && rememberCode)
            }
            Text(
                "请在同一可信局域网内连接；若电脑端启用了请求确认，需等待对方同意。",
                color = InkDim,
                fontSize = 12.sp,
                lineHeight = 17.sp,
            )
            Spacer(Modifier.height(24.dp))
        }
    }
}

@Composable
internal fun DesktopAddressHint(address: String, valid: Boolean) {
    val text = when {
        address.isBlank() -> "在电脑「设置 → 安全 → 允许局域网协助」查看地址和端口。"
        !valid -> "请输入私网 IPv4 地址，可带端口（1–65535）；不支持九位设备 ID、域名或公网地址。"
        normalizeAddress(address).startsWith("127.") -> "回环地址指向这台手机，仅用于本机测试。"
        else -> "使用电脑显示的端口；省略时使用 47000。"
    }
    Text(text, color = if (address.isNotBlank() && !valid) Bad else InkDim, fontSize = 12.sp, lineHeight = 17.sp)
}

@Composable
private fun TierChip(text: String, selected: Boolean, modifier: Modifier, onClick: () -> Unit) {
    Row(
        modifier = modifier
            .background(if (selected) SelectedBg else Panel, RoundedCornerShape(8.dp))
            .border(
                1.dp,
                if (selected) Accent else Hairline,
                RoundedCornerShape(8.dp),
            )
            .clickable { onClick() }
            .padding(vertical = 12.dp),
        horizontalArrangement = Arrangement.Center,
    ) { Text(text, color = if (selected) Accent else InkDim, fontSize = 13.sp) }
}

@Composable
fun fieldColors() = TextFieldDefaults.colors(
    focusedContainerColor = Panel,
    unfocusedContainerColor = Panel,
    focusedTextColor = Ink,
    unfocusedTextColor = Ink,
    cursorColor = Accent,
    focusedIndicatorColor = Accent,
    unfocusedIndicatorColor = Divider,
)
