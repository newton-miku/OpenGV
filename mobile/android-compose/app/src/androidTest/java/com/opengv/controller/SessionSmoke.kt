package com.opengv.controller

import android.view.KeyEvent
import android.view.MotionEvent
import android.view.InputDevice
import androidx.compose.ui.platform.ComposeView
import com.opengv.controller.session.GameBindings
import com.opengv.controller.session.TOUCH_LAYOUT
import com.opengv.controller.session.VkKind
import com.opengv.controller.session.GAME_LAYOUT
import com.opengv.controller.session.OFFICE_LAYOUT
import com.opengv.controller.session.VkStore
import com.opengv.controller.session.VkProfiles
import com.opengv.controller.session.VkLayer
import android.view.SurfaceView
import android.view.View
import android.view.ViewGroup
import com.opengv.controller.session.windowsKey
import android.app.Activity
import android.app.Instrumentation
import android.content.Intent
import android.os.Bundle
import android.os.SystemClock
import com.opengv.controller.session.SessionActivity
import com.opengv.controller.session.layoutTemplates
import com.opengv.controller.session.SessionState
import com.opengv.controller.session.TouchMapper

/** Offline smoke runner: no account, host, network target or test framework needed. */
class SessionSmoke : Instrumentation() {
    override fun onCreate(arguments: Bundle?) {
        super.onCreate(arguments)
        start()
    }

