package com.opengv.controller.ui

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.Switch
import androidx.compose.material3.SwitchDefaults
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

/** Small line icons drawn on canvas so the app carries no icon dependency. */
enum class IconKind {
    Device, Message, Person, Plus, Back, Chevron, Power, Sliders, Keyboard, Mouse, Screen,
    Pen, Folder, Shield, More, Cursor, Windows, Speaker, Clipboard,
    Rotate, Mic, Eye, FloatWindow, Fullscreen, Assist,
}

@Composable
fun TinyIcon(kind: IconKind, tint: Color, modifier: Modifier = Modifier, size: Int = 22) {
    Canvas(modifier.size(size.dp)) {
        val w = this.size.width
        val h = this.size.height
        val sw = w * 0.088f
        val stroke = Stroke(width = sw, cap = StrokeCap.Round)
        when (kind) {
            IconKind.Device -> {
                drawRoundRect(
                    tint,
                    topLeft = Offset(w * 0.08f, h * 0.12f),
                    size = Size(w * 0.84f, h * 0.62f),
                    cornerRadius = CornerRadius(w * 0.12f),
                    style = stroke,
                )
                drawLine(tint, Offset(w * 0.5f, h * 0.74f), Offset(w * 0.5f, h * 0.88f), sw, StrokeCap.Round)
                drawLine(tint, Offset(w * 0.28f, h * 0.88f), Offset(w * 0.72f, h * 0.88f), sw, StrokeCap.Round)
            }
            IconKind.Message -> {
                drawRoundRect(
                    tint,
                    topLeft = Offset(w * 0.08f, h * 0.14f),
                    size = Size(w * 0.84f, h * 0.6f),
                    cornerRadius = CornerRadius(w * 0.2f),
                    style = stroke,
                )
                drawLine(tint, Offset(w * 0.3f, h * 0.73f), Offset(w * 0.26f, h * 0.9f), sw, StrokeCap.Round)
            }
            IconKind.Person -> {
                drawCircle(tint, radius = w * 0.19f, center = Offset(w * 0.5f, h * 0.32f), style = stroke)
                drawArc(
                    tint,
                    startAngle = 200f,
                    sweepAngle = 140f,
                    useCenter = false,
                    topLeft = Offset(w * 0.14f, h * 0.52f),
                    size = Size(w * 0.72f, h * 0.66f),
                    style = stroke,
                )
            }
            IconKind.Plus -> {
                drawLine(tint, Offset(w * 0.5f, h * 0.2f), Offset(w * 0.5f, h * 0.8f), sw, StrokeCap.Round)
                drawLine(tint, Offset(w * 0.2f, h * 0.5f), Offset(w * 0.8f, h * 0.5f), sw, StrokeCap.Round)
            }
            IconKind.Back -> {
                drawLine(tint, Offset(w * 0.58f, h * 0.22f), Offset(w * 0.32f, h * 0.5f), sw, StrokeCap.Round)
                drawLine(tint, Offset(w * 0.32f, h * 0.5f), Offset(w * 0.58f, h * 0.78f), sw, StrokeCap.Round)
            }
            IconKind.Chevron -> {
                drawLine(tint, Offset(w * 0.42f, h * 0.24f), Offset(w * 0.62f, h * 0.5f), sw, StrokeCap.Round)
                drawLine(tint, Offset(w * 0.62f, h * 0.5f), Offset(w * 0.42f, h * 0.76f), sw, StrokeCap.Round)
            }
            IconKind.Power -> {
                drawArc(
                    tint,
                    startAngle = 130f,
                    sweepAngle = 280f,
                    useCenter = false,
                    topLeft = Offset(w * 0.14f, h * 0.2f),
                    size = Size(w * 0.72f, h * 0.72f),
                    style = stroke,
                )
                drawLine(tint, Offset(w * 0.5f, h * 0.12f), Offset(w * 0.5f, h * 0.46f), sw, StrokeCap.Round)
            }
            IconKind.Sliders -> {
                drawLine(tint, Offset(w * 0.14f, h * 0.3f), Offset(w * 0.86f, h * 0.3f), sw, StrokeCap.Round)
                drawLine(tint, Offset(w * 0.14f, h * 0.7f), Offset(w * 0.86f, h * 0.7f), sw, StrokeCap.Round)
                drawCircle(tint, radius = w * 0.11f, center = Offset(w * 0.36f, h * 0.3f))
                drawCircle(tint, radius = w * 0.11f, center = Offset(w * 0.66f, h * 0.7f))
            }
            IconKind.Keyboard -> {
                drawRoundRect(
                    tint,
                    topLeft = Offset(w * 0.06f, h * 0.28f),
                    size = Size(w * 0.88f, h * 0.46f),
                    cornerRadius = CornerRadius(w * 0.12f),
                    style = stroke,
                )
                drawLine(tint, Offset(w * 0.28f, h * 0.62f), Offset(w * 0.72f, h * 0.62f), sw, StrokeCap.Round)
            }
            IconKind.Mouse -> {
                drawRoundRect(
                    tint,
                    topLeft = Offset(w * 0.26f, h * 0.12f),
                    size = Size(w * 0.48f, h * 0.76f),
                    cornerRadius = CornerRadius(w * 0.24f),
                    style = stroke,
                )
                drawLine(tint, Offset(w * 0.5f, h * 0.18f), Offset(w * 0.5f, h * 0.42f), sw, StrokeCap.Round)
            }
            IconKind.Screen -> {
                drawRoundRect(
                    tint,
                    topLeft = Offset(w * 0.08f, h * 0.14f),
                    size = Size(w * 0.84f, h * 0.62f),
                    cornerRadius = CornerRadius(w * 0.1f),
                    style = stroke,
                )
                drawLine(tint, Offset(w * 0.22f, h * 0.86f), Offset(w * 0.78f, h * 0.86f), sw, StrokeCap.Round)
            }
            IconKind.Assist -> {
                drawRoundRect(
                    tint,
                    topLeft = Offset(w * 0.06f, h * 0.16f),
                    size = Size(w * 0.62f, h * 0.52f),
                    cornerRadius = CornerRadius(w * 0.1f),
                    style = stroke,
                )
                drawLine(tint, Offset(w * 0.2f, h * 0.82f), Offset(w * 0.54f, h * 0.82f), sw, StrokeCap.Round)
                val cur = androidx.compose.ui.graphics.Path()
                cur.moveTo(w * 0.64f, h * 0.5f)
                cur.lineTo(w * 0.64f, h * 0.94f)
                cur.lineTo(w * 0.76f, h * 0.8f)
                cur.lineTo(w * 0.94f, h * 0.78f)
                cur.close()
                drawPath(cur, tint, style = stroke)
            }
            IconKind.Pen -> {
                drawLine(tint, Offset(w * 0.3f, h * 0.74f), Offset(w * 0.72f, h * 0.22f), sw * 1.15f, StrokeCap.Round)
                drawLine(tint, Offset(w * 0.3f, h * 0.74f), Offset(w * 0.2f, h * 0.84f), sw, StrokeCap.Round)
                drawLine(tint, Offset(w * 0.2f, h * 0.84f), Offset(w * 0.38f, h * 0.8f), sw, StrokeCap.Round)
            }
            IconKind.Folder -> {
                drawRoundRect(
                    tint,
                    topLeft = Offset(w * 0.08f, h * 0.3f),
                    size = Size(w * 0.84f, h * 0.46f),
                    cornerRadius = CornerRadius(w * 0.12f),
                    style = stroke,
                )
                drawLine(tint, Offset(w * 0.08f, h * 0.3f), Offset(w * 0.36f, h * 0.2f), sw, StrokeCap.Round)
                drawLine(tint, Offset(w * 0.36f, h * 0.2f), Offset(w * 0.5f, h * 0.3f), sw, StrokeCap.Round)
            }
            IconKind.Shield -> {
                drawLine(tint, Offset(w * 0.5f, h * 0.12f), Offset(w * 0.86f, h * 0.3f), sw, StrokeCap.Round)
                drawLine(tint, Offset(w * 0.86f, h * 0.3f), Offset(w * 0.5f, h * 0.88f), sw, StrokeCap.Round)
                drawLine(tint, Offset(w * 0.5f, h * 0.88f), Offset(w * 0.14f, h * 0.3f), sw, StrokeCap.Round)
                drawLine(tint, Offset(w * 0.14f, h * 0.3f), Offset(w * 0.5f, h * 0.12f), sw, StrokeCap.Round)
            }
            IconKind.Cursor -> {
                val arrow = androidx.compose.ui.graphics.Path()
                arrow.moveTo(w * 0.28f, h * 0.12f)
                arrow.lineTo(w * 0.28f, h * 0.78f)
                arrow.lineTo(w * 0.44f, h * 0.63f)
                arrow.lineTo(w * 0.56f, h * 0.9f)
                arrow.lineTo(w * 0.68f, h * 0.84f)
                arrow.lineTo(w * 0.56f, h * 0.58f)
                arrow.lineTo(w * 0.76f, h * 0.55f)
                arrow.close()
                drawPath(arrow, tint, style = stroke)
            }
            IconKind.More -> {
                drawCircle(tint, radius = w * 0.09f, center = Offset(w * 0.2f, h * 0.5f))
                drawCircle(tint, radius = w * 0.09f, center = Offset(w * 0.5f, h * 0.5f))
                drawCircle(tint, radius = w * 0.09f, center = Offset(w * 0.8f, h * 0.5f))
            }
            IconKind.Windows -> {
                drawRoundRect(
                    tint,
                    topLeft = Offset(w * 0.08f, h * 0.14f),
                    size = Size(w * 0.6f, h * 0.48f),
                    cornerRadius = CornerRadius(w * 0.08f),
                    style = stroke,
                )
                drawRoundRect(
                    tint,
                    topLeft = Offset(w * 0.32f, h * 0.38f),
                    size = Size(w * 0.6f, h * 0.48f),
                    cornerRadius = CornerRadius(w * 0.08f),
                    style = stroke,
                )
            }
            IconKind.Speaker -> {
                val body = androidx.compose.ui.graphics.Path()
                body.moveTo(w * 0.14f, h * 0.38f)
                body.lineTo(w * 0.3f, h * 0.38f)
                body.lineTo(w * 0.5f, h * 0.2f)
                body.lineTo(w * 0.5f, h * 0.8f)
                body.lineTo(w * 0.3f, h * 0.62f)
                body.lineTo(w * 0.14f, h * 0.62f)
                body.close()
                drawPath(body, tint, style = stroke)
                drawArc(
                    tint,
                    startAngle = -45f,
                    sweepAngle = 90f,
                    useCenter = false,
                    topLeft = Offset(w * 0.52f, h * 0.26f),
                    size = Size(w * 0.3f, h * 0.48f),
                    style = stroke,
                )
            }
            IconKind.Clipboard -> {
                drawRoundRect(
                    tint,
                    topLeft = Offset(w * 0.18f, h * 0.18f),
                    size = Size(w * 0.64f, h * 0.7f),
                    cornerRadius = CornerRadius(w * 0.1f),
                    style = stroke,
                )
                drawLine(tint, Offset(w * 0.36f, h * 0.12f), Offset(w * 0.64f, h * 0.12f), sw, StrokeCap.Round)
                drawLine(tint, Offset(w * 0.32f, h * 0.48f), Offset(w * 0.68f, h * 0.48f), sw, StrokeCap.Round)
                drawLine(tint, Offset(w * 0.32f, h * 0.66f), Offset(w * 0.58f, h * 0.66f), sw, StrokeCap.Round)
            }
            IconKind.Rotate -> {
                drawArc(tint, startAngle = -60f, sweepAngle = 300f, useCenter = false, topLeft = Offset(w * 0.14f, h * 0.14f), size = Size(w * 0.72f, h * 0.72f), style = stroke)
                val head = androidx.compose.ui.graphics.Path()
                head.moveTo(w * 0.60f, h * 0.06f)
                head.lineTo(w * 0.84f, h * 0.20f)
                head.lineTo(w * 0.60f, h * 0.34f)
                drawPath(head, tint, style = stroke)
            }
            IconKind.Mic -> {
                drawRoundRect(tint, topLeft = Offset(w * 0.36f, h * 0.10f), size = Size(w * 0.28f, h * 0.48f), cornerRadius = CornerRadius(w * 0.14f), style = stroke)
                drawArc(tint, startAngle = 0f, sweepAngle = 180f, useCenter = false, topLeft = Offset(w * 0.22f, h * 0.30f), size = Size(w * 0.56f, h * 0.46f), style = stroke)
                drawLine(tint, Offset(w * 0.5f, h * 0.76f), Offset(w * 0.5f, h * 0.90f), sw, StrokeCap.Round)
            }
            IconKind.Eye -> {
                val lid = androidx.compose.ui.graphics.Path()
                lid.moveTo(w * 0.08f, h * 0.5f)
                lid.quadraticTo(w * 0.5f, h * 0.14f, w * 0.92f, h * 0.5f)
                lid.quadraticTo(w * 0.5f, h * 0.86f, w * 0.08f, h * 0.5f)
                drawPath(lid, tint, style = stroke)
                drawCircle(tint, radius = w * 0.12f, center = Offset(w * 0.5f, h * 0.5f), style = stroke)
            }
            IconKind.FloatWindow -> {
                drawRoundRect(tint, topLeft = Offset(w * 0.08f, h * 0.18f), size = Size(w * 0.84f, h * 0.64f), cornerRadius = CornerRadius(w * 0.1f), style = stroke)
                drawRoundRect(tint, topLeft = Offset(w * 0.50f, h * 0.46f), size = Size(w * 0.34f, h * 0.28f), cornerRadius = CornerRadius(w * 0.06f), style = stroke)
            }
            IconKind.Fullscreen -> {
                drawLine(tint, Offset(w * 0.10f, h * 0.34f), Offset(w * 0.10f, h * 0.10f), sw, StrokeCap.Round)
                drawLine(tint, Offset(w * 0.10f, h * 0.10f), Offset(w * 0.34f, h * 0.10f), sw, StrokeCap.Round)
                drawLine(tint, Offset(w * 0.66f, h * 0.10f), Offset(w * 0.90f, h * 0.10f), sw, StrokeCap.Round)
                drawLine(tint, Offset(w * 0.90f, h * 0.10f), Offset(w * 0.90f, h * 0.34f), sw, StrokeCap.Round)
                drawLine(tint, Offset(w * 0.90f, h * 0.66f), Offset(w * 0.90f, h * 0.90f), sw, StrokeCap.Round)
                drawLine(tint, Offset(w * 0.90f, h * 0.90f), Offset(w * 0.66f, h * 0.90f), sw, StrokeCap.Round)
                drawLine(tint, Offset(w * 0.34f, h * 0.90f), Offset(w * 0.10f, h * 0.90f), sw, StrokeCap.Round)
                drawLine(tint, Offset(w * 0.10f, h * 0.90f), Offset(w * 0.10f, h * 0.66f), sw, StrokeCap.Round)
            }
        }
    }
}

