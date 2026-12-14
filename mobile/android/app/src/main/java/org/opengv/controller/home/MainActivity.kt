package org.opengv.controller.home

import android.app.Activity
import android.app.AlertDialog
import android.os.Build
import android.os.Bundle
import android.view.WindowManager
import mobileapi.Client
import org.opengv.controller.BuildConfig
import org.opengv.controller.session.ReconnectRequest
import org.opengv.controller.session.SessionScreen

/** One foreground viewer. No intent, saved-instance value, refresh or lifecycle callback can start a desktop attempt. */
private const val ScreenshotOptOut = "org.opengv.controller.screenshots"

class MainActivity : Activity() {
    private enum class Place { WAIT, LOGIN, LOCKED, HUB, DIRECTORY, PARTNER, LAN, SESSION }
    private lateinit var lane: AccountLane
    private lateinit var views: HomeViews
    private lateinit var pages: HomePages
    private var ticket = 0L
    private var foreground = false
    private var place = Place.WAIT
    private var tab = Tab.DEVICES
    private var ready: AccountPage.Ready? = null
    private val choices = DesktopChoice()
    private var session: SessionScreen? = null
    private var confirm: AlertDialog? = null
    private var unregisterBack: (() -> Unit)? = null
    private var originDraft = ""
    private var nameDraft = ""
    private var readDraft: (() -> Pair<String, String>)? = null
    private var notice = ""
    // A LAN page is not an account state: it survives recreation without a login.
    private var lanPage = false
    private var lanDraft = ""

    override fun onCreate(state: Bundle?) {
        super.onCreate(state)
        // Remote pixels are exactly what a screenshot must not capture, so the
        // window is secure by default. The verification build opts out through a
        // manifest meta-data flag to photograph the real device flow; a shipped
        // manifest must never set it.
        // The loaded ApplicationInfo carries no meta-data; the package manager
        // must be asked for it explicitly.
        val shots = @Suppress("DEPRECATION") try {
            packageManager.getApplicationInfo(packageName, android.content.pm.PackageManager.GET_META_DATA)
                .metaData?.getBoolean(ScreenshotOptOut, false) == true
        } catch (e: Exception) {
            false
        }
        if (!shots) {
            window.addFlags(WindowManager.LayoutParams.FLAG_SECURE)
        }
        lane = AccountLane(applicationContext); views = HomeViews(this); pages = HomePages(views)
        originDraft = state?.getString("origin")?.let(AccountPolicy::origin).orEmpty()
        nameDraft = state?.getString("username")?.let(AccountPolicy::username).orEmpty()
        tab = if (state?.getBoolean("partnerTab") == true) Tab.PARTNER else Tab.DEVICES
        lanPage = state?.getBoolean("lanPage") == true
        lanDraft = state?.getString("lanAddress")?.let(AccountPolicy::lanAddress).orEmpty()
        if (state?.getBoolean("leftDesktop") == true) notice = pausedDesktop
    }
    override fun onResume() {
        super.onResume(); ticket = lane.resume(); foreground = true
        if (Build.VERSION.SDK_INT >= 33) unregisterBack = Back33.register(this, ::back)
        load()
    }
    private fun rememberDraft() {
        readDraft?.invoke()?.let { (origin, user) -> originDraft = origin; nameDraft = user }
    }
    override fun onSaveInstanceState(out: Bundle) {
        rememberDraft()
        super.onSaveInstanceState(out)
        out.putString("origin", originDraft); out.putString("username", nameDraft)
        out.putBoolean("partnerTab", tab == Tab.PARTNER)
        out.putBoolean("leftDesktop", session != null || notice == pausedDesktop)
        out.putBoolean("lanPage", lanPage); out.putString("lanAddress", lanDraft)
    }
    override fun onPause() {
        foreground = false; choices.clear(); rememberDraft(); readDraft = null
        confirm?.dismiss(); confirm = null; unregisterBack?.invoke(); unregisterBack = null
        if (session != null) notice = pausedDesktop
        try { stopDesktop() } finally { lane.pause(); ready = null }
        place = Place.WAIT; pages.wait("已暂停", "回到应用后重新验证账户。不会自动连接任何桌面。")
        super.onPause()
    }
    private fun stopDesktop() {
        val old = session; session = null
        try { old?.stop() } catch (_: Exception) { /* The client also cancels attempts on pause/close. */ }
    }
    private fun load() {
        if (!foreground) return
        ready = null; readDraft = null; place = Place.WAIT
        pages.wait("正在验证登录", "正在检查本机登录状态与账户服务。")
        lane.load(ticket, ::applyPage)
    }
    private fun applyPage(page: AccountPage) {
        if (!foreground) return
        readDraft = null; ready = null
        when (page) {
            is AccountPage.Ready -> { ready = page; originDraft = page.origin; nameDraft = ""; lanPage = false; hub() }
            is AccountPage.Saved -> {
                place = Place.LOCKED; nameDraft = ""
                pages.saved(page.origin, page.note, { if (can(Place.LOCKED)) load() }, { confirmLogout(page.origin) })
            }
            is AccountPage.Login -> {
                if (lanPage) { lan(page.note); return }
                place = Place.LOGIN; notice = ""
                readDraft = pages.login(AccountPolicy.loginOrigin(originDraft, page.origin, BuildConfig.ACCOUNT_ORIGIN), nameDraft, page.note,
                    { if (can(Place.LOGIN)) lan("") }) { origin, user, passwd ->
                    if (can(Place.LOGIN)) {
                        originDraft = origin; nameDraft = user; readDraft = null; place = Place.WAIT
                        pages.wait("正在登录", "正在通过你确认的 HTTPS 服务验证账户。")
                        lane.login(ticket, origin, user, passwd, AccountPolicy.deviceName(Build.MODEL.orEmpty()), ::applyPage)
                    }
                }
            }
        }
    }
    private fun can(want: Place) = foreground && !isFinishing && !isDestroyed && place == want
    private fun hub() {
        val account = ready ?: return; if (!foreground) return
        choices.clear(); val note = notice; notice = ""; place = Place.HUB
        pages.hub(account, tab, note, { next -> if (can(Place.HUB)) { tab = next; hub() } },
            { if (can(Place.HUB)) refresh() }, { device -> if (can(Place.HUB)) confirmDevice(device) },
            { id -> if (can(Place.HUB)) partner(id, Method.CONSENT) }, { confirmLogout(account.origin) })
    }
    /** LAN entry: independent of the account page, so it is reachable without a login. */
    private fun lan(note: String) {
        if (!foreground) return
        lanPage = true; place = Place.LAN
        pages.lan(note, lanDraft, { address, password -> if (can(Place.LAN)) connectLan(address, password) },
            { if (can(Place.LAN)) { lanPage = false; lanDraft = ""; load() } })
    }