    private fun checkMapping(home: Activity) {
        val workspace = home.getSharedPreferences("test_vk_workspace", 0)
        workspace.edit().clear().putBoolean("enabled", false).apply()
        for (template in layoutTemplates) {
            val normal = template.preview(false)
            val mirrored = checkNotNull(VkStore.parseCode(VkStore.exportCode(template.preview(true))))
            check(VkStore.parseCode(VkStore.exportCode(normal)) == normal)
            check(normal.size == mirrored.size)
            normal.zip(mirrored).forEach { (a, b) ->
                check(a.copy(x = b.x) == b && kotlin.math.abs(a.x + b.x - 1f) < .001f)
            }
            VkStore.replace(workspace, normal)
            check(workspace.getBoolean("enabled", false))
            VkStore.replace(workspace, normal)
            check(VkStore.undo(workspace) && !VkStore.undo(workspace))
            check(workspace.getString("keys", null) == "" && !workspace.getBoolean("enabled", true))
        }
        workspace.edit().clear().apply()
        val game = checkNotNull(VkStore.parseCode(GAME_LAYOUT))
        check(game.size == 10 && VkStore.parseCode(VkStore.exportCode(game)) == game)
        check(VkStore.parseCode(OFFICE_LAYOUT)?.size == 6)
        check(VkStore.parseCode("$GAME_LAYOUT,bad") == null)
        check(VkStore.parseCode("OGVK1:X.88.0.NaN.500") == null)
        val touch = checkNotNull(VkStore.parseCode(TOUCH_LAYOUT))
        check(VkStore.exportCode(touch) == TOUCH_LAYOUT)
        check(VkStore.parseCode(TOUCH_LAYOUT.replace("STICK", "UNKNOWN")) == null)
        check(VkStore.parseCode(TOUCH_LAYOUT.replace("100.85", "176.85")) == null)
        check(VkStore.parseCode(TOUCH_LAYOUT.replace("100.85", "100.9")) == null)
        check(VkStore.parseCode(TOUCH_LAYOUT.replace("摇杆.0", "摇杆.87")) == null)
        val games = targetContext.getSharedPreferences("test_game_bindings", 0)
        games.edit().clear().apply()
        val prefs = targetContext.getSharedPreferences("test_vk_profiles", 0)
        prefs.edit().clear().apply()
        try {
            val profiles = VkProfiles(prefs)
            val bindings = GameBindings(games)
            val one = "a".repeat(32)
            val two = "b".repeat(32)
            bindings.bind(one, "横屏")
            bindings.bind(two, "标准")
            check(profiles.save("横屏", touch) && profiles.save("标准", game))
            check(bindings.resolve(one, profiles) == touch && bindings.resolve(two, profiles) == game)
            check(bindings.resolve("", profiles) == null)
            bindings.bind(one, "")
            bindings.forget("标准")
            check(bindings.resolve(one, profiles) == null && bindings.resolve(two, profiles) == null)
            profiles.remove("横屏")
            profiles.remove("标准")
            check(!profiles.save("", game) && !profiles.save("空", emptyList()))
            repeat(12) { check(profiles.save("游戏$it", game)) }
            check(!profiles.save("满", game))
            check(profiles.save("游戏0", checkNotNull(VkStore.parseCode(OFFICE_LAYOUT))))
            check(VkProfiles(prefs).read()["游戏0"] == OFFICE_LAYOUT)
            profiles.remove("游戏0")
            check(profiles.save("新增", game) && profiles.read().size == 12)
        } finally {
            games.edit().clear().apply()
            prefs.edit().clear().apply()
        }
        val edges = mutableListOf<String>()
        lateinit var view: ComposeView
        var keys = listOf(game[0].copy(x = .25f, y = .5f), game[3].copy(x = .75f, y = .5f))
        runOnMainSync {
            view = ComposeView(home)
            home.setContentView(view)
            view.setContent { VkLayer(keys, false, { _, _, _ -> error("moved") }) { key, down ->
                edges += key.label + if (down) "+" else "-"
            } }
        }
        waitForIdleSync()
        val start = SystemClock.uptimeMillis()
        fun send(action: Int, count: Int, offset: Float = 0f) = runOnMainSync {
            val properties = Array(count) { i -> MotionEvent.PointerProperties().apply {
                id = i
                toolType = MotionEvent.TOOL_TYPE_FINGER
            } }
            val coords = Array(count) { i -> MotionEvent.PointerCoords().apply {
                x = (keys[i].x + offset) * view.width
                y = keys[i].y * view.height
                pressure = 1f
                size = 1f
            } }
            val ev = MotionEvent.obtain(start, SystemClock.uptimeMillis(), action, count, properties,
                coords, 0, 0, 1f, 1f, 0, 0, InputDevice.SOURCE_TOUCHSCREEN, 0)
            try { view.dispatchTouchEvent(ev) } finally { ev.recycle() }
        }
        send(MotionEvent.ACTION_DOWN, 1)
        send(MotionEvent.ACTION_POINTER_DOWN or (1 shl MotionEvent.ACTION_POINTER_INDEX_SHIFT), 2)
        SystemClock.sleep(600)
        runOnMainSync { check(edges == listOf("W+", "D+")) { edges.toString() } }
        send(MotionEvent.ACTION_POINTER_UP or (1 shl MotionEvent.ACTION_POINTER_INDEX_SHIFT), 2)
        send(MotionEvent.ACTION_CANCEL, 1)
        waitForIdleSync()
        check(edges == listOf("W+", "D+", "D-", "W-")) { edges.toString() }
        val original = keys
        val touchReady = java.util.concurrent.CountDownLatch(1)
        val moves = mutableListOf<Long>()
        runOnMainSync {
            edges.clear()
            keys = listOf(touch[0].copy(x = .25f, y = .25f), touch[1].copy(x = .75f, y = .25f, scale = 75),
                touch[2].copy(x = .25f, y = .75f), touch[3].copy(x = .75f, y = .75f))
            view.setContent {
                androidx.compose.runtime.SideEffect { touchReady.countDown() }
                VkLayer(keys, false, { _, _, _ -> error("moved") }, { dx, dy -> check(dy == 0L); moves += dx }) { key, down ->
                    val label = if (key.kind == VkKind.STICK) key.vk.toChar().toString() else key.kind.name
                    edges += label + if (down) "+" else "-"
                }
            }
        }
        check(touchReady.await(3, java.util.concurrent.TimeUnit.SECONDS))
        waitForIdleSync()
        send(MotionEvent.ACTION_DOWN, 1)
        for (i in 1..3) send(MotionEvent.ACTION_POINTER_DOWN or (i shl MotionEvent.ACTION_POINTER_INDEX_SHIFT), i + 1)
        send(MotionEvent.ACTION_MOVE, 4, .1f)
        send(MotionEvent.ACTION_MOVE, 4, -.1f)
        send(MotionEvent.ACTION_CANCEL, 4)
        waitForIdleSync()
        check(moves.size == 2 && moves[0] > 0 && moves[1] < 0) { moves.toString() }
        check(edges.take(5) == listOf("LEFT+", "RIGHT+", "D+", "D-", "A+") &&
            edges.drop(5).sorted() == listOf("A-", "LEFT-", "RIGHT-")) { edges.toString() }
        keys = original
        val editingReady = java.util.concurrent.CountDownLatch(1)
        var moved = 0f
        runOnMainSync {
            view.setContent {
                androidx.compose.runtime.SideEffect { editingReady.countDown() }
                VkLayer(keys, true, { id, x, _ -> check(id == keys.first().id); moved = x }) { _, _ ->
                    error("layout editing sent a key")
                }
            }
        }
        check(editingReady.await(3, java.util.concurrent.TimeUnit.SECONDS))
        waitForIdleSync()
        send(MotionEvent.ACTION_DOWN, 1)
        send(MotionEvent.ACTION_MOVE, 1, .12f)
        send(MotionEvent.ACTION_MOVE, 1, .22f)
        send(MotionEvent.ACTION_UP, 1, .22f)
        waitForIdleSync()
        check(moved in 0.35f..0.50f) { "drag failed: $moved, events=$edges" }

        val keyboardReady = java.util.concurrent.CountDownLatch(1)
        val owners = mutableMapOf<Int, Int>()
        var scale = 0f
        runOnMainSync {
            edges.clear()
            view.setContent {
                val config = androidx.compose.ui.platform.LocalConfiguration.current
                val density = androidx.compose.ui.platform.LocalDensity.current.density
                androidx.compose.runtime.SideEffect {
                    scale = minOf(view.width / density / 363f, (config.screenHeightDp * .6f - 48f) / 252f)
                        .coerceIn(.7f, 1.3f)
                    keyboardReady.countDown()
                }
                com.opengv.controller.session.KeyboardPanel({ _, _ -> error("unexpected text") }, true,
                    { owner, code, mods ->
                        check(owners.put(owner, code) == null)
                        edges += "$code+$mods"
                    }, { owner, code ->
                        check(owners.remove(owner) == code)
                        edges += "$code-"
                    }, {})
            }
        }
        check(keyboardReady.await(3, java.util.concurrent.TimeUnit.SECONDS))
        waitForIdleSync()
        fun keyY(dp: Float) = (48f + dp * scale) * view.resources.displayMetrics.density / view.height
        // Shift, A, S. Cancel the entire chord, then make sure Shift does not stick.
        keys = listOf(game[0].copy(x = .06f, y = keyY(174f)),
            game[1].copy(x = .18f, y = keyY(125f)), game[2].copy(x = .27f, y = keyY(125f)))
        send(MotionEvent.ACTION_DOWN, 1)
        for (i in 1..2) send(MotionEvent.ACTION_POINTER_DOWN or (i shl MotionEvent.ACTION_POINTER_INDEX_SHIFT), i+1)
        send(MotionEvent.ACTION_CANCEL, 3)
        waitForIdleSync()
        check(owners.isEmpty() && edges.take(2) == listOf("65+4", "83+4") &&
            edges.drop(2).sorted() == listOf("65-", "83-")) { "Chord: $edges, owners=$owners" }
        keys = keys.drop(1)
        send(MotionEvent.ACTION_DOWN, 1)
        send(MotionEvent.ACTION_UP, 1)
        check(edges.takeLast(2) == listOf("65+0", "65-")) { edges.toString() }
    }

