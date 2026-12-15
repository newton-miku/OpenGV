package com.opengv.controller

import android.app.Activity
import android.app.Instrumentation
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.consumeWindowInsets
import androidx.compose.foundation.layout.displayCutout
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.systemBars
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.width
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.Modifier
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.platform.ComposeView
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.ViewRootForTest
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.semantics.getAllSemanticsNodes
import androidx.compose.ui.semantics.getOrNull
import androidx.compose.ui.state.ToggleableState
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import com.opengv.controller.session.PANEL_CONTROL
import com.opengv.controller.session.PANEL_KEYBOARD
import com.opengv.controller.session.SessionState
import com.opengv.controller.session.SessionTopBar
import com.opengv.controller.session.SessionUi
import com.opengv.controller.session.StreamSample
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit

/** Isolated Compose surface: no connection or real input, including when exercising the actions. */
internal fun Instrumentation.checkSessionTopBar(home: Activity) {
    val stream = SessionUi(
        state = SessionState.STREAMING, name = "一台很长的电脑-Desktop".repeat(20),
        presented = 500, videoW = 1920, videoH = 1080,
        sample = StreamSample(60, 47, 2380, 1_000_000, null, 59, 58, null),
    )

    fun verify(
        ui: SessionUi,
        status: String?,
        metric: String? = null,
        width: Int = 320,
        fontScale: Float = 1f,
        rail: Int = 0,
        pointerButtons: Boolean = false,
        pixelsPerDp: Float = 1f,
    ) {
        val density = Density(pixelsPerDp, fontScale)
        lateinit var view: ComposeView
        val laidOut = CountDownLatch(1)
        val clicks = mutableListOf<String>()
        runOnMainSync {
            view = ComposeView(home)
            home.setContentView(view)
            view.setContent {
                // Force a known content width, independent of emulator DPI, cutout and system bars.
                CompositionLocalProvider(LocalDensity provides density) {
                    Box(
                        Modifier.consumeWindowInsets(WindowInsets.systemBars.union(WindowInsets.displayCutout))
                            .onGloballyPositioned { laidOut.countDown() },
                    ) {
                        SessionTopBar(
                            ui, { clicks += "gate" }, { clicks += "exit" },
                            modifier = Modifier.width(width.dp).heightIn(max = 300.dp),
                            toolbarInset = rail.dp,
                            pointerButtonsOn = pointerButtons,
                        )
                    }
                }
            }
        }
        check(laidOut.await(3, TimeUnit.SECONDS)) { "Top bar did not lay out: $status" }
        var outcome: Result<Unit>? = null
        runOnMainSync {
            outcome = runCatching {
                val owner = (view.getChildAt(0) as ViewRootForTest).semanticsOwner
                val nodes = owner.getAllSemanticsNodes(mergingEnabled = false)
                val buttons = nodes.filter { SemanticsActions.OnClick in it.config }
                val texts = nodes.mapNotNull { it.config.getOrNull(SemanticsProperties.Text)?.firstOrNull()?.text }
                if (status == null) {
                    check(buttons.isEmpty() && texts.isEmpty()) { "Unexpected bar: $texts" }
                    return@runCatching
                }
                check(status in texts) { "Missing $status in $texts" }
                check(texts.filter { "FPS" in it || "bps" in it || "采样中" in it } == listOfNotNull(metric)) {
                    "Expected $metric, got $texts"
                }
                val exit = buttons.single { it.config.getOrNull(SemanticsProperties.Role) == Role.Button }
                check(exit.config[SemanticsProperties.ContentDescription].single() ==
                    if (ui.demo) "退出演示" else "退出会话")
                val rightEdge = with(density) {
                    width.dp.roundToPx() - (if (pointerButtons) 98 else rail).dp.roundToPx()
                }
                val target = with(density) { 48.dp.roundToPx() }
                val bottom = with(density) { 4.dp.roundToPx() } + target
                for (button in buttons) {
                    val r = button.boundsInRoot
                    check(r.width >= target && r.height >= target && r.top >= 0 && r.bottom <= bottom &&
                        r.left >= 0 && r.right <= rightEdge) { "Out of bounds: $r, $texts" }
                }
                val gate = buttons.singleOrNull { it.config.getOrNull(SemanticsProperties.Role) == Role.Switch }
                val label = if (ui.inputOn) "操作已开" else "操作已关"
                val live = ui.state == SessionState.STREAMING || ui.state == SessionState.INVALIDATED
                check((gate != null) == live && (label in texts) == live)
                if (gate != null) check(gate.boundsInRoot.right <= exit.boundsInRoot.left)
                for (node in nodes) {
                    val text = node.config.getOrNull(SemanticsProperties.Text)?.firstOrNull()?.text ?: continue
                    val layouts = mutableListOf<TextLayoutResult>()
                    check(node.config[SemanticsActions.GetTextLayoutResult].action?.invoke(layouts) == true)
                    val layout = layouts.single()
                    check(layout.lineCount == 1 && (text == ui.name || text == ui.detail || !layout.hasVisualOverflow)) {
                        "Clipped $text at $width/$fontScale (${pixelsPerDp}x): size=${layout.size}, " +
                            "paragraph=${layout.multiParagraph.width}×${layout.multiParagraph.height}, " +
                            "lineEnd=${layout.getLineRight(0)}, lines=${layout.lineCount}, " +
                            "overflowX=${layout.didOverflowWidth}, overflowY=${layout.didOverflowHeight}, " +
                            "constraints=${layout.layoutInput.constraints}, bounds=${node.boundsInRoot}"
                    }
                    if (text == metric || text == status || text == label) {
                        check(!layout.isLineEllipsized(0) && layout.getLineEnd(0, visibleEnd = true) == text.length &&
                            layout.getLineLeft(0) >= 0 && layout.getLineRight(0) <= node.boundsInRoot.width) {
                            "Incomplete $text at $width/$fontScale (${pixelsPerDp}x): line=${layout.getLineLeft(0)}.." +
                                "${layout.getLineRight(0)}, bounds=${node.boundsInRoot}"
                        }
                    }
                    if (text != label) check(node.boundsInRoot.right <= (gate ?: exit).boundsInRoot.left)
                }
                val enabled = ui.state == SessionState.STREAMING && ui.presented > 0 && ui.videoW > 0 && ui.videoH > 0
                if (gate != null) {
                    check(gate.config[SemanticsProperties.ToggleableState] == ToggleableState(ui.inputOn))
                    check((SemanticsProperties.Disabled !in gate.config) == enabled)
                    if (enabled) gate.config[SemanticsActions.OnClick].action?.invoke()
                }
                exit.config[SemanticsActions.OnClick].action?.invoke()
                check(clicks == if (enabled) listOf("gate", "exit") else listOf("exit"))
            }
        }
        checkNotNull(outcome).getOrThrow()
    }

    verify(stream, "已连接", "47 FPS · 2.38 Mbps")
    verify(stream, "已连接", "47 FPS · 2.38 Mbps", pixelsPerDp = 1.375f)
    verify(stream, "已连接", "47 FPS · 2.38 Mbps", width = 420)
    verify(stream, "已连接", "47 FPS", fontScale = 1.3f)
    verify(stream, "已连接", "47 FPS", width = 250)
    verify(stream.copy(sample = stream.sample!!.copy(presentedFps = 0, videoKbps = 0)), "已连接", "0 FPS · 0 kbps")
    verify(stream.copy(sample = null), "已连接", "采样中")
    verify(stream.copy(demo = true), "演示画面", "47 FPS")
    verify(stream.copy(showStats = false, panel = PANEL_KEYBOARD), "已连接")
    verify(stream.copy(inputOn = true, pointerLocked = true), "锁鼠", width = 240, fontScale = 2f, rail = 60)
    verify(stream, "在线", width = 240, fontScale = 2f, rail = 60, pointerButtons = true)
    verify(stream, "在线", width = 240, fontScale = 2f, pointerButtons = true, pixelsPerDp = 1.375f)
    verify(stream.copy(presented = 0), "待帧", width = 240, fontScale = 2f, pointerButtons = true)
    verify(stream.copy(state = SessionState.INVALIDATED), "重建", width = 240, fontScale = 2f, pointerButtons = true)
    verify(stream.copy(inputOn = true, showStats = false), "已连接", rail = 60, pointerButtons = true)
    verify(stream.copy(showStats = false, inputOn = true, pointerLocked = true), "鼠标已锁定")
    verify(stream.copy(presented = 0), "等待首帧")
    verify(stream.copy(state = SessionState.INVALIDATED), "画面重建中")
    verify(stream.copy(state = SessionState.WAITING_CONSENT, detail = "连接详情".repeat(80)), "等待对方同意")
    verify(stream.copy(panel = PANEL_CONTROL), null)
    verify(stream.copy(overlayOn = false), null)
    verify(stream.copy(guidePage = 0), null)
    verify(stream.copy(vkEditing = true), null)
}
