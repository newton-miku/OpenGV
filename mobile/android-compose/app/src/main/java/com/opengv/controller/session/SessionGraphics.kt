package com.opengv.controller.session

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.opengv.controller.ui.Brand
import com.opengv.controller.ui.Good
import com.opengv.controller.ui.OverlayDim
import com.opengv.controller.ui.OverlayInk
import com.opengv.controller.session.RemoteDisplay

/** 一个可点的选项胶囊，用于档位、码率、灵敏度这类三选一。 */
@Composable
internal fun ChoicePill(
    label: String,
    selected: Boolean,
    modifier: Modifier = Modifier,
    onClick: () -> Unit,
) {
    Box(
        modifier = modifier
            .height(40.dp)
            .background(if (selected) Brand else TileBg, RoundedCornerShape(12.dp))
            .clickable(
                interactionSource = remember { MutableInteractionSource() },
                indication = null,
                onClick = onClick,
            ),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            label,
            color = if (selected) Color.White else OverlayInk,
            fontSize = 12.sp,
            textAlign = TextAlign.Center,
        )
    }
}

/** 说明性小字，用来交代「为什么这里点不动」。 */
@Composable
internal fun NoteLine(text: String) {
    Text(
        text,
        color = OverlayDim,
        fontSize = 11.sp,
        lineHeight = 16.sp,
        modifier = Modifier.padding(top = 10.dp),
    )
}

@Composable
fun DisplayPanel(
    supported: Boolean,
    tier: Int,
    bitrate: Int,
    saver: Boolean,
    demo: Boolean,
    onSaver: (Boolean) -> Unit,
    onTier: (Int) -> Unit,
    onBitrate: (Int) -> Unit,
    onClose: () -> Unit,
) {
    SheetHeader("帧率与画面", onClose)
    if (demo) {
        NoteLine("当前为本机演示，不请求远程画质，也不消耗远程视频流量。")
        return
    }
    if (!supported) {
        NoteLine("主机尚未声明动态画质支持，暂不能调整帧率和码率。")
        return
    }
    ToggleRow("极致省流", "请求 1 Mbps · 15 FPS。关闭后恢复原档位与自定义码率。", saver, onSaver)
    if (saver) {
        FactRow("恢复后", tierLabel(tier) + if (bitrate > 0) " · $bitrate Mbps" else "")
        NoteLine("仅限制请求的视频码率，不包含声音与协议开销。实际值请查看网络状态。")
        return
    }
    SheetLabel("预设画质")
    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        ChoicePill("流畅 30", tier == 0, Modifier.weight(1f)) { onTier(0) }
        ChoicePill("清晰 60", tier == 1, Modifier.weight(1f)) { onTier(1) }
        ChoicePill("超清 144", tier == 2, Modifier.weight(1f)) { onTier(2) }
    }
    NoteLine("分辨率跟随被控端。三档分别请求 2、8、45 Mbps，实际帧率受主机和网络限制。")
    SheetLabel("自定义码率")
    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        ChoicePill("跟随档位", bitrate == 0, Modifier.weight(1f)) { onBitrate(0) }
        ChoicePill("2 Mbps", bitrate == 2, Modifier.weight(1f)) { onBitrate(2) }
        ChoicePill("4 Mbps", bitrate == 4, Modifier.weight(1f)) { onBitrate(4) }
        ChoicePill("8 Mbps", bitrate == 8, Modifier.weight(1f)) { onBitrate(8) }
    }
    NoteLine("跟随档位时，持续卡顿会自动降档，流畅后逐级恢复。自定义码率时不自动切档。")
}

