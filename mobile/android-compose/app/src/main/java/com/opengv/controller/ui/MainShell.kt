package com.opengv.controller.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

/** Routes that own the tab bar at the bottom of the light pages. */
val TABS = listOf("home", "assist", "profile")

/**
 * Light page shell: content plus the tab bar. Pages that are pushed on top of a
 * tab (settings, editor, connection) pass a route outside [TABS] and get none.
 */
@Composable
fun AppScaffold(route: String, onTab: (String) -> Unit, content: @Composable () -> Unit) {
    Box(Modifier.fillMaxSize().background(Bg)) {
        Column(Modifier.fillMaxSize()) {
            // Light pages stay readable on tablets: capped width, centred.
            Box(Modifier.weight(1f).fillMaxWidth(), contentAlignment = Alignment.TopCenter) {
                Box(Modifier.fillMaxHeight().widthIn(max = 760.dp).fillMaxWidth()) { content() }
            }
            if (route in TABS) TabBar(route, onTab)
        }
    }
}

@Composable
private fun TabBar(route: String, onTab: (String) -> Unit) {
    Column(Modifier.fillMaxWidth().background(Panel)) {
        Box(Modifier.fillMaxWidth().height(1.dp).background(Divider))
        Row(Modifier.fillMaxWidth()) {
            TabItem("home", "我的设备", OgvIcons.icHomeDeviceNormal, OgvIcons.icHomeDeviceSelected, route, onTab)
            TabItem("assist", "远程协助", OgvIcons.icHomeAssistNormal, OgvIcons.icHomeAssistSelected, route, onTab)
            TabItem("profile", "我的", OgvIcons.icHomeMineNormal, OgvIcons.icHomeMineSelected, route, onTab)
        }
    }
}

/** Tab 项：22dp 双态位图 + 5dp 间距 + 10sp/12sp 文字；选中蓝、未选中灰。 */
@Composable
private fun RowScope.TabItem(
    key: String,
    label: String,
    normal: Int,
    selected: Int,
    route: String,
    onTab: (String) -> Unit,
) {
    val picked = route == key
    Column(
        modifier = Modifier
            .weight(1f)
            .padding(top = 2.dp)
            .heightIn(min = 40.dp)
            .clickable(
                interactionSource = remember { MutableInteractionSource() },
                indication = null,
            ) { onTab(key) },
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.Center,
    ) {
        OgvIcon(if (picked) selected else normal, size = 22.dp, tint = null)
        Spacer(Modifier.height(5.dp))
        Text(label, color = if (picked) Brand else InkDim, fontSize = 10.sp, lineHeight = 12.sp)
    }
}

/** Rounded panel used by the floating buttons on the dark session page. */
@Composable
fun DarkChip(
    modifier: Modifier = Modifier,
    background: androidx.compose.ui.graphics.Color = ScrimSoft,
    content: @Composable () -> Unit,
) {
    Box(
        modifier = modifier
            .background(background, RoundedCornerShape(12.dp))
            .padding(horizontal = 10.dp, vertical = 7.dp),
    ) { content() }
}