    private fun connectLan(address: String, password: String) {
        if (!foreground || session != null || !can(Place.LAN)) return
        lanDraft = address; lanPage = true; place = Place.WAIT
        pages.wait("正在连接电脑", "目标地址：$address")
        lane.connectLAN(ticket, address, password, AccountPolicy.deviceName(Build.MODEL.orEmpty()), ::applyLan)
    }

    /** A failed attempt returns to the form with the reason; it never leaves a blank screen. */
    private fun applyLan(attempt: Long, note: String?) {
        if (!foreground) return
        val client = lane.client(ticket)
        if (attempt <= 0L || client == null) {
            lan(note ?: "未能连接这台电脑，请检查地址与密码后重试。")
            return
        }
        openSession(client, attempt)
    }

    private fun refresh() {
        val account = ready ?: return; ready = null; place = Place.WAIT
        pages.wait("正在更新目录", "只查看当前账户的设备状态，不会自动连接。")
        lane.refresh(ticket, account.origin, account.directory, ::applyPage)
    }
    private fun confirmDevice(device: HomeDevice) {
        val me = ready?.directory ?: return
        if (!device.online || device.id == me.deviceId || me.devices.none { it === device }) return
        val prompt = choices.choose(ticket, me.deviceId, device.id, Method.DIRECTORY, true) ?: return
        place = Place.DIRECTORY
        pages.directoryConfirm(device, { if (can(Place.DIRECTORY)) startDesktop(prompt, "") },
            { if (can(Place.DIRECTORY) && choices.isShown(prompt)) hub() })
    }
    private fun partner(target: String, method: Method) {
        val self = ready?.directory?.deviceId ?: return
        if (method == Method.DIRECTORY) return
        val prompt = choices.choose(ticket, self, target, method, false) ?: return
        place = Place.PARTNER
        pages.partnerConfirm(target, method, { next -> if (can(Place.PARTNER) && choices.isShown(prompt)) partner(target, next) },
            { chosen, secret -> if (can(Place.PARTNER) && chosen == method) startDesktop(prompt, secret) },
            { if (can(Place.PARTNER) && choices.isShown(prompt)) hub() })
    }
    private fun startDesktop(prompt: DesktopChoice.Prompt, credential: String) {
        val user = ready?.directory ?: return
        val target = prompt.target; val method = prompt.method
        if (!foreground || session != null || !can(if (method == Method.DIRECTORY) Place.DIRECTORY else Place.PARTNER)) return
        if (!choices.accept(prompt, ticket, user.deviceId, credential, user.devices.any { it.id == target && it.online })) return
        val client = lane.client(ticket) ?: run { load(); return }
        place = Place.WAIT; pages.wait("正在准备连接", "目标设备：$target")
        // The binding validates the local request and starts its cancellable Go worker; it never waits for the network here.
        val attempt = try { client.connect(target, method.wire, credential) } catch (e: Exception) {
            notice = AccountPolicy.message(e.message, "未能发起桌面连接，请检查目标设备并重试。"); refresh(); return
        }
        if (attempt <= 0L) { notice = "未能发起桌面连接。"; refresh(); return }
        openSession(client, attempt)
    }

