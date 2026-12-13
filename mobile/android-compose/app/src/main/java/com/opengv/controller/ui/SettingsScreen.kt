package com.opengv.controller.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.opengv.controller.data.AppSettings

private val TIERS = listOf(0 to "流畅 30 FPS", 1 to "清晰 60 FPS", 2 to "超清 144 FPS")
private val BITRATES = listOf(0, 2, 4, 8)
private val SAVE_MODES = listOf("关闭", "移动网络", "所有计费网络")
private val SENSITIVITY = listOf("低", "中", "高")
private val AUTO_HIDE = com.opengv.controller.session.AUTO_HIDE_LABELS

@Composable
fun SettingsScreen(
    settings: AppSettings,
    version: String,
    onBack: () -> Unit,
    onDemo: () -> Unit,
    onSave: (AppSettings) -> Unit,
) {
    Column(Modifier.fillMaxSize().background(Bg)) {
        TopBar("设置", onBack)
        Column(
            modifier = Modifier
                .fillMaxSize()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 16.dp),
        ) {
            Spacer(Modifier.height(4.dp))
            SectionTitle("画质")
            CardBox(padding = 6) {
                TIERS.forEachIndexed { index, item ->
                    if (index > 0) DividerLine()
                    SettingRow(
                        title = item.second,
                        desc = when (item.first) {
                            0 -> "带宽更省，首帧更快"
                            1 -> "细节清晰，建议 Wi-Fi"
                            else -> "144 帧 45 Mbps，需要被控端显示器与网络支持"
                        },
                        trailing = if (settings.tier == item.first) "已选" else "",
                        showChevron = false,
                        onClick = { onSave(settings.copy(tier = item.first)) },
                    )
                }
            }
            CardBox(padding = 4) {
                SettingRow(
                    title = "自定义码率",
                    desc = "新会话的默认码率，主机可能按网络下调；超清 144 FPS 档位固定 45 Mbps",
                    trailing = if (settings.bitrate == 0) "跟随档位" else "${settings.bitrate} Mbps",
                    onClick = {
                        val at = BITRATES.indexOf(settings.bitrate).let { if (it < 0) 0 else it }
                        onSave(settings.copy(bitrate = BITRATES[(at + 1) % BITRATES.size]))
                    },
                )
                DividerLine()
                SettingRow(
                    title = "省流",
                    desc = "按网络自动请求 1 Mbps、15 FPS，离开后恢复。会话中手动选择优先。",
                    trailing = SAVE_MODES[settings.saveMode.coerceIn(0, SAVE_MODES.lastIndex)],
                    onClick = { onSave(settings.copy(saveMode = (settings.saveMode + 1) % SAVE_MODES.size)) },
                )
                DividerLine()
                SwitchRow(
                    title = "刘海与挖孔避让",
                    desc = "将画面与工具栏放在屏幕安全区，避免遮住操作按钮",
                    checked = settings.avoidCutout,
                ) { onSave(settings.copy(avoidCutout = it)) }
            }

            SectionTitle("鼠标与键盘")
            CardBox(padding = 4) {
                SwitchRow(
                    title = "外接键盘控制",
                    desc = "下一次会话开启操作后，实体键盘交给电脑处理。输入法跟随电脑，系统导航键保留在手机。",
                    checked = settings.fullKeyboard,
                ) { onSave(settings.copy(fullKeyboard = it)) }
                DividerLine()
                SwitchRow(
                    title = "默认使用触摸板",
                    desc = "开启后滑动移动指针，关闭时直接点按画面。实体鼠标始终自动识别。",
                    checked = settings.smartMouse,
                ) { onSave(settings.copy(smartMouse = it)) }
                DividerLine()
                SettingRow(
                    title = "触摸板灵敏度",
                    desc = "调整手指滑动时的指针速度",
                    trailing = SENSITIVITY[settings.sensitivity.coerceIn(0, SENSITIVITY.lastIndex)],
                    onClick = { onSave(settings.copy(sensitivity = (settings.sensitivity + 1) % SENSITIVITY.size)) },
                )
            }

            SectionTitle("会话")
            CardBox(padding = 4) {
                SwitchRow(
                    title = "显示连接统计",
                    desc = "在画面顶部显示分辨率、呈现帧率和视频接收速率",
                    checked = settings.showStats,
                ) { onSave(settings.copy(showStats = it)) }
                DividerLine()
                SwitchRow(
                    title = "保持屏幕常亮",
                    desc = "远程操作期间不自动熄屏",
                    checked = settings.keepScreenOn,
                ) { onSave(settings.copy(keepScreenOn = it)) }
                DividerLine()
                SettingRow(
                    title = "自动隐藏工具栏",
                    desc = "空闲后收起底部工具栏，留出完整画面",
                    trailing = AUTO_HIDE[settings.autoHideBar.coerceIn(0, AUTO_HIDE.lastIndex)],
                    onClick = { onSave(settings.copy(autoHideBar = (settings.autoHideBar + 1) % AUTO_HIDE.size)) },
                )
            }

            SectionTitle("关于")
            CardBox {
                KeyValue("版本", version)
                DividerLine()
                KeyValue("会话内核", "desktopcore m0a")
                DividerLine()
                KeyValue("画质档位", TIERS.firstOrNull { it.first == settings.tier }?.second ?: "流畅 30 FPS")
                DividerLine()
                KeyValue("码率", if (settings.bitrate == 0 || settings.tier == 2) "跟随档位" else "${settings.bitrate} Mbps")
                DividerLine()
                SettingRow(
                    title = "演示画面",
                    desc = "不用电脑，用手机内的合成画面检查解码与输入闸门",
                    showChevron = true,
                    onClick = onDemo,
                )
                Spacer(Modifier.height(10.dp))
                Text(
                    text = "验证码经本机 Keystore 保护的存储保存，只用于向被控电脑发起连接，不上传到任何服务器。",
                    color = InkDim,
                    fontSize = 12.sp,
                    lineHeight = 18.sp,
                )
            }
            Spacer(Modifier.height(28.dp))
        }
    }
}