@Composable
fun TopBar(
    title: String,
    onBack: (() -> Unit)? = null,
    actions: @Composable RowScope.() -> Unit = {},
) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(start = 6.dp, end = 12.dp, top = 14.dp, bottom = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (onBack != null) {
            Box(
                Modifier
                    .size(36.dp)
                    .clickable { onBack() },
                contentAlignment = Alignment.Center,
            ) { TinyIcon(IconKind.Back, Ink, size = 20) }
        }
        Text(
            title,
            color = Ink,
            fontSize = 16.sp,
            lineHeight = 20.sp,
            fontWeight = FontWeight.SemiBold,
            modifier = Modifier.padding(start = if (onBack == null) 10.dp else 2.dp),
        )
        Spacer(Modifier.weight(1f))
        actions()
    }
}

@Composable
fun SectionTitle(text: String, trailing: String = "") {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(top = 18.dp, bottom = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(text, color = SectionInk, fontSize = 14.sp, lineHeight = 20.sp, fontWeight = FontWeight.Medium)
        Spacer(Modifier.weight(1f))
        if (trailing.isNotEmpty()) Text(trailing, color = InkFaint, fontSize = 12.sp, lineHeight = 17.sp)
    }
}

@Composable
fun Pill(text: String, color: Color = Good) {
    Row(
        modifier = Modifier
            .background(color.copy(alpha = 0.12f), RoundedCornerShape(50))
            .padding(horizontal = 8.dp, vertical = 3.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(Modifier.size(6.dp).background(color, CircleShape))
        Spacer(Modifier.width(6.dp))
        Text(text, color = color, fontSize = 11.sp, fontWeight = FontWeight.Medium)
    }
}

@Composable
fun PrimaryAction(
    text: String,
    enabled: Boolean = true,
    onClick: () -> Unit,
) {
    Button(
        onClick = onClick,
        enabled = enabled,
        modifier = Modifier.fillMaxWidth().height(48.dp),
        shape = RoundedCornerShape(14.dp),
        colors = ButtonDefaults.buttonColors(
            containerColor = Brand,
            contentColor = Color.White,
            disabledContainerColor = Brand.copy(alpha = 0.35f),
            disabledContentColor = Color.White.copy(alpha = 0.8f),
        ),
    ) { Text(text, fontSize = 15.sp, lineHeight = 20.sp, fontWeight = FontWeight.Medium) }
}

@Composable
fun HollowAction(text: String, onClick: () -> Unit) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .height(46.dp)
            .background(Panel, RoundedCornerShape(14.dp))
            .clickable { onClick() },
        horizontalArrangement = Arrangement.Center,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        TinyIcon(IconKind.Plus, Brand, size = 16)
        Spacer(Modifier.width(6.dp))
        Text(text, color = Brand, fontSize = 14.sp, fontWeight = FontWeight.Medium)
    }
}

