package com.opengv.controller.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.opengv.controller.data.Device
import com.opengv.controller.data.isDesktopAddress
import com.opengv.controller.data.normalizeAddress

@Composable
fun DeviceEditScreen(
    device: Device?,
    hasSavedPassword: Boolean,
    onBack: () -> Unit,
    onSave: (Device, String?) -> Unit,
    onDelete: (String) -> Unit,
) {
    var name by remember { mutableStateOf(device?.name ?: "") }
    var address by remember { mutableStateOf(device?.address ?: "") }
    val validAddress = isDesktopAddress(address)
    var note by remember { mutableStateOf(device?.note ?: "") }
    var password by remember(device?.id) { mutableStateOf("") }
    var forgetCode by remember(device?.id) { mutableStateOf(false) }
    val addressChanged = device != null && normalizeAddress(device.address) != normalizeAddress(address)

    Column(Modifier.fillMaxSize().background(Bg)) {
        TopBar(if (device == null) "添加本机收藏" else "编辑收藏", onBack = onBack) {
            if (device != null) {
                TextButton(onClick = { onDelete(device.id) }) { Text("删除", color = Bad) }
            }
        }
        Column(
            Modifier
                .fillMaxSize()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 16.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            Column {
                FieldLabel("名称")
                OutlinedTextField(
                    value = name,
                    onValueChange = { name = it },
                    singleLine = true,
                    placeholder = { Text("办公室电脑", color = InkDim) },
                    modifier = Modifier.fillMaxWidth(),
                    shape = RoundedCornerShape(12.dp),
                    colors = fieldColors(),
                )
            }
            Column {
                FieldLabel("局域网电脑地址")
                OutlinedTextField(
                    value = address,
                    onValueChange = { address = it.trim() },
                    isError = address.isNotBlank() && !validAddress,
                    supportingText = {
                        DesktopAddressHint(address, validAddress)
                    },
                    singleLine = true,
                    placeholder = { Text("例如 192.168.1.20:47000", color = InkDim) },
                    modifier = Modifier.fillMaxWidth(),
                    shape = RoundedCornerShape(12.dp),
                    colors = fieldColors(),
                )
            }
            Column {
                FieldLabel("局域网验证码")
                OutlinedTextField(
                    value = password,
                    onValueChange = { password = it.trim(); forgetCode = false },
                    singleLine = true,
                    visualTransformation = PasswordVisualTransformation(),
                    placeholder = {
                        val hint = when {
                            forgetCode -> "保存后会移除已存验证码"
                            hasSavedPassword && !addressChanged -> "留空保留已存验证码"
                            else -> "可留空，进入桌面时再输入"
                        }
                        Text(hint, color = InkDim)
                    },
                    modifier = Modifier.fillMaxWidth(),
                    shape = RoundedCornerShape(12.dp),
                    colors = fieldColors(),
                )
                if (hasSavedPassword && !addressChanged) {
                    TextButton(onClick = { password = ""; forgetCode = !forgetCode }) {
                        Text(if (forgetCode) "取消移除" else "移除已存验证码", color = Brand)
                    }
                }
            }
            Column {
                FieldLabel("备注")
                OutlinedTextField(
                    value = note,
                    onValueChange = { note = it },
                    singleLine = true,
                    placeholder = { Text("家里 / 公司", color = InkDim) },
                    modifier = Modifier.fillMaxWidth(),
                    shape = RoundedCornerShape(12.dp),
                    colors = fieldColors(),
                )
            }
            PrimaryAction(
                text = "保存",
                enabled = name.isNotBlank() && validAddress,
            ) {
                val clean = normalizeAddress(address)
                val base = device ?: Device(id = "", name = name, address = clean)
                val replacement = if (forgetCode) "" else password.takeIf { it.isNotEmpty() }
                onSave(base.copy(name = name.trim(), address = clean, note = note), replacement)
            }
            Text(
                "主动保存的新验证码只存入本机密钥库。更改电脑地址后，原地址的验证码不会带入。",
                color = InkDim,
                fontSize = 11.sp,
            )
            Spacer(Modifier.height(24.dp))
        }
    }
}
