package com.opengv.controller.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color

// Light surface with a single blue accent, matching how the product reads on a
// phone: white cards on a near-white page, one saturated blue for actions.
val Brand = Color(0xFF3A7BFC)
val BrandDeep = Color(0xFF0B66DD)
val BrandSoft = Color(0xFF7BA7FF)
val Accent = Brand

// 页面底色与描边跟随 UU：#F0F4F7 底、#0E192D 10% 描边、#0E192D 5% 浅底、选中底 #E8F2FF。
val Bg = Color(0xFFF0F4F7)
val Panel = Color(0xFFFFFFFF)
val PanelHigh = Color(0xFFEDF0F5)
val Divider = Color(0x1A0E192D)
val Hairline = Color(0x1A0E192D)
val ChipBg = Color(0x0D0E192D)
val SelectedBg = Color(0xFFE8F2FF)

// 文字三级：black 90% / 60% / 45%；分组标题 #626269。
val Ink = Color(0xE609090A)
val InkDim = Color(0x9909090A)
val InkFaint = Color(0x7309090A)
val SectionInk = Color(0xFF626269)

val Good = Color(0xFF1AB394)
val Warn = Color(0xFFF5A623)
val Bad = Color(0xFFE63924)

// The remote surface stays black; controls sit on a scrim above it.
val CanvasBg = Color(0xFF000000)
val Scrim = Color(0xE6101114)
val ScrimSoft = Color(0x99101114)
val OverlayInk = Color(0xFFF5F7FA)
val OverlayDim = Color(0xFFB9BFC9)

private val scheme = lightColorScheme(
    primary = Brand,
    onPrimary = Color.White,
    secondary = Good,
    background = Bg,
    onBackground = Ink,
    surface = Panel,
    onSurface = Ink,
    surfaceVariant = PanelHigh,
    onSurfaceVariant = InkDim,
    outline = Divider,
    error = Bad,
)

@Composable
fun OgvTheme(content: @Composable () -> Unit) {
    MaterialTheme(colorScheme = scheme, content = content)
}

/**
 * 浅色主界面的外壳：背景铺到系统栏下面，内容避开状态栏与导航栏
 * （横屏时导航栏在右侧，不处理的话会盖住页面右缘）。
 */
@Composable
fun OgvPageTheme(content: @Composable () -> Unit) {
    OgvTheme {
        Box(Modifier.fillMaxSize().background(Bg)) {
            Box(Modifier.fillMaxSize().windowInsetsPadding(WindowInsets.safeDrawing)) { content() }
        }
    }
}