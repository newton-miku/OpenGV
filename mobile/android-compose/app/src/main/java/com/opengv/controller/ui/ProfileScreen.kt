package com.opengv.controller.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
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
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.opengv.controller.account.AccountDirectoryRuntime
import com.opengv.controller.account.DirectoryPhase

/** 我的页：头像与账号卡 + 带图标的菜单行；设置与关于只保留在「设置」页。 */
@Composable
fun ProfileScreen(
    deviceCount: Int,
    version: String,
    onAccount: () -> Unit,
    onDevices: () -> Unit,
    onMessages: () -> Unit,
    onSettings: () -> Unit,
) {
    var helpOpen by remember { mutableStateOf(false) }
    val account = AccountDirectoryRuntime.state.collectAsState().value
    val snapshot = account.snapshot
    val signedOut = account.phase == DirectoryPhase.SIGNED_OUT
    Column(Modifier.fillMaxSize().background(Bg)) {
        Row(
            Modifier.fillMaxWidth().padding(start = 20.dp, top = 18.dp, bottom = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) { Text("我的", color = Ink, fontSize = 22.sp, lineHeight = 28.sp, fontWeight = FontWeight.Bold) }
        Column(
            Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(horizontal = 16.dp),
        ) {
            Row(
                Modifier
                    .fillMaxWidth()
                    .background(Panel, RoundedCornerShape(12.dp))
                    .border(1.dp, Hairline, RoundedCornerShape(12.dp))
                    .clickable(
                        interactionSource = remember { MutableInteractionSource() },
                        indication = null,
                        onClick = onAccount,
                    )
                    .padding(16.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                OgvIcon(OgvIcons.icHomeProfileAvatar, size = 56.dp, tint = null)
                Spacer(Modifier.width(14.dp))
                Column(Modifier.weight(1f)) {
                    Text(
                        snapshot?.username ?: if (signedOut) "登录账号" else "账号设备",
                        color = Ink,
                        fontSize = 15.sp,
                        lineHeight = 20.sp,
                        fontWeight = FontWeight.SemiBold,
                    )
                    Spacer(Modifier.height(3.dp))
                    Text(
                        when {
                            snapshot != null -> "我的账号 · ${snapshot.devices.size - 1} 台其他设备"
                            account.phase == DirectoryPhase.SIGNING_IN -> "正在登录…"
                            account.phase == DirectoryPhase.SIGNING_OUT -> "正在退出登录…"
                            account.phase == DirectoryPhase.REFRESHING -> "正在刷新设备…"
                            account.phase == DirectoryPhase.REMOVING -> "正在让设备退出登录…"
                            !signedOut -> "打开账号设备，刷新后查看"
                            else -> "登录后可查看同账号电脑并直接进入桌面"
                        },
                        color = InkDim,
                        fontSize = 13.sp,
                        lineHeight = 18.sp,
                    )
                }
                if (signedOut) {
                    Pill("登录", Brand)
                } else {
                    OgvIcon(OgvIcons.icArrowRight16, size = 16.dp, tint = null)
                }
            }

            SectionTitle("我的")
            CardBox(padding = 4) {
                Column(Modifier.padding(horizontal = 12.dp)) {
                    SettingRow("本机收藏", trailing = "$deviceCount 台", icon = OgvIcons.icHomeAllDevices, onClick = onDevices)
                    DividerLine()
                    SettingRow("消息中心", icon = OgvIcons.icHomeProfileMsg, onClick = onMessages)
                    DividerLine()
                    SettingRow("设置", icon = OgvIcons.icHomeProfileSetting, onClick = onSettings)
                }
            }

            SectionTitle("支持")
            CardBox(padding = 4) {
                Column(Modifier.padding(horizontal = 12.dp)) {
                    SettingRow(
                        "帮助与反馈",
                        icon = OgvIcons.icHomeProfileFeedback,
                        showChevron = !helpOpen,
                        onClick = { helpOpen = !helpOpen },
                    )
                    if (helpOpen) {
                        Text(
                            "同账号电脑从设备页的「全部设备」进入。局域网连接无需账号，" +
                                "在 Windows 电脑的「设置 → 安全」开启局域网协助，按显示的地址、端口和验证码连接。" +
                                "若电脑提示确认，请等待对方同意。",
                            color = InkDim,
                            fontSize = 12.sp,
                            lineHeight = 17.sp,
                            modifier = Modifier.padding(bottom = 12.dp, top = 2.dp),
                        )
                    }
                }
            }
            Spacer(Modifier.height(26.dp))
            Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.Center) {
                Text("Version：" + version, color = InkFaint, fontSize = 12.sp, lineHeight = 17.sp)
            }
            Spacer(Modifier.height(24.dp))
        }
    }
}