    private fun checkLiveLayout(live: SessionActivity, peer: LoopbackStream) {
        fun overlay(view: View): ComposeView? {
            if (view is ComposeView) return view
            if (view is ViewGroup) for (i in 0 until view.childCount) {
                overlay(view.getChildAt(i))?.let { return it }
            }
            return null
        }
        fun dispatch(start: Long, action: Int, x: Float, y: Float) {
            val view = checkNotNull(overlay(live.window.decorView))
            val pointer = MotionEvent.PointerProperties().apply { id = 0; toolType = MotionEvent.TOOL_TYPE_FINGER }
            val pos = MotionEvent.PointerCoords().apply { this.x = x; this.y = y; pressure = 1f; size = 1f }
            val ev = MotionEvent.obtain(start, SystemClock.uptimeMillis(), action, 1, arrayOf(pointer),
                arrayOf(pos), 0, 0, 1f, 1f, 0, 0, InputDevice.SOURCE_TOUCHSCREEN, 0)
            try { view.dispatchTouchEvent(ev) } finally { ev.recycle() }
        }
        val profiles = VkProfiles(targetContext.getSharedPreferences("ogv_vk_profiles", 0))
        val bindings = GameBindings(targetContext.getSharedPreferences("ogv_game_layouts", 0))
        val tag = java.util.UUID.randomUUID().toString().replace("-", "")
        val name = tag.take(16)
        val touch = checkNotNull(VkStore.parseCode(TOUCH_LAYOUT))
        val manual = live.presentationSnapshot().vkKeys
        check(name !in profiles.read() && bindings.title(tag) == null && profiles.save(name, touch))
        fun awaitState(stage: String, test: () -> Boolean) {
            val until = SystemClock.elapsedRealtime() + 6000
            while (!test() && SystemClock.elapsedRealtime() < until) {
                peer.error?.let { throw it }
                SystemClock.sleep(100)
            }
            check(test()) { "$stage events=${peer.events}, input=${live.presentationSnapshot().inputOn}" }
        }
        fun awaitWindowFocus() {
            val until = SystemClock.elapsedRealtime() + 6000
            var focused = false
            do {
                peer.error?.let { throw it }
                runOnMainSync { focused = live.hasWindowFocus() }
                if (focused) return
                SystemClock.sleep(100)
            } while (SystemClock.elapsedRealtime() < until)
            error("Window focus timed out after 6 s. " +
                "Manually confirm the emulator's full-screen tutorial and rerun SessionSmoke.")
        }
        try {
            awaitWindowFocus()
            bindings.bind(tag, name)
            peer.game = tag
            repeat(3) {
                val page = live.presentationSnapshot().guidePage
                if (page >= 0) {
                    runOnMainSync {
                        val start = SystemClock.uptimeMillis()
                        dispatch(start, MotionEvent.ACTION_DOWN, 330f, 360f)
                        dispatch(start, MotionEvent.ACTION_UP, 330f, 360f)
                    }
                    awaitState("guide $page") { live.presentationSnapshot().guidePage != page }
                    waitForIdleSync()
                }
            }
            runOnMainSync { live.toggleInput() }
            awaitState("auto load") {
                val state = live.presentationSnapshot()
                state.gameKeys == touch && state.inputOn && state.pointerLocked && state.vkOn
            }
            awaitWindowFocus()
            // Idle does not imply Compose has laid out the new hit targets.
            val drawn = java.util.concurrent.CountDownLatch(1)
            var drawPosted = false
            runOnMainSync {
                val view = overlay(live.window.decorView) ?: return@runOnMainSync
                view.postOnAnimation { view.postOnAnimation { drawn.countDown() } }
                drawPosted = true
            }
            check(drawPosted) { "Missing session overlay" }
            check(drawn.await(3, java.util.concurrent.TimeUnit.SECONDS))
            waitForIdleSync()
            val downAt = SystemClock.uptimeMillis()
            fun touchEvent(action: Int, index: Int, dx: Float = 0f) = runOnMainSync {
                val view = checkNotNull(overlay(live.window.decorView))
                dispatch(downAt, action, view.width * touch[index].x + dx, view.height * touch[index].y)
            }
            touchEvent(MotionEvent.ACTION_DOWN, 1)
            touchEvent(MotionEvent.ACTION_MOVE, 1, 50f)
            touchEvent(MotionEvent.ACTION_UP, 1, 50f)
            touchEvent(MotionEvent.ACTION_DOWN, 2)
            awaitState("relative + held left") {
                peer.events.any { it[0] == 2 && it[1] in 49..51 } &&
                    peer.events.any { it.take(3) == listOf(3, 1, 1) }
            }
            peer.game = ""
            awaitState("restore + release") {
                live.presentationSnapshot().gameKeys == null && peer.events.any { it.take(3) == listOf(3, 1, 0) }
            }
            touchEvent(MotionEvent.ACTION_CANCEL, 2)
            check(live.presentationSnapshot().vkKeys == manual)
            val draft = "远程输入 🖥️"
            val sent = java.util.concurrent.atomic.AtomicBoolean()
            runOnMainSync {
                live.openPanel(com.opengv.controller.session.PANEL_KEYBOARD)
                live.sendDraft(draft) { sent.set(it) }
                live.sendKeyDown(10001, 13, 0)
                live.sendKeyUp(10001, 13)
                live.sendKeyDown(10002, 65, 4)
                live.sendKeyDown(10003, 66, 4)
                live.sendKeyUp(10002, 65)
                // Switching panels must release B, then the shared Shift.
                live.openPanel(com.opengv.controller.session.PANEL_NONE)
            }
            awaitState("Unicode and chords") {
                sent.get() && draft in peer.sequence && peer.sequence.size >= peer.sequence.indexOf(draft) + 9
            }
            val keys = peer.sequence.dropWhile { it != draft }.drop(1).take(8)
            check(keys.map { it.substringAfter(':') } == listOf(
                "13:1", "13:0", "16:1", "65:1", "66:1", "65:0", "66:0", "16:0"
            )) { "Unexpected keyboard sequence: $keys" }
        } finally {
            peer.game = ""
            bindings.forget(name)
            profiles.remove(name)
        }
    }

