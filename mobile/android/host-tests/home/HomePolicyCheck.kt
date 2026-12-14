package org.opengv.controller.home

import java.util.Base64
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import javax.crypto.KeyGenerator

/** Offline JVM checks of the production policy/envelope/lease, not AndroidKeyStore, UI, a live account, or a target. */
private var checks = 0
private fun expect(ok: Boolean, name: String) { check(ok) { name }; checks++ }
private fun rejects(name: String, f: () -> Unit) { expect(runCatching(f).isFailure, name) }

private fun originsAndIds() {
    val yes = mapOf(" HTTPS://Accounts.Example.Test:443/ " to "https://accounts.example.test",
        "https://accounts.example.test:9443" to "https://accounts.example.test:9443",
        "https://[::1]:8443/" to "https://[::1]:8443", "https://127.0.0.1:8443" to "https://127.0.0.1:8443")
    yes.forEach { (raw, want) -> expect(AccountPolicy.origin(raw) == want && AccountPolicy.origin(want) == want, "canonical origin") }
    expect(AccountPolicy.loginOrigin(null, null).isEmpty(), "no server without build configuration")
    expect(AccountPolicy.loginOrigin(null, null, "https://configured.test/") == "https://configured.test", "fresh login suggests the configured server")
    expect(AccountPolicy.loginOrigin(null, "https://previous.test", "https://configured.test") == "https://previous.test", "saved server wins")
    expect(AccountPolicy.loginOrigin("https://custom.test/", "https://previous.test") == "https://custom.test", "explicit draft wins")
    expect(AccountPolicy.loginOrigin("", "https://previous.test:443/") == "https://previous.test", "preserve a previous custom origin")
    expect(AccountPolicy.loginOrigin("http://invalid.test", "bad").isEmpty(), "invalid suggestions are not displayed as a service")
    val no = listOf("", "http://localhost", "accounts.example.test", "https:///", "https://user@accounts.example.test",
        "https://user:pass@accounts.example.test", "https://accounts.example.test/path", "https://accounts.example.test?",
        "https://accounts.example.test#", "https://accounts.example.test/?x", "https://accounts.example.test./",
        "https://accounts.example.test:0", "https://accounts.example.test:65536", "https://accounts.example.test:",
        "https://example.test:0443", "https://u%40a.test", "https://a.test/%2f", "https://a.test\\evil", "https://a.test\nb.test",
        "https://[::1%25scope]", "https://名称.test")
    no.forEach { expect(AccountPolicy.origin(it) == null, "reject non-origin") }
    expect(AccountPolicy.username("  A.B-1_2@X  ") == "a.b-1_2@x", "username normalization")
    listOf("ab", "a b", "a".repeat(65), "名称名").forEach { expect(AccountPolicy.username(it) == null, "invalid username") }
    expect(AccountPolicy.deviceId("123456789"), "valid device")
    listOf("023456789", "12345678", "1234567890", " 123456789", "１２３４５６７８９").forEach { expect(!AccountPolicy.deviceId(it), "invalid ID") }
    expect(AccountPolicy.deviceName("  Pixel\u0000  ") == "Pixel", "strip device controls")
    expect(AccountPolicy.deviceName("x".repeat(129)) == "Android 手机", "device fallback bound")
    expect(AccountPolicy.password("密码a1") && AccountPolicy.password("😀".repeat(32)), "legacy UTF8 byte bounds")
    expect(!AccountPolicy.password("1234567") && !AccountPolicy.password("😀".repeat(33)), "reject wrong length")
    expect(!AccountPolicy.password("\uD800abcdefgh") && !AccountPolicy.partnerPassword("\uDC00"), "reject malformed UTF16")
    expect(AccountPolicy.partnerPassword("a") && AccountPolicy.partnerPassword("😀".repeat(32)) && !AccountPolicy.partnerPassword("😀".repeat(32) + "a") && !AccountPolicy.partnerPassword(""), "partner UTF8 1..128 byte bounds")
    for (c in listOf('\u0000', '\n', '\u007f', '\u0085', '\u009f')) {
        expect(!AccountPolicy.partnerPassword("1234567$c"), "partner controls rejected")
        expect(AccountPolicy.password("1234567$c"), "legacy account password rule unchanged")
    }
    expect(AccountPolicy.message(AccountPolicy.BLOCKED) == AccountPolicy.BLOCKED && AccountPolicy.message(AccountPolicy.EXPIRED) == AccountPolicy.EXPIRED, "exact safe auth errors")
    expect(AccountPolicy.message("Bearer TEST-NOT-A-TOKEN\n${AccountPolicy.EXPIRED}") == AccountPolicy.SERVICE, "arbitrary details redacted")
    expect(AccountPolicy.exit("等待对端超时") == "等待对端超时" && AccountPolicy.exit("https://example.test?private") == "连接未能建立", "safe session exit")
}