/** White rounded card used for every list block on the light pages. */
@Composable
fun CardBox(
    modifier: Modifier = Modifier,
    padding: Int = 16,
    content: @Composable ColumnScope.() -> Unit,
) {
    Column(
        modifier = modifier
            .fillMaxWidth()
            .background(Panel, RoundedCornerShape(12.dp))
            .border(1.dp, Hairline, RoundedCornerShape(12.dp))
            .padding(padding.dp),
        content = content,
    )
}

@Composable
fun SettingRow(
    title: String,
    desc: String = "",
    trailing: String = "",
    danger: Boolean = false,
    showChevron: Boolean = true,
    icon: Int? = null,
    onClick: (() -> Unit)? = null,
) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 52.dp)
            .then(if (onClick != null) Modifier.clickable { onClick() } else Modifier)
            .padding(vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (icon != null) {
            OgvIcon(icon, size = 20.dp, tint = null)
            Spacer(Modifier.width(12.dp))
        }
        Column(Modifier.weight(1f)) {
            Text(title, color = if (danger) Bad else Ink, fontSize = 15.sp, lineHeight = 20.sp)
            if (desc.isNotEmpty()) {
                Spacer(Modifier.height(2.dp))
                Text(desc, color = InkDim, fontSize = 12.sp, lineHeight = 17.sp)
            }
        }
        if (trailing.isNotEmpty()) Text(trailing, color = InkDim, fontSize = 12.sp, lineHeight = 17.sp)
        if (showChevron) {
            Spacer(Modifier.width(4.dp))
            OgvIcon(OgvIcons.icArrowRight16, size = 16.dp, tint = null)
        }
    }
}

