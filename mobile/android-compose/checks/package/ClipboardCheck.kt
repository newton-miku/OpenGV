package com.opengv.desktop.bridge

/** Standalone JVM check with ClipboardSync.kt. No Android, native binding or real clipboard. */
fun main() {
    val denied = ClipboardStatus(false, false, 8192, epoch = 7)
    val off = ClipboardStatus(true, false, 8192, epoch = 7)
    val wan = ClipboardStatus(true, true, 8192, epoch = 7, grant = 1)
    val lan = ClipboardStatus(true, true, 1_048_576, epoch = 7, grant = 1)
    check(!ClipboardStatus().available)
    check(!ClipboardStatus(enabled = true, limit = 8192).available)
    check(!ClipboardStatus(available = true, limit = 8192).available)
    check(!ClipboardStatus(true, true).available)
    check(!ClipboardStatus(true, true, Int.MAX_VALUE, epoch = 7, grant = 1).available)
    check(!ClipboardStatus(true, true, 8192, epoch = 7).available)
    check(!ClipboardStatus(true, true, 8192, grant = 1).available)
    check(!denied.available && !denied.accepts("x"))
    check(off.available && !off.accepts("x"))
    check(!wan.accepts("") && !wan.accepts("\uD800") && !wan.accepts("a\u0000b"))
    val exact = "中".repeat(2730) + "ab"
    check(wan.accepts(exact) && !wan.accepts(exact + "a"))
    val emoji = "😀".repeat(262_144)
    check(lan.accepts(emoji) && !lan.accepts(emoji + "a"))

    check(!ClipboardRequest(0).canEnable(true, off))
    val start = ClipboardRequest(7)
    check(!start.canEnable(false, off) && !start.canEnable(true, denied))
    check(!start.canEnable(true, wan)) // An old enabled status is not a new grant.
    check(start.canEnable(true, off))
    check(!start.newCopy(99, 99) && !start.offer("before confirmation"))
    check(!ClipboardRequest(7).confirm(false, wan, 100))
    check(!ClipboardRequest(7).confirm(true, off, 100))
    check(!ClipboardRequest(7).confirm(true, denied, 100))
    check(!ClipboardRequest(8).confirm(true, wan, 100))
    check(start.confirm(true, wan, 100) && !start.confirm(true, wan, 100))
    check(!start.newCopy(99, 100) && !start.newCopy(100, 100))
    check(start.newCopy(101, 101) && !start.newCopy(101, 102))
    check(start.offer("first"))
    check(start.newCopy(102, 103) && !start.offer("latest"))
    check(start.take() == "latest" && start.take() == null)
    check(start.newCopy(103, 103) && start.offer("queued"))
    start.cancel()
    check(start.take() == null && !start.newCopy(104, 104) && !start.offer("late"))

    val pending = ClipboardRequest(7)
    pending.cancel()
    check(!pending.canEnable(true, off) && !pending.confirm(true, wan, 105))
    val reconnect = ClipboardRequest(7)
    check(reconnect.confirm(true, wan, 106) && reconnect.take() == null)
    check(!reconnect.newCopy(103, 107) && reconnect.newCopy(107, 107))

    // A's timestamp is in the future after a clock rollback. Don't sample A,
    // poison B's high-water mark, or accept A's later classification callback.
    check(!reconnect.newCopy(200, 108))
    check(reconnect.newCopy(109, 110))
    check(!reconnect.newCopy(200, 201) && reconnect.newCopy(202, 202))

    // Change native state *during* preparation, after the initial grant check.
    val rotated = ClipboardStatus(true, true, 8192, epoch = 8, grant = 1)
    val reopened = ClipboardStatus(true, true, 8192, epoch = 7, grant = 3)
    for (after in listOf(denied, off, rotated, reopened, null, wan)) {
        var live: ClipboardStatus? = wan
        var writes = 0
        reconnect.deliver(wan, "synthetic", { live = after; it }, { live }) { writes++ }
        check(writes == if (after === wan) 1 else 0)
    }
    // The new client can start at the same epoch and grant numbers.
    reconnect.deliver(wan, "synthetic", { reconnect.cancel(); it }, { wan }) { error("late write") }
    check(!reconnect.matches(wan))
    println("Clipboard consent, fresh copies, byte limits and revocation checks passed")
}
