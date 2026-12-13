package com.opengv.controller.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.TextButton
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

/**
 * 远程协助页：页内直接是连接表单——输入对方电脑的地址与验证码即可进入对方桌面。
 * 手机端只做发起方（主控），不提供被控服务。
 */
@Composable
fun AssistScreen(
    initialTier: Int,
    onRecent: () -> Unit,
    onStart: (target: String, password: String, tier: Int, saveAs: String, rememberCode: Boolean) -> Unit,
) {
    Column(Modifier.fillMaxSize().background(Bg)) {
        Row(
            Modifier.fillMaxWidth().padding(start = 20.dp, end = 16.dp, top = 10.dp, bottom = 0.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text("远程协助", color = Ink, fontSize = 22.sp, lineHeight = 28.sp, fontWeight = FontWeight.Bold, modifier = Modifier.weight(1f))
            TextButton(onClick = onRecent) { Text("最近连接", color = BrandDeep) }
        }
        Text(
            "输入对方电脑的局域网地址和验证码，等待对方批准或进入桌面。手机端只发起、不接受被控。",
            color = InkDim,
            fontSize = 13.sp,
            lineHeight = 18.sp,
            modifier = Modifier.padding(start = 20.dp, end = 20.dp, bottom = 0.dp),
        )
        Box(Modifier.weight(1f).fillMaxWidth()) {
            ConnectScreen(
                initialTier = initialTier,
                embedded = true,
                onStart = onStart,
            )
        }
    }
}