@Composable
fun InfoPanel(
    hostRates: String?,
    name: String,
    stateLabel: String,
    videoW: Int,
    videoH: Int,
    frames: Long,
    presented: Long,
    tier: Int,
    sample: StreamSample?,
    networkLabel: String,
    demo: Boolean,
    saver: Boolean,
    quality: String,
    inputOn: Boolean,
    onClose: () -> Unit,
) {
    SheetHeader("网络与画面", onClose)
    FactRow("被控电脑", name.ifEmpty { "未命名" })
    FactRow("连接状态", if (demo) "本机演示" else stateLabel)
    FactRow("分辨率", if (videoW > 0) "$videoW × $videoH" else "等待画面")
    if (!demo) FactRow("主机采集 / 编码", hostRates ?: "暂无实测")
    SheetLabel("手机实测")
    FactRow("接收 / 呈现", sample?.let { "${it.receivedFps} / ${it.presentedFps} FPS" } ?: "采样中")
    FactRow("送解 / 解码", sample?.let { "${it.submittedFps} / ${it.decodedFps} FPS" } ?: "采样中")
    FactRow("本机平均 / P95", sample?.localMs?.let { avg ->
        "$avg / " + (sample.p95Ms?.toString() ?: "—") + " ms"
    } ?: "等待呈现")
    NoteLine("本机耗时从收到视频帧算到呈现回调，不含网络往返。P95 表示 95% 的样本不超过该耗时。")
    if (!demo) {
        FactRow("手机默认网络", networkLabel.ifEmpty { "检测中" })
        FactRow("视频接收速率", sample?.rate ?: "采样中")
        FactRow("本次视频用量", sample?.traffic ?: "采样中")
        FactRow("请求档位", if (saver) "极致省流 · 15 FPS" else tierLabel(tier))
        FactRow("主机反馈", quality.ifEmpty { "暂无反馈" })
    }
    FactRow("累计接收", "$frames 帧")
    FactRow("本画面已呈现", "$presented 帧")
    FactRow("远程操作", if (inputOn) "已开启" else "已关闭")
    NoteLine(if (demo) "数据来自本机演示画面，不代表网络性能。" else
        "本机耗时从收到视频帧到呈现回调，不是网络延迟。视频用量不含音频、重传和协议开销；接收与呈现帧率之差不等于网络丢包率。")
}

/** 「多显示屏」：只显示被控端本次会话实际声明的屏幕和切换能力。 */
@Composable
fun ScreensPanel(
    name: String,
    videoW: Int,
    videoH: Int,
    displays: List<RemoteDisplay>,
    activeDisplay: Int,
    switchSupported: Boolean,
    pendingIndex: Int?,
    error: String,
    onSelect: (Int) -> Unit,
    onClose: () -> Unit,
) {
    SheetHeader("多显示屏", onClose)
    SheetLabel("选择被控电脑的显示器")
    if (displays.isEmpty()) {
        NoteLine("正在读取被控电脑的显示器列表；请等待画面连接完成。")
    } else {
        displays.forEach { display ->
            val active = display.index == activeDisplay
            val pending = display.index == pendingIndex
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(if (active) Brand.copy(alpha = 0.20f) else TileBg, RoundedCornerShape(12.dp))
                    .clickable(enabled = !active && pendingIndex == null && switchSupported) { onSelect(display.index) }
                    .padding(horizontal = 14.dp, vertical = 13.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Column(Modifier.weight(1f)) {
                    Text(display.label, color = OverlayInk, fontSize = 14.sp, fontWeight = FontWeight.Medium)
                    Text(
                        if (active) "正在观看 · " + (if (videoW > 0) "$videoW × $videoH" else "等待画面")
                        else if (pending) "正在切换…"
                        else if (switchSupported) "点击切换到此显示器" else "被控端暂不支持切屏",
                        color = OverlayDim,
                        fontSize = 11.sp,
                    )
                }
                if (active) Text("当前", color = Good, fontSize = 12.sp)
                else if (pending) Text("…", color = OverlayDim, fontSize = 16.sp)
            }
            Spacer(Modifier.height(8.dp))
        }
    }
    if (error.isNotBlank()) NoteLine(error)
    if (displays.size > 1 && !switchSupported) NoteLine("该被控端未声明安全切换能力。请更新电脑端后再试。")
    else if (switchSupported) NoteLine("切换显示器时画面与输入会短暂暂停；新画面呈现后才恢复操作。")
    FactRow("被控电脑", name.ifEmpty { "未命名" })
}