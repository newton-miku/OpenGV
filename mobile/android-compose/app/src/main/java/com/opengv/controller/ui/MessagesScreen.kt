package com.opengv.controller.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.opengv.controller.data.Device
import com.opengv.controller.data.recentFavorites
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun RecentConnectionsSheet(
    devices: List<Device>,
    statuses: Map<String, String>,
    onOpen: (Device) -> Unit,
    onClear: (List<Device>) -> Unit,
    onRefresh: () -> Unit,
    onDismiss: () -> Unit,
) {
    ModalBottomSheet(
        onDismissRequest = onDismiss,
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
        containerColor = Bg,
    ) {
        RecentConnections(devices, statuses, onOpen, onClear, onRefresh)
    }
}

@Composable
fun MessagesScreen(
    devices: List<Device>,
    statuses: Map<String, String>,
    onOpen: (Device) -> Unit,
    onClear: (List<Device>) -> Unit,
    onRefresh: () -> Unit,
    onBack: () -> Unit,
) {
    Column(Modifier.fillMaxSize().background(Bg)) {
        TopBar("消息中心", onBack = onBack)
        RecentConnections(devices, statuses, onOpen, onClear, onRefresh)
    }
}

@Composable
private fun RecentConnections(
    devices: List<Device>,
    statuses: Map<String, String>,
    onOpen: (Device) -> Unit,
    onClear: (List<Device>) -> Unit,
    onRefresh: () -> Unit,
) {
    val recent = remember(devices) { recentFavorites(devices) }
    val timestamp = remember { SimpleDateFormat("yyyy-MM-dd HH:mm", Locale.CHINA) }
    var editing by remember { mutableStateOf(false) }
    var pending by remember { mutableStateOf(emptyList<Device>()) }
    Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp)) {
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            Text("最近连接", color = Ink, fontSize = 19.sp, fontWeight = FontWeight.Bold, modifier = Modifier.weight(1f))
            if (recent.isNotEmpty()) {
                if (editing) {
                    TextButton(onClick = { pending = recent }) { Text("清空", color = Bad) }
                } else {
                    TextButton(onClick = onRefresh) { Text("刷新", color = InkDim) }
                }
                TextButton(onClick = { editing = !editing }) { Text(if (editing) "完成" else "编辑", color = BrandDeep) }
            }
        }
        if (recent.isEmpty()) {
            Column(Modifier.fillMaxWidth().padding(vertical = 32.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                OgvIcon(OgvGlyph.Clock.id, size = 36.dp, tint = Brand)
                Spacer(Modifier.height(12.dp))
                Text("暂无连接记录", color = Ink, fontSize = 16.sp, fontWeight = FontWeight.Medium)
                Text("收藏的电脑成功显示桌面后，会出现在这里。", color = InkDim, fontSize = 13.sp)
            }
        } else {
            Text(if (editing) "移除记录会保留收藏和已保存的验证码。" else "本机收藏 · 按上次连接时间排序", color = InkDim, fontSize = 13.sp)
            Spacer(Modifier.height(12.dp))
            LazyColumn(Modifier.weight(1f, fill = false), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                items(recent, key = { it.id }) { d ->
                    val status = statuses[d.id].orEmpty()
                    Row(
                        Modifier.fillMaxWidth().background(Panel, RoundedCornerShape(14.dp)).padding(start = 12.dp, end = 4.dp, top = 12.dp, bottom = 12.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        OgvIcon(if (status == "online") OgvGlyph.DeviceOnline.id else OgvGlyph.DeviceOffline.id, size = 32.dp, tint = null)
                        Spacer(Modifier.width(10.dp))
                        Column(Modifier.weight(1f)) {
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                Text(d.name, color = Ink, fontSize = 15.sp, fontWeight = FontWeight.Medium,
                                    maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
                                Spacer(Modifier.width(6.dp))
                                StatusPill(status)
                            }
                            Text(d.address, color = InkDim, fontSize = 13.sp)
                            Text(timestamp.format(Date(d.lastUsedAt)), color = InkDim, fontSize = 12.sp)
                        }
                        if (editing) {
                            TextButton(onClick = { pending = listOf(d) }) { Text("移除", color = Bad) }
                        } else {
                            TextButton(enabled = status != "offline", onClick = { onOpen(d) }) {
                                Text("进入桌面", color = if (status == "offline") InkFaint else BrandDeep, fontSize = 13.sp)
                            }
                        }
                    }
                }
                item { Spacer(Modifier.height(16.dp)) }
            }
        }
    }
    if (pending.isNotEmpty()) {
        AlertDialog(
            onDismissRequest = { pending = emptyList() },
            title = { Text(if (pending.size == 1) "移除这条连接记录？" else "清空 ${pending.size} 条连接记录？") },
            text = { Text("仅清除最近连接时间。电脑收藏和已保存的验证码会保留。") },
            confirmButton = {
                TextButton(onClick = {
                    onClear(pending)
                    if (pending.size == recent.size) editing = false
                    pending = emptyList()
                }) { Text("确认移除", color = Bad) }
            },
            dismissButton = { TextButton(onClick = { pending = emptyList() }) { Text("取消") } },
        )
    }
}
