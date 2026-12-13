package com.opengv.controller.ui

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.Image
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.withTransform
import androidx.compose.ui.graphics.ColorFilter
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp

private val ogvGlyphById = OgvGlyph.entries.associateBy(OgvGlyph::id)
private val OgvBlue = Color(0xFF3A7BFC)
private val OgvInk = Color(0xFF263246)
private val OgvMuted = Color(0xFF8E9AAC)
private val OgvGreen = Color(0xFF1AB394)
private val OgvPaleBlue = Color(0xFFE8F2FF)

/** Draws OpenGV-authored linework at any size; unregistered legacy IDs fall back to Android resources. */
@Composable
fun OgvIcon(id: Int, size: Dp = 24.dp, tint: Color? = Color.White, alpha: Float = 1f, modifier: Modifier = Modifier) {
    val glyph = remember(id) { ogvGlyphById[id] }
    if (glyph == null) {
        Image(painterResource(id), contentDescription = null, contentScale = ContentScale.Fit, alpha = alpha,
            colorFilter = tint?.let { ColorFilter.tint(it) }, modifier = modifier.size(size))
    } else {
        Canvas(modifier.alpha(alpha).size(size)) {
            val sx = this.size.width / 100f
            val sy = this.size.height / 100f
            val line = tint ?: if (glyph in setOf(OgvGlyph.HomeActive, OgvGlyph.AssistActive, OgvGlyph.ProfileActive)) OgvBlue else OgvInk
            withTransform({ scale(sx, sy, pivot = Offset.Zero) }) { drawOgvGlyph(glyph, line) }
        }
    }
}

