package com.opengv.controller

import android.view.KeyEvent
import android.view.MotionEvent
import android.view.InputDevice
import androidx.compose.ui.platform.ComposeView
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
import com.opengv.controller.session.SessionState
import com.opengv.controller.session.TouchMapper

/** Offline smoke runner: no account, host, network target or test framework needed. */
class SessionSmoke : Instrumentation() {
    override fun onCreate(arguments: Bundle?) {
        super.onCreate(arguments)
        start()
    }

    private fun checkMapping(home: Activity) {
        val game = checkNotNull(VkStore.parseCode(GAME_LAYOUT))
        check(game.size == 10 && VkStore.parseCode(VkStore.exportCode(game)) == game)
        check(VkStore.parseCode(OFFICE_LAYOUT)?.size == 6)
        check(VkStore.parseCode("$GAME_LAYOUT,bad") == null)
        check(VkStore.parseCode("OGVK1:X.88.0.NaN.500") == null)
        val prefs = targetContext.getSharedPreferences("test_vk_profiles", 0)
        prefs.edit().clear().apply()
        try {
            val profiles = VkProfiles(prefs)
            check(!profiles.save("", game) && !profiles.save("空", emptyList()))
            repeat(12) { check(profiles.save("游戏$it", game)) }
            check(!profiles.save("满", game))
            check(profiles.save("游戏0", checkNotNull(VkStore.parseCode(OFFICE_LAYOUT))))
            check(VkProfiles(prefs).read()["游戏0"] == OFFICE_LAYOUT)
            profiles.remove("游戏0")
            check(profiles.save("新增", game) && profiles.read().size == 12)
        } finally {
            prefs.edit().clear().apply()
        }
        val edges = mutableListOf<String>()
        lateinit var view: ComposeView
        val keys = listOf(game[0].copy(x = .25f, y = .5f), game[3].copy(x = .75f, y = .5f))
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
    }

    override fun onStart() {
        val result = Bundle()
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
                "LAN loopback frames=${snapshot.frames}, post-loss shown=${snapshot.presented}, fixture=${snapshot.hostRates}"
            }
            val ended = checkNotNull(demo)
            val endDeadline = SystemClock.elapsedRealtime() + 5000
            while (ended.presentationSnapshot().state == SessionState.STREAMING && SystemClock.elapsedRealtime() < endDeadline) {
                SystemClock.sleep(100)
            }
            val closed = ended.presentationSnapshot()
            check(closed.state == SessionState.FAILED || closed.state == SessionState.CLOSED)
            check(!closed.inputOn && closed.sample == null && closed.hostRates == null && closed.videoW == 0)
            result.putString("stream", "PASS: $loopReport, WASD multitouch, Surface recreation, native LAN init, first=$first, sustained=$sample, home, letterbox, ${state.videoW}x${state.videoH}, presented=${state.presented}, input off")
        }
        runOnMainSync { demo?.finish(); home?.finish() }
        outcome.exceptionOrNull()?.let { result.putString("stream", it.stackTraceToString()) }
        finish(if (outcome.isSuccess) Activity.RESULT_OK else Activity.RESULT_CANCELED, result)
    }
}