private fun encryption() {
    val origin = "https://one.example.test"; val other = "https://two.example.test"
    val keyGen = KeyGenerator.getInstance("AES").apply { init(256) }
    val key = keyGen.generateKey(); val otherKey = keyGen.generateKey()
    val values = (1..12).map { AccountPolicy.freshSecret() }
    expect(values.distinct().size == values.size && values.all(AccountPolicy::validSecret), "strict random 32-byte installation syntax")
    val value = values.first(); expect(!AccountPolicy.validSecret(value + "=") && !AccountPolicy.validSecret("A".repeat(42) + "B"), "noncanonical encoded token")
    val type = AccountCipher.Use.BEARER; val box = AccountCipher.seal(key, origin, type, value)
    expect(box != value && !box.contains(value) && AccountCipher.open(key, origin, type, box) == value, "protected token round trip")
    expect(AccountCipher.seal(key, origin, type, value) != box, "independent GCM IV")
    rejects("different service origin") { AccountCipher.open(key, other, type, box) }
    rejects("role mixup") { AccountCipher.open(key, origin, AccountCipher.Use.INSTALLATION, box) }
    rejects("other Keystore key") { AccountCipher.open(otherKey, origin, type, box) }
    rejects("truncated box") { AccountCipher.open(key, origin, type, box.dropLast(1)) }
    rejects("bad box encoding") { AccountCipher.open(key, origin, type, box + "=") }
    rejects("unnormalized origin") { AccountCipher.open(key, origin + "/", type, box) }
    for (index in listOf(0, 12, 70)) {
        val bytes = Base64.getUrlDecoder().decode(box); bytes[index] = (bytes[index].toInt() xor 1).toByte()
        rejects("modified IV/ciphertext/tag") { AccountCipher.open(key, origin, type, Base64.getUrlEncoder().withoutPadding().encodeToString(bytes)) }
    }
    val installBox = AccountCipher.seal(key, origin, AccountCipher.Use.INSTALLATION, value)
    expect(AccountCipher.open(key, origin, AccountCipher.Use.INSTALLATION, installBox) == value, "stable installation round trip")
}