    override fun onStart() {
        val result = Bundle()
        // Finish the isolated AAR probe before starting any Activity, even on failure.
        val clipboardPassed = checkSessionClipboard(result)
        var home: Activity? = null
        var demo: SessionActivity? = null
        val outcome = runCatching {
            checkNotNull(mobileapi.Mobileapi.newLANClient()).close()
            check(windowsKey(KeyEvent.KEYCODE_W) == 0x57)
            check(windowsKey(KeyEvent.KEYCODE_CTRL_RIGHT) == 0x11)
            check(windowsKey(KeyEvent.KEYCODE_F12) == 0x7B)
            check(windowsKey(KeyEvent.KEYCODE_NUMPAD_1) == 0x61)
            check(windowsKey(KeyEvent.KEYCODE_VOLUME_UP) == null)
            check(windowsKey(KeyEvent.KEYCODE_BACK) == null)
            val rect = checkNotNull(TouchMapper.contentRect(1080, 2400, 1920, 1080))
            check(TouchMapper.toAbsolute(rect, 540f, 50f) == null)
            check(TouchMapper.toAbsolute(rect, 540f, 1200f) == (32768 to 32768))
            home = startActivitySync(Intent(targetContext, MainActivity::class.java)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
            check(!checkNotNull(home).isFinishing)
            checkSessionTopBar(checkNotNull(home))
            checkMapping(checkNotNull(home))
            val screen = startActivitySync(Intent(targetContext, SessionActivity::class.java)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                .putExtra(SessionActivity.EXTRA_SYNTHETIC, true)) as SessionActivity
            demo = screen
            val deadline = SystemClock.elapsedRealtime() + 20000
            var state = screen.presentationSnapshot()
            while ((state.presented < 3 || (state.sample?.presentedFps ?: 0) < 1) && SystemClock.elapsedRealtime() < deadline) {
                SystemClock.sleep(100)
                state = screen.presentationSnapshot()
            }
            check(state.demo && state.state == SessionState.STREAMING && !state.inputOn)
            check(state.presented >= 3 && state.videoW > 0 && state.videoH > 0) {
                "Presentation failed: frames=${state.frames}, presented=${state.presented}, ${state.detail}"
            }
            val first = checkNotNull(state.sample)
            val initialFrames = state.presented
            var windowBytes = first.totalBytes
            repeat(3) {
                while ((state.sample?.totalBytes ?: 0) <= windowBytes && SystemClock.elapsedRealtime() < deadline) {
                    SystemClock.sleep(100)
                    state = screen.presentationSnapshot()
                }
                val next = checkNotNull(state.sample)
                check(next.totalBytes > windowBytes && !state.inputOn) { "Stream did not advance" }
                windowBytes = next.totalBytes
            }
            check(state.presented > initialFrames)
            val sample = checkNotNull(state.sample)
            check(sample.receivedFps > 0 && sample.presentedFps > 0 && sample.localMs != null && sample.totalBytes > 0)
            check(sample.submittedFps > 0 && sample.decodedFps > 0)
            fun findSurface(view: View): SurfaceView? {
                if (view is SurfaceView) return view
                if (view is ViewGroup) for (i in 0 until view.childCount) {
                    findSurface(view.getChildAt(i))?.let { return it }
                }
                return null
            }
            lateinit var video: SurfaceView
            runOnMainSync {
                video = checkNotNull(findSurface(screen.window.decorView))
                video.visibility = View.INVISIBLE
            }
            val recoveryDeadline = SystemClock.elapsedRealtime() + 10000
            while (screen.presentationSnapshot().presented != 0L && SystemClock.elapsedRealtime() < recoveryDeadline) {
                SystemClock.sleep(50)
            }
            val hidden = screen.presentationSnapshot()
            check(hidden.presented == 0L && hidden.videoW == 0 && !hidden.inputOn)
            runOnMainSync { video.visibility = View.VISIBLE }
            while (screen.presentationSnapshot().presented < 3 && SystemClock.elapsedRealtime() < recoveryDeadline) {
                SystemClock.sleep(50)
            }
            val resumed = screen.presentationSnapshot()
            check(resumed.presented >= 3 && resumed.videoW == state.videoW && resumed.videoH == state.videoH && !resumed.inputOn)
            runOnMainSync { screen.finish() }
            val loopReport = LoopbackStream().use { peer ->
                val live = startActivitySync(Intent(targetContext, SessionActivity::class.java)
                    .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                    .putExtra(SessionActivity.EXTRA_TARGET, peer.address)
                    .putExtra(SessionActivity.EXTRA_PASSWORD, peer.code)) as SessionActivity
                demo = live
                val timeout = SystemClock.elapsedRealtime() + 15000
                var snapshot = live.presentationSnapshot()
                while (SystemClock.elapsedRealtime() < timeout && peer.error == null &&
                    (snapshot.presented < 10 || snapshot.hostRates == null || (snapshot.sample?.presentedFps ?: 0) < 1)) {
                    SystemClock.sleep(100)
                    snapshot = live.presentationSnapshot()
                }
                peer.error?.let { throw it }
                check(!snapshot.demo && !snapshot.inputOn && snapshot.presented >= 10 &&
                    snapshot.hostRates == "29.9 / 28.7 FPS" && (snapshot.sample?.presentedFps ?: 0) > 0) {
                    "Loopback: ${snapshot.state}, ${snapshot.detail}, ${snapshot.frames} frames, ${snapshot.hostRates}"
                }
                val before = snapshot.frames
                peer.reportRates = false
                val staleAt = SystemClock.elapsedRealtime() + 6500
                while (live.presentationSnapshot().hostRates != null && SystemClock.elapsedRealtime() < staleAt) {
                    SystemClock.sleep(100)
                }
                val expired = live.presentationSnapshot()
                check(expired.hostRates == null && expired.frames > before && !expired.inputOn)
                peer.skipNext = true
                peer.reportRates = true
                val recoveredBy = SystemClock.elapsedRealtime() + 8000
                do {
                    SystemClock.sleep(100)
                    snapshot = live.presentationSnapshot()
                    peer.error?.let { throw it }
                } while ((peer.skipNext || snapshot.hostRates == null || snapshot.presented < 8 ||
                    snapshot.frames < expired.frames + 12) && SystemClock.elapsedRealtime() < recoveredBy)
                check(!peer.skipNext && snapshot.hostRates == "29.9 / 28.7 FPS" &&
                    snapshot.presented >= 8 && snapshot.frames >= expired.frames + 12 &&
                    snapshot.presented < expired.presented && !snapshot.inputOn) {
                    "Recovery: before=${expired.presented}, after=${snapshot.presented}, state=${snapshot.state}"
                }
                checkLiveLayout(live, peer)
                "LAN loopback frames=${snapshot.frames}, post-loss shown=${snapshot.presented}, fixture=${snapshot.hostRates}"
            }
            val ended = checkNotNull(demo)
            val endDeadline = SystemClock.elapsedRealtime() + 5000
            while (ended.presentationSnapshot().state == SessionState.STREAMING && SystemClock.elapsedRealtime() < endDeadline) {
                SystemClock.sleep(100)
            }
            val closed = ended.presentationSnapshot()
            check(closed.state == SessionState.FAILED || closed.state == SessionState.CLOSED)
            check(closed.gameKeys == null && closed.gameTag.isEmpty())
            check(!closed.inputOn && closed.sample == null && closed.hostRates == null && closed.videoW == 0)
            result.putString("stream", "PASS: $loopReport, WASD + four-finger stick/look/L/R, game bindings, Surface recreation, native LAN init, first=$first, sustained=$sample, home, letterbox, ${state.videoW}x${state.videoH}, presented=${state.presented}, input off")
        }
        runOnMainSync { demo?.finish(); home?.finish() }
        outcome.exceptionOrNull()?.let { result.putString("stream", it.stackTraceToString()) }
        finish(if (outcome.isSuccess && clipboardPassed) Activity.RESULT_OK else Activity.RESULT_CANCELED, result)
    }
}
