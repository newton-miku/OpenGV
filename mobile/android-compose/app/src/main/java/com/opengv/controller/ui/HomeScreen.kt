package com.opengv.controller.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.ui.draw.clip
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.opengv.controller.data.Device
import com.opengv.controller.data.searchFavorites
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

/**
 * 设备页：页头「可控设备」+「全部设备」入口，本机收藏带真实在线状态。
 * [statuses] 由主活动用 TCP 探测给出：online / offline / 空（检测中）。
 */
@Composable
fun HomeScreen(
    devices: List<Device>,
    statuses: Map<String, String>,
    onAccountDevices: () -> Unit,
    onRecent: () -> Unit,
    onRefresh: () -> Unit,
    onAdd: () -> Unit,
    onOpen: (Device) -> Unit,
    onEdit: (Device) -> Unit,
) {
    var query by rememberSaveable { mutableStateOf("") }
    var presenceFilter by rememberSaveable { mutableStateOf("all") }
    val visible = remember(devices, query) { searchFavorites(devices, query) }
    val probing = visible.any { statuses[it.id].isNullOrEmpty() || statuses[it.id] == "checking" }
    val statusMatched = when (presenceFilter) {
        "online" -> visible.filter { statuses[it.id] == "online" }
        "offline" -> visible.filter { statuses[it.id] == "offline" }
        else -> visible
    }
    // Online first, then checking, then offline; the All filter keeps unprobed favorites visible.
    val ordered = statusMatched.sortedBy { when (statuses[it.id]) { "online" -> 0; "offline" -> 2; else -> 1 } }
    Column(Modifier.fillMaxSize().background(Bg)) {
        Row(
            Modifier.fillMaxWidth().padding(start = 20.dp, end = 16.dp, top = 18.dp, bottom = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text("可控设备", color = Ink, fontSize = 22.sp, lineHeight = 28.sp, fontWeight = FontWeight.Bold)
            Spacer(Modifier.weight(1f))
            Box(
                Modifier.size(40.dp).clip(CircleShape)
                    .clickable(role = Role.Button, onClick = onRecent)
                    .semantics { contentDescription = "最近连接" },
                contentAlignment = Alignment.Center,
            ) { OgvIcon(OgvGlyph.Clock.id, size = 20.dp, tint = InkDim) }
            Box(
                Modifier
                    .size(40.dp)
                    .clip(CircleShape)
                    .clickable(role = Role.Button, onClick = onRefresh)
                    .semantics { contentDescription = "刷新设备状态" },
                contentAlignment = Alignment.Center,
            ) { OgvIcon(OgvIcons.icHomeProfileRefresh, size = 18.dp, tint = InkDim) }
            Spacer(Modifier.width(8.dp))
            Row(
                Modifier
                    .height(28.dp)
                    .background(ChipBg, RoundedCornerShape(14.dp))
                    .clickable(role = Role.Button, onClick = onAccountDevices)
                    .padding(horizontal = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                OgvIcon(OgvIcons.icHomeAllDevices, size = 16.dp, tint = null)
                Spacer(Modifier.width(4.dp))
                Text("全部设备", color = Ink, fontSize = 13.sp, lineHeight = 18.sp)
            }
        }

        LazyColumn(
            modifier = Modifier.fillMaxSize().padding(horizontal = 16.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            if (devices.isEmpty()) {
                item { EmptyDevices(onAdd) }
            } else {
                item { SearchField(query) { query = it } }
                item {
                    val title = when {
                        query.isNotBlank() -> "搜索结果"
                        presenceFilter == "online" -> "在线收藏"
                        presenceFilter == "offline" -> "离线收藏"
                        else -> "本机收藏"
                    }
                    FavoritesHeader(title, visible.size, statusMatched.size, query.isNotBlank() || presenceFilter != "all", onAdd)
                }
                item {
                    PresenceFilters(
                        selected = presenceFilter,
                        total = visible.size,
                        online = visible.count { statuses[it.id] == "online" },
                        offline = visible.count { statuses[it.id] == "offline" },
                        onSelect = { presenceFilter = it },
                    )
                }
                if (visible.isEmpty() && query.isNotBlank()) {
                    item {
                        Text(
                            "检查拼写或尝试新搜索词。",
                            color = InkDim,
                            fontSize = 14.sp,
                            lineHeight = 20.sp,
                            textAlign = TextAlign.Center,
                            modifier = Modifier.fillMaxWidth().padding(vertical = 24.dp),
                        )
                    }
                }
                if (visible.isNotEmpty() && statusMatched.isEmpty()) {
                    item {
                        Text(
                            when {
                                probing -> "正在检测设备状态…"
                                presenceFilter == "online" -> "暂无在线设备"
                                else -> "暂无离线设备"
                            },
                            color = InkDim,
                            fontSize = 14.sp,
                            lineHeight = 20.sp,
                            textAlign = TextAlign.Center,
                            modifier = Modifier.fillMaxWidth().padding(vertical = 24.dp),
                        )
                    }
                }
                items(ordered, key = { it.id }) { d ->
                    DeviceCard(
                        d,
                        status = statuses[d.id].orEmpty(),
                        onOpen = { onOpen(d) },
                        onEdit = { onEdit(d) },
                    )
                }
            }
            item { Spacer(Modifier.height(20.dp)) }
        }
    }
}

@Composable
private fun SearchField(query: String, onQuery: (String) -> Unit) {
    Row(
        Modifier
            .fillMaxWidth()
            .height(40.dp)
            .background(ChipBg, RoundedCornerShape(14.dp))
            .padding(horizontal = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        OgvIcon(OgvIcons.icSearch20, size = 18.dp, tint = null)
        Spacer(Modifier.width(8.dp))
        BasicTextField(
            value = query,
            onValueChange = onQuery,
            singleLine = true,
            textStyle = TextStyle(color = Ink, fontSize = 15.sp, lineHeight = 20.sp),
            cursorBrush = SolidColor(Brand),
            modifier = Modifier.weight(1f),
            decorationBox = { inner ->
                Box(contentAlignment = Alignment.CenterStart) {
                    if (query.isEmpty()) {
                        Text("搜索收藏名称或地址", color = InkFaint, fontSize = 15.sp, lineHeight = 20.sp)
                    }
                    inner()
                }
            },
        )
        if (query.isNotEmpty()) {
            Box(Modifier.clickable(role = Role.Button) { onQuery("") }.semantics { contentDescription = "清除搜索" }) {
                OgvIcon(OgvIcons.icClearBlack20, size = 16.dp, tint = null)
            }
        }
    }
}

@Composable
private fun FavoritesHeader(title: String, total: Int, shown: Int, filtering: Boolean, onAdd: () -> Unit) {
    Row(
        Modifier.fillMaxWidth().padding(top = 6.dp, bottom = 2.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(title, color = SectionInk, fontSize = 14.sp, lineHeight = 20.sp)
        Spacer(Modifier.width(6.dp))
        Text(
            if (filtering) "$shown / $total 台" else "$total 台",
            color = InkFaint,
            fontSize = 12.sp,
            lineHeight = 17.sp,
        )
        Spacer(Modifier.weight(1f))
        Text(
            "添加设备",
            color = Brand,
            fontSize = 14.sp,
            lineHeight = 20.sp,
            modifier = Modifier
                .clickable(role = Role.Button, onClick = onAdd)
                .padding(horizontal = 6.dp, vertical = 4.dp),
        )
    }
}

@Composable
private fun PresenceFilters(selected: String, total: Int, online: Int, offline: Int, onSelect: (String) -> Unit) {
    val options = listOf("all" to "全部 $total", "online" to "在线 $online", "offline" to "离线 $offline")
    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        options.forEach { (value, label) ->
            val picked = selected == value
            Box(
                Modifier
                    .weight(1f)
                    .height(34.dp)
                    .clip(RoundedCornerShape(10.dp))
                    .background(if (picked) SelectedBg else Panel)
                    .border(1.dp, if (picked) Brand.copy(alpha = 0.35f) else Hairline, RoundedCornerShape(10.dp))
                    .clickable(role = Role.Button) { onSelect(value) }
                    .semantics { contentDescription = label; this.selected = picked },
                contentAlignment = Alignment.Center,
            ) {
                Text(label, color = if (picked) Brand else InkDim, fontSize = 13.sp, lineHeight = 18.sp, fontWeight = if (picked) FontWeight.Medium else FontWeight.Normal)
            }
        }
    }
}

@Composable
private fun EmptyDevices(onAdd: () -> Unit) {
    Column(
        Modifier.fillMaxWidth().padding(top = 28.dp, bottom = 12.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        OgvIcon(OgvIcons.emptyDeviceGuideComputer, size = 150.dp, tint = null)
        Spacer(Modifier.height(12.dp))
        Text("当前无可控设备，请先添加。", color = Ink, fontSize = 15.sp, lineHeight = 20.sp)
        Spacer(Modifier.height(4.dp))
        Text(
            "在电脑端打开「设置 → 安全」并开启局域网协助，然后填入显示的地址和验证码。",
            color = InkDim,
            fontSize = 13.sp,
            lineHeight = 18.sp,
            textAlign = TextAlign.Center,
            modifier = Modifier.padding(horizontal = 24.dp),
        )
        Spacer(Modifier.height(18.dp))
        Box(Modifier.width(200.dp)) { PrimaryAction("连接局域网电脑", onClick = onAdd) }
    }
}

@Composable
private fun DeviceCard(d: Device, status: String, onOpen: () -> Unit, onEdit: () -> Unit) {
    val offline = status == "offline"
    Column(
        Modifier
            .fillMaxWidth()
            .background(Panel, RoundedCornerShape(12.dp))
            .border(1.dp, Hairline, RoundedCornerShape(12.dp))
            .padding(14.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            OgvIcon(
                if (status == "online") OgvIcons.icDeviceTypeWinOnline else OgvIcons.icDeviceTypeWinOffline,
                size = 40.dp,
                tint = null,
            )
            Spacer(Modifier.width(12.dp))
            Column(Modifier.weight(1f)) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text(
                        d.name,
                        color = Ink,
                        fontSize = 15.sp,
                        lineHeight = 20.sp,
                        fontWeight = FontWeight.Medium,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f, fill = false),
                    )
                    Spacer(Modifier.width(8.dp))
                    StatusPill(status)
                }
                Text(
                    d.address,
                    color = InkDim,
                    fontSize = 13.sp,
                    lineHeight = 18.sp,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
        if (d.note.isNotBlank()) {
            Spacer(Modifier.height(8.dp))
            Text(
                d.note,
                color = InkDim,
                fontSize = 12.sp,
                lineHeight = 17.sp,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
        }
        if (d.lastUsedAt > 0) {
            Spacer(Modifier.height(2.dp))
            Text(
                "最近使用 " + SimpleDateFormat("MM-dd HH:mm", Locale.CHINA).format(Date(d.lastUsedAt)),
                color = InkFaint,
                fontSize = 12.sp,
                lineHeight = 17.sp,
            )
        }
        Spacer(Modifier.height(12.dp))
        Row(verticalAlignment = Alignment.CenterVertically) {
            Box(Modifier.weight(1f)) { PrimaryAction("进入桌面", enabled = !offline, onClick = onOpen) }
            TextButton(onClick = onEdit) { Text("编辑", color = Brand, fontSize = 14.sp, lineHeight = 20.sp) }
        }
        if (offline) {
            Spacer(Modifier.height(8.dp))
            Text(
                "设备已离线，无法操作。请确认电脑已开启局域网协助，且地址与端口未变。",
                color = Bad,
                fontSize = 12.sp,
                lineHeight = 17.sp,
            )
        }
    }
}

@Composable
internal fun StatusPill(status: String) {
    val label: String
    val color: androidx.compose.ui.graphics.Color
    when (status) {
        "online" -> { label = "在线"; color = Good }
        "offline" -> { label = "离线"; color = InkFaint }
        else -> { label = "检测中"; color = InkDim }
    }
    Row(
        Modifier
            .background(color.copy(alpha = 0.12f), RoundedCornerShape(50))
            .padding(horizontal = 8.dp, vertical = 2.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(Modifier.size(6.dp).background(color, CircleShape))
        Spacer(Modifier.width(5.dp))
        Text(label, color = color, fontSize = 12.sp, lineHeight = 17.sp)
    }
}