    /** One live attempt: the exit callback leaves, and the reconnect callback only forwards a user-requested retry. */
    private fun openSession(client: Client, attempt: Long) {
        val born = ticket
        lateinit var screen: SessionScreen
        try {
            screen = SessionScreen(this, client, attempt, { reason ->
                if (foreground && ticket == born && session === screen) {
                    session = null
                    if (ready != null) { notice = AccountPolicy.exit(reason); refresh() } else {
                        lanDraft = lanDraft.ifEmpty { "" }
                        lan(AccountPolicy.exit(reason))
                    }
                }
            }, { request ->
                // 只有原因卡片上的按钮会走到这里；页面刷新、生命周期和重试计时器都不会。
                if (foreground && ticket == born && session === screen) reconnect(request)
            })
            session = screen; place = Place.SESSION; screen.start()
        } catch (_: Exception) {
            stopDesktop(); lane.disconnect(client, attempt)
            notice = "桌面画面不可用"; if (foreground && ready != null) refresh()
        }
    }

    /** 用户点按后的又一次尝试：重新走一遍授权与握手，只沿用目标设备与授权方式。 */
    private fun reconnect(request: ReconnectRequest) {
        if (!foreground || isFinishing || isDestroyed) return
        stopDesktop() // 旧会话已经拆完，这里只清引用：新尝试必须从「没有会话」开始。
        val user = ready?.directory ?: run { load(); return }
        val method = Method.entries.firstOrNull { it.wire == request.method }
        if (method == null) { notice = "无法重新连接：授权方式未知。"; refresh(); return }
        val target = request.target
        if (target.length != 9 || target[0] == '0' || target.any { !it.isDigit() } || target == user.deviceId) {
            notice = "无法重新连接：目标设备无效。"; refresh(); return
        }
        if (method == Method.DIRECTORY && user.devices.none { it.id == target && it.online }) {
            notice = "设备当前不可用，请刷新设备列表后重试。"; refresh(); return
        }
        val client = lane.client(ticket) ?: run { load(); return }
        place = Place.WAIT
        pages.wait("正在重新连接", "目标设备：$target。本次会重新发起授权。")
        val attempt = try { client.connect(target, method.wire, request.credential) } catch (e: Exception) {
            notice = AccountPolicy.message(e.message, "未能发起桌面连接，请检查目标设备并重试。"); refresh(); return
        }
        if (attempt <= 0L) { notice = "未能发起桌面连接。"; refresh(); return }
        openSession(client, attempt)
    }
    private fun confirmLogout(origin: String?) {
        if (!foreground || place !in setOf(Place.HUB, Place.LOCKED) || confirm != null) return
        val current = ticket
        val dlg = AlertDialog.Builder(this).setTitle("退出此账户？").setMessage("将清除本机保存的登录，并尝试通知账户服务注销。此操作不会删除设备身份。")
            .setNegativeButton("取消", null).setPositiveButton("退出登录") { _, _ ->
                if (foreground && ticket == current) {
                    ready = null; readDraft = null; nameDraft = ""; tab = Tab.DEVICES; notice = ""; place = Place.WAIT
                    pages.wait("正在退出", "正在清除本机登录，并确认服务器注销状态。")
                    lane.logout(ticket, origin, ::applyPage)
                }
            }.create()
        confirm = dlg; dlg.setOnDismissListener { if (confirm === dlg) confirm = null }; dlg.show()
    }
    @Deprecated("Pre-API 33 back dispatch") override fun onBackPressed() { back() }
    private fun back() {
        if (!foreground) return
        when (place) {
            // 会话里的浮层先收（悬浮菜单样式），收完才轮到结束连接。
            Place.SESSION -> if (session?.back() != true) { stopDesktop(); notice = "连接已结束"; refresh() }
            Place.DIRECTORY, Place.PARTNER -> hub()
            Place.HUB -> if (tab == Tab.PARTNER) { tab = Tab.DEVICES; hub() } else finish()
            else -> finish()
        }
    }
    private object Back33 {
        fun register(activity: Activity, callback: () -> Unit): () -> Unit {
            val handler = android.window.OnBackInvokedCallback { callback() }
            val dispatcher = activity.onBackInvokedDispatcher
            dispatcher.registerOnBackInvokedCallback(android.window.OnBackInvokedDispatcher.PRIORITY_DEFAULT, handler)
            return { dispatcher.unregisterOnBackInvokedCallback(handler) }
        }
    }
    companion object { private const val pausedDesktop = "已离开远程桌面；需要重新选择设备才能连接。" }
}