private fun confirmationAndLifecycle() {
    val mine = "123456789"; val peer = "987654321"
    val c = DesktopChoice()
    expect(c.choose(1, mine, mine, Method.CONSENT, true) == null && c.choose(1, mine, "1234", Method.PASSWORD, true) == null, "no self/invalid partner")
    expect(c.choose(1, mine, peer, Method.DIRECTORY, false) == null, "offline cannot be selected")
    val online = c.choose(1, mine, peer, Method.DIRECTORY, true)!!
    expect(!c.accept(online, 1, mine, "", false), "no stale online authorization")
    val dir = c.choose(1, mine, peer, Method.DIRECTORY, true)!!
    expect(c.accept(dir, 1, mine, "", true) && !c.accept(dir, 1, mine, "", true), "directory confirm one shot")
    val old = c.choose(1, mine, peer, Method.CONSENT, false)!!; val pwd = c.choose(1, mine, peer, Method.PASSWORD, false)!!
    expect(!c.isShown(old) && c.isShown(pwd) && !c.accept(old, 1, mine, "", false), "method change invalidates old consent")
    expect(!c.accept(pwd, 1, mine, "", false), "password required")
    val okp = c.choose(1, mine, peer, Method.PASSWORD, false)!!
    expect(c.accept(okp, 1, mine, "authorized-test-input", false), "explicit peer password")
    val wrong = c.choose(1, mine, peer, Method.CONSENT, false)!!
    expect(!c.accept(wrong, 1, mine, "unexpected", false), "consent never carries secret")
    val ok = c.choose(1, mine, peer, Method.CONSENT, false)!!
    expect(c.accept(ok, 1, mine, "", false), "explicit consent")
    val replace = c.choose(2, mine, peer, Method.CONSENT, false)!!
    expect(!c.accept(replace, 3, mine, "", false), "stale foreground cannot confirm")
    val changed = c.choose(3, mine, peer, Method.CONSENT, false)!!
    expect(!c.accept(changed, 3, "111111111", "", false), "identity change invalidates confirmation")
    val pause = c.choose(4, mine, peer, Method.CONSENT, false)!!; c.clear()
    expect(!c.accept(pause, 4, mine, "", false), "pause/back cannot reconnect")
    val lease = ForegroundLease<Any>(); val item = Any(); val a = lease.resume()
    rejects("double resume") { lease.resume() }
    expect(lease.bind(a, item) && !lease.bind(a, Any()) && lease.get(a) === item, "one client per generation")
    val entered = CountDownLatch(1); val release = CountDownLatch(1); val pool = Executors.newSingleThreadExecutor()
    try {
        val stale = pool.submit<Boolean> { entered.countDown(); check(release.await(5, TimeUnit.SECONDS)); lease.bind(a, Any()) }
        check(entered.await(5, TimeUnit.SECONDS)); expect(lease.pause() === item && !lease.current(a), "pause unbinds current")
        val next = lease.resume(); release.countDown()
        expect(!stale.get(5, TimeUnit.SECONDS) && lease.get(a) == null && lease.detach(a) == null, "delayed native result cannot repopulate")
        var writes = 0; expect(!lease.commitCurrent(a) { writes++ } && writes == 0, "stale token cannot be persisted")
        expect(lease.bind(next, item) && lease.commitCurrent(next) { writes++ } && writes == 1, "fresh token can commit")
        expect(lease.detach(next) === item && lease.get(next) == null && !lease.commitCurrent(next) { writes++ }, "logout detaches first")
        expect(lease.pause() == null && lease.pause() == null, "idempotent detached pause")
    } finally { release.countDown(); pool.shutdownNow() }
}

private fun teardownWhileAccountBusy() {
    val account = Executors.newSingleThreadExecutor(); val cleanup = Executors.newSingleThreadExecutor()
    val busy = CountDownLatch(1); val unblockAccount = CountDownLatch(1)
    val closing = CountDownLatch(1); val unblockClose = CountDownLatch(1)
    val closed = java.util.concurrent.LinkedBlockingQueue<Any>()
    val disconnected = java.util.concurrent.LinkedBlockingQueue<Pair<Any, Long>>()
    val caller = Thread.currentThread(); val lease = ForegroundLease<Any>(); val retired = Any(); val next = Any()
    val teardown = NativeTeardown<Any>(cleanup, { item ->
        check(Thread.currentThread() !== caller); closing.countDown()
        check(unblockClose.await(5, TimeUnit.SECONDS)); closed.add(item)
    }, { item, attempt ->
        check(Thread.currentThread() !== caller); disconnected.add(item to attempt)
    })
    try {
        val auth = account.submit { busy.countDown(); check(unblockAccount.await(5, TimeUnit.SECONDS)) }
        check(busy.await(5, TimeUnit.SECONDS))
        val first = lease.resume(); check(lease.bind(first, retired))
        teardown.pause(lease)
        expect(!lease.current(first) && lease.get(first) == null, "pause detaches before native close completes")
        expect(closing.await(5, TimeUnit.SECONDS) && !auth.isDone, "native cleanup runs independently of blocked account operation")
        val fresh = lease.resume(); expect(lease.bind(fresh, next), "new foreground while old client is closing")
        teardown.disconnect(retired, 73L); unblockClose.countDown()
        expect(closed.poll(5, TimeUnit.SECONDS) === retired, "only the detached native client is closed")
        val done = disconnected.poll(5, TimeUnit.SECONDS)
        expect(done?.first === retired && done.second == 73L, "delayed disconnect uses captured client and attempt")
        expect(lease.get(fresh) === next && !auth.isDone, "replacement stays live while original account operation is blocked")
    } finally {
        unblockClose.countDown(); unblockAccount.countDown(); cleanup.shutdownNow(); account.shutdownNow()
    }
}

fun main() {
    originsAndIds(); encryption(); confirmationAndLifecycle(); teardownWhileAccountBusy()
    println("PASS: $checks host-only checks: canonical origin, credential policy, AES-GCM/AAD, one-shot confirmation, stale foreground delivery and independent native teardown. No Android/device or live-service claim.")
}
