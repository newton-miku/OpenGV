package com.opengv.controller.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Box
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
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

/** 本机被控页：把设备 ID 与验证码交给对方，对方在电脑端输入即可接管本机画面。 */
@Composable
fun ControlledScreen(
    deviceId: String,
    code: String,
    allowControl: Boolean,
    allowClipboard: Boolean,
    allowFile: Boolean,
    onRefreshCode: () -> Unit,
    onAllowControl: (Boolean) -> Unit,
    onAllowClipboard: (Boolean) -> Unit,
    onAllowFile: (Boolean) -> Unit,
    onBack: () -> Unit,
) {
    Column(Modifier.fillMaxSize().background(Bg)) {
        TopBar("接受远程协助", onBack)
        Column(
            modifier = Modifier
                .fillMaxSize()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 16.dp),
        ) {
            Box(
                Modifier
                    .fillMaxWidth()
                    .background(
                        Brush.linearGradient(listOf(Brand, BrandDeep)),
                        RoundedCornerShape(20.dp),
                    )
                    .padding(18.dp),
            ) {
                Column {
                    Text("本机设备 ID", color = Color(0xCCFFFFFF), fontSize = 12.sp)
                    Spacer(Modifier.height(6.dp))
                    Text(
                        text = deviceId,
                        color = Color.White,
                        fontSize = 30.sp,
                        fontWeight = FontWeight.Bold,
                        letterSpacing = 2.sp,
                    )
                    Spacer(Modifier.height(14.dp))
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Column(Modifier.weight(1f)) {
                            Text("验证码", color = Color(0xCCFFFFFF), fontSize = 12.sp)
                            Text(
                                text = code,
                                color = Color.White,
                                fontSize = 26.sp,
                                fontWeight = FontWeight.Bold,
                                letterSpacing = 6.sp,
                            )
                        }
                        Box(
                            Modifier
                                .background(Color(0x33FFFFFF), RoundedCornerShape(12.dp))
                                .clickable(
                                    interactionSource = remember { MutableInteractionSource() },
                                    indication = null,
                                    onClick = onRefreshCode,
                                )
                                .padding(horizontal = 14.dp, vertical = 8.dp),
                        ) { Text("换一个", color = Color.White, fontSize = 13.sp) }
                    }
                    Spacer(Modifier.height(12.dp))
                    Text(
                        text = "把这组 ID 与验证码交给对方，对方在电脑上发起协助后，这里会弹出授权确认。",
                        color = Color(0xCCFFFFFF),
                        fontSize = 12.sp,
                        lineHeight = 18.sp,
                    )
                }
            }
            Spacer(Modifier.height(14.dp))
            SectionTitle("允许对方")
            CardBox(padding = 4) {
                SwitchRow(
                    title = "控制本机画面",
                    desc = "对方可以查看屏幕并发送键鼠操作",
                    checked = allowControl,
                ) { onAllowControl(it) }
                DividerLine()
                SwitchRow(
                    title = "同步剪贴板",
                    desc = "双向同步文字剪贴板，不传输图片",
                    checked = allowClipboard,
                ) { onAllowClipboard(it) }
                DividerLine()
                SwitchRow(
                    title = "文件传输",
                    desc = "允许对方读取与写入本机共享目录",
                    checked = allowFile,
                ) { onAllowFile(it) }
            }
            SectionTitle("安全")
            CardBox {
                KeyValue("当前状态", if (allowControl) "等待对方发起" else "已暂停接受")
                DividerLine()
                KeyValue("连接方式", "由控制端发起，直连优先")
                DividerLine()
                KeyValue("授权确认", "每次连接都需要本机确认")
                Spacer(Modifier.height(10.dp))
                Text(
                    text = "关闭「控制本机画面」会立刻结束正在进行的会话。验证码只对本次协助有效，换一个之后旧验证码立即失效。",
                    color = InkDim,
                    fontSize = 12.sp,
                    lineHeight = 18.sp,
                )
            }
            Spacer(Modifier.height(24.dp))
        }
    }
}