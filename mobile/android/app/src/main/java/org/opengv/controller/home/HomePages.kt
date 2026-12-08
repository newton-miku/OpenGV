package org.opengv.controller.home

import android.text.InputType
import android.widget.LinearLayout

internal enum class Tab { DEVICES, PARTNER }

/** Screens contain no cached directory, clients or credentials; their callbacks are explicit UI actions. */
internal class HomePages(private val v: HomeViews) {
    private val text = InputType.TYPE_CLASS_TEXT
    private val secret = text or InputType.TYPE_TEXT_VARIATION_PASSWORD

    fun wait(title: String, detail: String, cancel: (() -> Unit)? = null) {
        val p = v.page("连接状态", title, detail)
        if (cancel != null) v.action(p, "取消并返回", run = cancel)
    }

    /** A LAN host needs an address and its own password: no account, directory or relay. */
    fun lan(note: String, address: String, submit: (String, String) -> Unit, back: () -> Unit) {
        val p = v.page("局域网", "直连这台电脑", "手机与电脑在同一网络时，输入电脑地址和被控端密码即可连接，不需要账户。")
        v.note(p, note)
        val c = v.card(p, "同一网络", "地址填 IP 与端口，例如 192.168.1.8:47000；只填 IP 时使用默认端口 47000。密码是被控端启动时设置的访问密码。")
        val host = v.field(c, "电脑地址", "例如 192.168.1.8:47000", text or InputType.TYPE_TEXT_VARIATION_URI, 255, address)
        val pass = v.field(c, "访问密码", "输入被控端的访问密码", secret, 63, secret = true)
        val go: () -> Unit = action@ {
            val endpoint = AccountPolicy.lanAddress(host.text.toString())
            if (endpoint == null) { v.error(host, "请输入电脑地址，例如 192.168.1.8:47000。"); return@action }
            val credential = pass.text.toString()
            if (!AccountPolicy.lanPassword(credential)) { v.error(pass, "请输入 1–63 个 UTF-8 字节的访问密码，不可含控制字符。"); return@action }
            pass.text.clear(); submit(endpoint, credential)
        }
        v.action(c, "连接这台电脑", true, run = go); v.done(pass, go)
        v.action(p, "返回账户登录", run = back)
    }

    fun login(origin: String, username: String, note: String, lan: () -> Unit, submit: (String, String, String) -> Unit): () -> Pair<String, String> {
        val p = v.page("账户", "登录 OpenGV", "登录后，管理你的设备，或向伙伴发起协助请求。")
        v.note(p, note)
        val c = v.card(p, "账户服务", "请核对服务地址；使用自建服务时可修改。密码不会保存在此手机。")
        val endpoint = v.field(c, "服务地址", "输入 HTTPS 地址", text or InputType.TYPE_TEXT_VARIATION_URI, 2048, origin)
        val user = v.field(c, "用户名", "你的 OpenGV 用户名", text, 64, username)
        val password = v.field(c, "账户密码", "输入密码", secret, 128, secret = true)
        val go: () -> Unit = action@ {
            val canonical = AccountPolicy.origin(endpoint.text.toString())
            if (canonical == null) { v.error(endpoint, "请填写完整 HTTPS 服务地址，不含用户名、密码、路径、参数或片段。"); return@action }
            val name = AccountPolicy.username(user.text.toString())
            if (name == null) { v.error(user, "用户名为 3–64 位字母、数字或 . _ - @。"); return@action }
            val credential = password.text.toString()
            if (!AccountPolicy.password(credential)) { v.error(password, "账户密码应为 8–128 个 UTF-8 字节。"); return@action }
            password.text.clear(); submit(canonical, name, credential)
        }
        v.action(c, "登录并查看设备", true, run = go); v.done(password, go)
        v.action(p, "不登录，直连局域网电脑", run = lan)
        // Rotation may keep a canonical origin + valid username, never partial URLs or credential fields.
        return { (AccountPolicy.origin(endpoint.text.toString()) ?: "") to (AccountPolicy.username(user.text.toString()) ?: "") }
    }

    fun saved(origin: String?, note: String, retry: () -> Unit, forget: () -> Unit) {
        val p = v.page("账户", "需要验证登录", "没有可用的设备目录，无法发起远程连接。")
        v.note(p, note)
        val c = v.card(p, "本机登录", "重试将向原服务重新验证；若要更换服务或账户，请先清除本机登录。")
        if (origin != null) v.tag(c, origin)
        v.action(c, "重新验证登录", true, run = retry); v.action(c, "清除本机登录", run = forget)
    }