@Composable
fun SwitchRow(
    title: String,
    desc: String = "",
    checked: Boolean,
    onChange: (Boolean) -> Unit,
) {
    Row(
        modifier = Modifier.fillMaxWidth().padding(vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
) {
        Column(Modifier.weight(1f)) {
            Text(title, color = Ink, fontSize = 15.sp, lineHeight = 20.sp)
            if (desc.isNotEmpty()) {
                Spacer(Modifier.height(2.dp))
                Text(desc, color = InkDim, fontSize = 12.sp, lineHeight = 17.sp)
            }
        }
        Switch(
            checked = checked,
            onCheckedChange = onChange,
            colors = SwitchDefaults.colors(
                checkedThumbColor = Color.White,
                checkedTrackColor = Brand,
                uncheckedThumbColor = Color.White,
                uncheckedTrackColor = Color(0xFFD3D7DE),
                uncheckedBorderColor = Color(0xFFD3D7DE),
            ),
        )
    }
}

@Composable
fun DividerLine() {
    Box(Modifier.fillMaxWidth().height(1.dp).background(Divider))
}

@Composable
fun SegmentedTabs(labels: List<String>, selected: Int, onSelect: (Int) -> Unit) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .background(PanelHigh, RoundedCornerShape(10.dp))
            .padding(3.dp),
        horizontalArrangement = Arrangement.spacedBy(3.dp),
    ) {
        labels.forEachIndexed { i, label ->
            val active = i == selected
            Box(
                Modifier
                    .weight(1f)
                    .height(32.dp)
                    .background(if (active) Panel else Color.Transparent, RoundedCornerShape(8.dp))
                    .clickable { onSelect(i) },
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    label,
                    color = if (active) Ink else InkDim,
                    fontSize = 13.sp,
                    fontWeight = if (active) FontWeight.Medium else FontWeight.Normal,
                )
            }
        }
    }
}

@Composable
fun FieldLabel(text: String) {
    Text(text, color = InkDim, fontSize = 13.sp, lineHeight = 18.sp, modifier = Modifier.padding(bottom = 6.dp))
}

@Composable
fun KeyValue(key: String, value: String) {
    Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
        Text(key, color = InkDim, fontSize = 11.sp)
        Text(value, color = Ink, fontSize = 13.sp)
    }
}