private fun DrawScope.drawOgvGlyph(g: OgvGlyph, ink: Color) {
    val accent = if (ink == Color.White) Color.White else OgvBlue
    val quiet = if (ink == Color.White) Color(0xFFCAD2DE) else OgvMuted
    val w = 6f
    fun path(color: Color = ink, width: Float = w, dash: Float? = null, build: Path.() -> Unit) {
        val p = Path().apply(build)
        drawPath(p, color, style = Stroke(width, cap = StrokeCap.Round, join = StrokeJoin.Round,
            pathEffect = dash?.let { PathEffect.dashPathEffect(floatArrayOf(it, it), 0f) }))
    }
    fun line(x1: Float, y1: Float, x2: Float, y2: Float, color: Color = ink, width: Float = w) =
        drawLine(color, Offset(x1,y1), Offset(x2,y2), width, StrokeCap.Round)
    fun frame(x: Float,y: Float,ww: Float,hh: Float,color: Color = ink,r: Float = 8f, width: Float = w) =
        drawRoundRect(color, Offset(x,y), Size(ww,hh), CornerRadius(r), style = Stroke(width, cap = StrokeCap.Round, join = StrokeJoin.Round))
    when (g) {
        OgvGlyph.HomeIdle, OgvGlyph.HomeActive -> {
            path { moveTo(15f,47f); lineTo(50f,18f); lineTo(85f,47f); lineTo(78f,47f); lineTo(78f,82f); lineTo(57f,82f); lineTo(57f,60f); lineTo(43f,60f); lineTo(43f,82f); lineTo(22f,82f); lineTo(22f,47f); close() }
            if (g == OgvGlyph.HomeActive) drawRoundRect(accent, Offset(42f,59f), Size(16f,23f), CornerRadius(2f))
        }
        OgvGlyph.Cloud -> {
            path { moveTo(28f,72f); cubicTo(10f,72f,12f,47f,28f,45f); cubicTo(34f,22f,66f,21f,75f,43f); cubicTo(94f,46f,93f,73f,75f,73f); lineTo(28f,72f) }
            line(35f,54f,65f,54f,accent,5f); line(35f,64f,60f,64f,quiet,4f)
        }
        OgvGlyph.AssistIdle, OgvGlyph.AssistActive -> {
            drawCircle(ink, 10f, Offset(36f,34f), style=Stroke(w)); drawCircle(ink, 8f, Offset(67f,39f), style=Stroke(w))
            path { moveTo(17f,77f); cubicTo(18f,56f,51f,52f,55f,76f); moveTo(58f,72f); cubicTo(60f,57f,82f,58f,84f,75f) }
            line(43f,47f,59f,47f,accent,5f); line(56f,43f,61f,47f,accent,5f); line(56f,51f,61f,47f,accent,5f)
        }
        OgvGlyph.ProfileIdle, OgvGlyph.ProfileActive -> {
            drawCircle(ink, 15f, Offset(50f,32f), style=Stroke(w))
            path { moveTo(18f,83f); cubicTo(20f,58f,38f,53f,50f,53f); cubicTo(68f,53f,80f,64f,82f,83f) }
            if (g == OgvGlyph.ProfileActive) drawCircle(accent, 5f, Offset(77f,23f))
        }
        OgvGlyph.DeviceOnline, OgvGlyph.DeviceOffline -> {
            frame(12f,17f,76f,58f,ink,8f); line(50f,76f,50f,86f); line(35f,87f,65f,87f)
            line(22f,31f,77f,31f,quiet,4f); line(22f,41f,47f,41f,quiet,4f)
            drawCircle(if(g==OgvGlyph.DeviceOnline) OgvGreen else quiet, 7f, Offset(74f,65f))
        }
        OgvGlyph.Search -> { drawCircle(ink, 29f, Offset(43f,42f), style=Stroke(w)); line(64f,64f,84f,84f) }
        OgvGlyph.Clear -> { drawCircle(quiet, 39f, Offset(50f,50f), style=Stroke(5f)); line(36f,36f,64f,64f,ink,6f); line(64f,36f,36f,64f,ink,6f) }
        OgvGlyph.Arrow -> path { moveTo(37f,22f); lineTo(66f,50f); lineTo(37f,78f) }
        OgvGlyph.Settings -> { drawCircle(ink, 22f, Offset(50f,50f), style=Stroke(w)); drawCircle(ink, 8f, Offset(50f,50f), style=Stroke(w)); for(a in 0..7){val t=a*0.785f; line(50f+30f*kotlin.math.cos(t),50f+30f*kotlin.math.sin(t),50f+39f*kotlin.math.cos(t),50f+39f*kotlin.math.sin(t))} }
        OgvGlyph.Message, OgvGlyph.Support -> {
            frame(15f,17f,70f,55f,ink,12f); path { moveTo(29f,72f); lineTo(25f,85f); lineTo(48f,72f) }
            if(g==OgvGlyph.Support){drawCircle(accent, 14f, Offset(50f,44f), style=Stroke(5f)); drawCircle(accent,3f,Offset(50f,39f)); line(50f,47f,50f,53f,accent,4f)}
            else {line(31f,36f,69f,36f,accent,5f); line(31f,50f,61f,50f,quiet,4f)}
        }
        OgvGlyph.Add -> { line(50f,22f,50f,78f,accent,8f); line(22f,50f,78f,50f,accent,8f) }
        OgvGlyph.Control -> { for(y in listOf(29f,50f,71f)) line(20f,y,80f,y,ink,5f); drawCircle(accent,8f,Offset(39f,29f)); drawCircle(accent,8f,Offset(62f,50f)); drawCircle(accent,8f,Offset(45f,71f)) }
        OgvGlyph.Desktop, OgvGlyph.Monitor -> { frame(12f,16f,76f,53f,ink,7f); line(50f,70f,50f,83f); line(33f,84f,67f,84f); if(g==OgvGlyph.Desktop){line(23f,27f,41f,27f,accent,4f);drawCircle(accent,3f,Offset(79f,26f))} }
        OgvGlyph.Keyboard -> { frame(10f,23f,80f,54f,ink,8f); for(y in listOf(39f,53f,67f)) for(x in listOf(24f,40f,56f,72f)) drawRoundRect(if(y==67f && x==40f) accent else quiet,Offset(x-4f,y-4f),Size(8f,8f),CornerRadius(2f)); line(39f,67f,61f,67f,accent,4f) }
        OgvGlyph.Mouse, OgvGlyph.MouseLeft, OgvGlyph.MouseRight, OgvGlyph.MouseMiddle, OgvGlyph.MouseLeftDown, OgvGlyph.MouseRightDown, OgvGlyph.MouseMiddleDown -> {
            val down=g in setOf(OgvGlyph.MouseLeftDown,OgvGlyph.MouseRightDown,OgvGlyph.MouseMiddleDown)
            val side=when(g){OgvGlyph.MouseRight,OgvGlyph.MouseRightDown->2;OgvGlyph.MouseMiddle,OgvGlyph.MouseMiddleDown->3;else->1}
            drawRoundRect(if(down) OgvPaleBlue else Color.Transparent,Offset(27f,12f),Size(46f,76f),CornerRadius(22f))
            drawRoundRect(ink,Offset(27f,12f),Size(46f,76f),CornerRadius(22f),style=Stroke(w))
            line(50f,13f,50f,43f,ink,5f)
            if(side==1) drawRoundRect(if(down) accent else quiet,Offset(30f,15f),Size(17f,26f),CornerRadius(8f))
            else if(side==2) drawRoundRect(if(down) accent else quiet,Offset(53f,15f),Size(17f,26f),CornerRadius(8f))
            else drawRoundRect(if(down) accent else quiet,Offset(46f,18f),Size(8f,15f),CornerRadius(4f))
            drawRoundRect(ink,Offset(46f,25f),Size(8f,13f),CornerRadius(4f),style=Stroke(3f))
        }
        OgvGlyph.File, OgvGlyph.Clipboard -> { path { moveTo(29f,14f); lineTo(61f,14f); lineTo(78f,31f); lineTo(78f,86f); lineTo(29f,86f); close(); moveTo(61f,15f); lineTo(61f,32f); lineTo(77f,32f); moveTo(39f,51f); lineTo(68f,51f); moveTo(39f,64f); lineTo(68f,64f) } }
        OgvGlyph.Pen -> { path { moveTo(25f,74f); lineTo(67f,26f); lineTo(79f,38f); lineTo(37f,82f); lineTo(21f,87f); close() }; line(63f,31f,75f,43f,accent,4f) }
        OgvGlyph.WindowGrid -> { for(x in listOf(18f,53f)) for(y in listOf(18f,53f)) frame(x,y,29f,29f,if(x==18f&&y==18f) accent else ink,4f,5f) }
        OgvGlyph.Rotate, OgvGlyph.Reboot, OgvGlyph.ChangeScreen -> { drawArc(ink,210f,275f,false,Offset(16f,16f),Size(68f,68f),style=Stroke(7f,cap=StrokeCap.Round)); path(accent,7f){moveTo(69f,15f);lineTo(86f,18f);lineTo(82f,35f)} }
        OgvGlyph.Sound, OgvGlyph.Volume, OgvGlyph.Mute -> { path { moveTo(15f,40f);lineTo(32f,40f);lineTo(51f,24f);lineTo(51f,76f);lineTo(32f,60f);lineTo(15f,60f);close() }; if(g==OgvGlyph.Mute){line(65f,36f,85f,64f,accent);line(85f,36f,65f,64f,accent)}else{drawArc(ink,-55f,110f,false,Offset(43f,28f),Size(40f,44f),style=Stroke(5f));drawArc(accent,-55f,110f,false,Offset(53f,17f),Size(50f,66f),style=Stroke(5f))} }
        OgvGlyph.Mic -> { drawRoundRect(ink,Offset(38f,14f),Size(24f,46f),CornerRadius(12f),style=Stroke(6f)); drawArc(ink,0f,180f,false,Offset(24f,30f),Size(52f,45f),style=Stroke(6f)); line(50f,75f,50f,87f); line(37f,87f,63f,87f) }
        OgvGlyph.Eye, OgvGlyph.Hide -> { path { moveTo(10f,50f);cubicTo(30f,20f,70f,20f,90f,50f);cubicTo(70f,80f,30f,80f,10f,50f) }; drawCircle(accent,11f,Offset(50f,50f)); if(g==OgvGlyph.Hide) line(20f,80f,80f,20f,ink,7f) }
        OgvGlyph.PictureInPicture -> { frame(13f,22f,73f,53f,ink,7f); drawRoundRect(Color.White,Offset(47f,45f),Size(39f,30f),CornerRadius(5f)); drawRoundRect(accent,Offset(47f,45f),Size(39f,30f),CornerRadius(5f),style=Stroke(5f)); line(22f,32f,37f,32f,quiet,4f) }
        OgvGlyph.Exit, OgvGlyph.Enter -> { frame(18f,14f,48f,72f,ink,5f); line(50f,50f,86f,50f,accent,7f); path(accent,7f){if(g==OgvGlyph.Exit){moveTo(73f,36f);lineTo(87f,50f);lineTo(73f,64f)}else{moveTo(70f,36f);lineTo(84f,50f);lineTo(70f,64f)}}; drawCircle(accent,3f,Offset(54f,50f)) }
        OgvGlyph.EnterFullscreen, OgvGlyph.ExitFullscreen, OgvGlyph.Expand, OgvGlyph.Collapse -> {
            for((x1,y1,x2,y2) in listOf(listOf(14f,35f,14f,14f),listOf(14f,14f,35f,14f),listOf(65f,14f,86f,14f),listOf(86f,14f,86f,35f),listOf(86f,65f,86f,86f),listOf(86f,86f,65f,86f),listOf(35f,86f,14f,86f),listOf(14f,86f,14f,65f))) line(x1,y1,x2,y2,if(g==OgvGlyph.Expand)accent else ink,7f)
            if(g==OgvGlyph.Expand){frame(34f,36f,32f,25f,ink,4f,4f);line(50f,61f,50f,69f,ink,4f)}
        }
        OgvGlyph.Shield -> { path { moveTo(50f,12f);lineTo(82f,24f);lineTo(78f,60f);cubicTo(74f,76f,59f,85f,50f,89f);cubicTo(41f,85f,26f,76f,22f,60f);lineTo(18f,24f);close() };path(accent,6f){moveTo(34f,50f);lineTo(46f,62f);lineTo(68f,38f)} }
        OgvGlyph.Paperclip -> path { moveTo(62f,30f);lineTo(40f,67f);cubicTo(31f,81f,12f,69f,22f,54f);lineTo(52f,20f);cubicTo(70f,0f,96f,20f,80f,42f);lineTo(51f,77f);cubicTo(31f,101f,1f,77f,17f,53f) }
        OgvGlyph.More -> for(y in listOf(28f,50f,72f)) drawCircle(ink,5f,Offset(50f,y))
        OgvGlyph.Info -> { drawCircle(ink,36f,Offset(50f,50f),style=Stroke(w));drawCircle(accent,4f,Offset(50f,32f));line(50f,45f,50f,69f,ink,7f) }
        OgvGlyph.Fingerprint -> { for(i in 0..4){val inset=i*7f;drawArc(if(i%2==0)accent else ink,200f,140f,false,Offset(15f+inset,18f+inset),Size(70f-inset*2,62f-inset),style=Stroke(4f));};path(ink,4f){moveTo(31f,61f);cubicTo(33f,72f,29f,82f,24f,89f);moveTo(50f,58f);cubicTo(54f,70f,51f,82f,48f,91f);moveTo(69f,61f);cubicTo(66f,73f,71f,83f,77f,89f)} }
        OgvGlyph.Lock, OgvGlyph.Unlock -> { path { moveTo(29f,46f);lineTo(29f,32f);cubicTo(29f,4f,72f,4f,72f,32f);lineTo(72f,46f) };if(g==OgvGlyph.Unlock)line(72f,24f,72f,45f,accent,7f);frame(20f,45f,60f,42f,ink,7f);drawCircle(accent,5f,Offset(50f,61f)) }
        OgvGlyph.Network -> { for(p in listOf(Offset(50f,24f),Offset(24f,72f),Offset(76f,72f))) drawCircle(accent,9f,p); line(45f,32f,29f,63f);line(55f,32f,71f,63f);line(34f,72f,66f,72f) }
        OgvGlyph.Gamepad -> { path { moveTo(30f,35f);lineTo(70f,35f);cubicTo(87f,35f,92f,58f,85f,75f);cubicTo(81f,87f,72f,79f,62f,68f);lineTo(38f,68f);cubicTo(28f,79f,19f,87f,15f,75f);cubicTo(8f,58f,13f,35f,30f,35f) };line(31f,48f,31f,64f,accent);line(23f,56f,39f,56f,accent);drawCircle(accent,4f,Offset(69f,51f));drawCircle(accent,4f,Offset(77f,61f)) }
        OgvGlyph.Mobile -> { frame(29f,10f,42f,80f,ink,9f); line(41f,20f,59f,20f,quiet,4f); drawCircle(accent,3f,Offset(50f,79f)) }
        OgvGlyph.Swap -> {path(accent){moveTo(18f,34f);lineTo(82f,34f);lineTo(68f,22f);moveTo(82f,34f);lineTo(68f,46f)};path(ink){moveTo(82f,66f);lineTo(18f,66f);lineTo(32f,54f);moveTo(18f,66f);lineTo(32f,78f)}}
        OgvGlyph.Clock -> {drawCircle(ink,37f,Offset(50f,50f),style=Stroke(w));line(50f,28f,50f,51f);line(50f,51f,68f,60f,accent)}
        OgvGlyph.GestureGuide -> {drawCircle(accent,8f,Offset(29f,43f));drawCircle(OgvGreen,8f,Offset(50f,31f));drawCircle(Color(0xFFF5A623),8f,Offset(71f,43f));path(ink){moveTo(30f,54f);cubicTo(30f,70f,42f,79f,50f,80f);cubicTo(59f,79f,70f,70f,70f,54f)}}
                OgvGlyph.Roller, OgvGlyph.RollerDown -> {drawRoundRect(if(g==OgvGlyph.RollerDown)OgvBlue else ink,Offset(37f,23f),Size(26f,54f),CornerRadius(13f),style=Stroke(6f));line(50f,31f,50f,45f,if(g==OgvGlyph.RollerDown)Color.White else accent,5f);path(ink){moveTo(50f,13f);lineTo(41f,22f);moveTo(50f,13f);lineTo(59f,22f);moveTo(50f,87f);lineTo(41f,78f);moveTo(50f,87f);lineTo(59f,78f)}}
        OgvGlyph.GestureDrag -> {drawRoundRect(Color(0xFFEAF2FF),Offset(18f,16f),Size(64f,68f),CornerRadius(24f));path(ink){moveTo(44f,70f);lineTo(44f,47f);cubicTo(44f,39f,54f,39f,54f,47f);lineTo(54f,57f);lineTo(72f,54f);cubicTo(83f,53f,84f,62f,82f,71f);cubicTo(78f,83f,68f,87f,56f,87f);lineTo(43f,84f);lineTo(31f,72f);cubicTo(25f,66f,32f,59f,38f,64f);close()};path(accent,6f){moveTo(24f,33f);lineTo(76f,33f);moveTo(68f,25f);lineTo(76f,33f);lineTo(68f,41f)}}
        OgvGlyph.GestureScale -> {drawCircle(Color(0xFFEAF2FF),34f,Offset(50f,50f));drawCircle(accent,10f,Offset(29f,50f));drawCircle(OgvGreen,10f,Offset(71f,50f));path(ink,5f){moveTo(38f,50f);lineTo(61f,50f);moveTo(38f,50f);lineTo(45f,43f);moveTo(38f,50f);lineTo(45f,57f);moveTo(62f,50f);lineTo(55f,43f);moveTo(62f,50f);lineTo(55f,57f)}}
        OgvGlyph.GestureScroll -> {frame(29f,14f,42f,72f,ink,16f);line(50f,26f,50f,44f,accent,6f);path(accent,6f){moveTo(41f,36f);lineTo(50f,26f);lineTo(59f,36f);moveTo(50f,74f);lineTo(50f,56f);moveTo(41f,64f);lineTo(50f,74f);lineTo(59f,64f)}}
        OgvGlyph.Backspace -> {path {moveTo(34f,20f);lineTo(86f,20f);lineTo(86f,80f);lineTo(34f,80f);lineTo(12f,50f);close()};line(45f,39f,69f,61f,accent);line(69f,39f,45f,61f,accent)}
        OgvGlyph.Enter -> { path { moveTo(16f,20f); lineTo(84f,20f); lineTo(84f,80f); lineTo(16f,80f); close() }; line(28f,50f,69f,50f,accent,6f); path(accent,6f){moveTo(58f,38f);lineTo(70f,50f);lineTo(58f,62f)} }
        OgvGlyph.ArrowUp, OgvGlyph.ArrowDown, OgvGlyph.ArrowLeft, OgvGlyph.ArrowRight -> {
            val pts=when(g){OgvGlyph.ArrowUp->listOf(50f,18f,50f,82f,25f,43f,50f,18f,75f,43f);OgvGlyph.ArrowDown->listOf(50f,82f,50f,18f,25f,57f,50f,82f,75f,57f);OgvGlyph.ArrowLeft->listOf(18f,50f,82f,50f,43f,25f,18f,50f,43f,75f);else->listOf(82f,50f,18f,50f,57f,25f,82f,50f,57f,75f)};line(pts[0],pts[1],pts[2],pts[3]);path { moveTo(pts[4],pts[5]);lineTo(pts[6],pts[7]);lineTo(pts[8],pts[9]) }
        }
        OgvGlyph.WindowsKey -> {for(r in 0..1)for(c in 0..1)drawRoundRect(ink,Offset(22f+c*29f,24f+r*27f),Size(24f,21f),CornerRadius(3f));line(52f,25f,52f,73f,accent,3f)}
        OgvGlyph.Checkbox -> {frame(18f,18f,64f,64f,ink,12f);path(accent,8f){moveTo(32f,51f);lineTo(45f,65f);lineTo(70f,37f)}}
        OgvGlyph.Shutdown -> {drawArc(ink,45f,270f,false,Offset(22f,22f),Size(56f,56f),style=Stroke(7f));line(50f,13f,50f,51f,accent,8f)}
        OgvGlyph.FileTransfer -> { path { moveTo(28f,13f); lineTo(58f,13f); lineTo(74f,29f); lineTo(74f,86f); lineTo(28f,86f); close(); moveTo(58f,14f); lineTo(58f,30f); lineTo(73f,30f) }; path(accent,6f){moveTo(38f,55f);lineTo(66f,55f);lineTo(57f,47f);moveTo(66f,55f);lineTo(57f,63f)} }
        OgvGlyph.Port -> {frame(18f,35f,64f,37f,ink,8f);line(33f,35f,33f,21f,accent);line(50f,35f,50f,21f,accent);line(67f,35f,67f,21f,accent);line(36f,72f,36f,84f);line(64f,72f,64f,84f);line(36f,84f,64f,84f)}
        OgvGlyph.Terminal -> {frame(14f,18f,72f,64f,ink,8f);path(accent,6f){moveTo(27f,36f);lineTo(42f,49f);lineTo(27f,62f)};line(50f,62f,72f,62f,quiet,5f)}
        OgvGlyph.Touch -> {drawCircle(accent,30f,Offset(50f,50f),style=Stroke(6f));drawCircle(accent,10f,Offset(50f,50f));drawCircle(Color(0x553A7BFC),43f,Offset(50f,50f))}
        OgvGlyph.Check -> path(accent,9f){moveTo(20f,52f);lineTo(42f,74f);lineTo(82f,28f)}
        OgvGlyph.Sleep -> {drawCircle(Color(0xFFFFC857),31f,Offset(45f,49f));drawCircle(Color.White,29f,Offset(58f,39f));drawCircle(accent,3f,Offset(75f,27f));drawCircle(accent,2f,Offset(83f,40f))}
        OgvGlyph.Collapse -> {line(22f,50f,78f,50f,accent,7f);line(34f,34f,66f,34f,ink,5f);line(34f,66f,66f,66f,ink,5f)}
        OgvGlyph.Radio -> {drawCircle(ink,7f,Offset(50f,72f));drawArc(accent,220f,100f,false,Offset(29f,47f),Size(42f,42f),style=Stroke(5f));drawArc(accent,220f,100f,false,Offset(12f,30f),Size(76f,76f),style=Stroke(5f))}
        OgvGlyph.Refresh -> {drawArc(accent,42f,280f,false,Offset(17f,17f),Size(66f,66f),style=Stroke(7f,cap=StrokeCap.Round));path(accent,7f){moveTo(68f,14f);lineTo(86f,16f);lineTo(82f,34f)} }
        OgvGlyph.DeviceGuide -> {
            drawRoundRect(OgvPaleBlue,Offset(9f,16f),Size(68f,49f),CornerRadius(7f));drawRoundRect(accent,Offset(9f,16f),Size(68f,49f),CornerRadius(7f),style=Stroke(5f));
            drawRoundRect(Color.White,Offset(15f,22f),Size(56f,37f),CornerRadius(3f));drawRoundRect(Color(0xFFE7EFF8),Offset(20f,27f),Size(46f,27f),CornerRadius(2f));
            line(43f,66f,43f,77f,ink,5f);line(30f,78f,57f,78f,ink,5f);drawRoundRect(OgvBlue,Offset(21f,81f),Size(44f,7f),CornerRadius(3f));
            drawRoundRect(Color(0xFFF5A623),Offset(69f,35f),Size(23f,45f),CornerRadius(6f));drawRoundRect(ink,Offset(69f,35f),Size(23f,45f),CornerRadius(6f),style=Stroke(4f));
            drawRoundRect(Color.White,Offset(73f,40f),Size(15f,32f),CornerRadius(2f));drawCircle(OgvGreen,3f,Offset(80f,76f))
        }
        else -> Unit
    }
}