    fun hub(account: AccountPage.Ready, tab: Tab, note: String, change: (Tab) -> Unit, refresh: () -> Unit,
            choose: (HomeDevice) -> Unit, partner: (String) -> Unit, signOut: () -> Unit) {
        val d = account.directory
        val title = if (tab == Tab.DEVICES) "我的设备" else "伙伴协助"
        val caption = if (tab == Tab.DEVICES) "选择在线设备并确认连接，从手机查看远程桌面。" else "输入伙伴的设备 ID，下一步选择授权方式。"
        val p = v.page("控制台", title, caption)
        v.note(p, note)
        v.action(p, if (tab == Tab.DEVICES) "前往伙伴协助" else "返回我的设备") {
            change(if (tab == Tab.DEVICES) Tab.PARTNER else Tab.DEVICES)
        }
        if (tab == Tab.PARTNER) partnerId(p, d, partner) else devices(p, d, refresh, choose)
        val accountCard = v.card(p, "当前账户", "用户名：${d.username}\n本机 ID：${d.deviceId}")
        v.paragraph(accountCard, "服务地址：${account.origin}")
        v.action(accountCard, "退出账户", run = signOut)
    }

    private fun devices(p: LinearLayout, d: HomeDirectory, refresh: () -> Unit, choose: (HomeDevice) -> Unit) {
        val others = d.devices.filter { it.id != d.deviceId }
        val list = v.card(p, "设备目录", "${d.devices.size} 台已登记  ·  ${others.count { it.online }} 台其他设备在线")
        v.action(list, "刷新设备状态", run = refresh)
        val sorted = others.sortedWith(compareByDescending<HomeDevice> { it.online }.thenBy { it.name }.thenBy { it.id }) + d.devices.filter { it.id == d.deviceId }
        sorted.forEach { item ->
            val self = item.id == d.deviceId
            val row = v.card(p, item.name, "设备 ID：${item.id}")
            v.tag(row, when { self -> "本机 · 不可连接自己"; item.online -> "在线"; else -> "离线" })
            if (!self && item.online) v.action(row, "连接此设备", true, "连接 ${item.name}，设备 ID ${item.id}") { choose(item) }
        }
    }

    private fun partnerId(p: LinearLayout, d: HomeDirectory, next: (String) -> Unit) {
        val c = v.card(p, "1 / 2  ·  确认伙伴 ID", "请通过可信渠道向伙伴获取九位设备 ID。此步骤不会发起网络邀请。")
        val id = v.field(c, "伙伴设备 ID", "九位数字", InputType.TYPE_CLASS_NUMBER, 9)
        val go: () -> Unit = step@ {
            val target = id.text.toString()
            if (!AccountPolicy.deviceId(target) || target == d.deviceId) { v.error(id, "请输入有效的九位设备 ID，且不能是本机。"); return@step }
            next(target)
        }
        v.action(c, "下一步：选择授权方式", true, run = go); v.done(id, go)
    }

    fun directoryConfirm(device: HomeDevice, connect: () -> Unit, back: () -> Unit) {
        val p = v.page("我的设备", "确认连接", "请核对设备信息。当前只会发起桌面连接，远程输入需要在会话内单独开启。")
        val c = v.card(p, device.name, "设备 ID：${device.id}")
        v.tag(c, "目录中的在线设备"); v.action(c, "开始连接", true, run = connect); v.action(p, "返回设备列表", run = back)
    }

    fun partnerConfirm(target: String, method: Method, select: (Method) -> Unit, request: (Method, String) -> Unit, back: () -> Unit) {
        val p = v.page("伙伴协助", "选择授权方式", "2 / 2  ·  目标设备 $target")
        val c = v.card(p, if (method == Method.PASSWORD) "使用设备密码" else "请求伙伴同意",
            if (method == Method.PASSWORD) "仅使用设备所有者提供的设备密码；它不同于你的账户密码，不会保存在手机上。"
            else "伙伴须在目标设备确认本次协助。发送请求前，请核对上方设备 ID。")
        if (method == Method.PASSWORD) {
            val pass = v.field(c, "设备密码", "输入设备所有者提供的密码", secret, 128, secret = true)
            val send: () -> Unit = submit@ {
                val entered = pass.text.toString()
                if (!AccountPolicy.partnerPassword(entered)) { v.error(pass, "请输入 1–128 个 UTF-8 字节的设备密码，不可含控制字符。"); return@submit }
                pass.text.clear(); request(Method.PASSWORD, entered)
            }
            v.action(c, "验证密码并连接", true, run = send); v.done(pass, send)
            v.action(c, "改为请求伙伴同意") { select(Method.CONSENT) }
        } else {
            v.action(c, "发送协助请求", true) { request(Method.CONSENT, "") }
            v.action(c, "改用设备密码") { select(Method.PASSWORD) }
        }
        v.action(p, "返回并重新输入 ID", run = back)
    }
}
