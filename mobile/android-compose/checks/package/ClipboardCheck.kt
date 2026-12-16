package com.opengv.desktop.bridge

/** Standalone JVM check with ClipboardSync.kt. No Android, native binding or real clipboard. */
fun main() {
    val denied = ClipboardStatus(false, true, 8192)
    val off = ClipboardStatus(true, false, 8192)
    val wan = ClipboardStatus(true, true, 8192)
    val lan = ClipboardStatus(true, true, 1_048_576)
    check(!ClipboardStatus().available)
    check(!ClipboardStatus(enabled = true, limit = 8192).available)
    check(!ClipboardStatus(available = true, limit = 8192).available)
    check(!ClipboardStatus(true, true).available)
    check(!ClipboardStatus(true, true, Int.MAX_VALUE).available)
    check(!denied.available && !denied.accepts("x"))
    check(off.available && !off.accepts("x"))
    check(!wan.accepts("") && !wan.accepts("\uD800") && !wan.accepts("a\u0000b"))
    val exact = "中".repeat(2730) + "ab"
    check(wan.accepts(exact) && !wan.accepts(exact + "a"))
    val emoji = "😀".repeat(262_144)
    check(lan.accepts(emoji) && !lan.accepts(emoji + "a"))

    check(ClipboardRequest(false, 0).canApply(false, null))
    check(!ClipboardRequest(true, 0).canApply(true, off))
    val start = ClipboardRequest(true, 7)
    check(!start.canApply(false, off) && !start.canApply(true, denied))
    check(!start.canApply(true, wan)) // An old enabled status is not a new grant.
    check(start.canApply(true, off))
    check(!start.newCopy(99) && !start.offer("before confirmation"))
    check(!ClipboardRequest(true, 7).confirm(false, wan, 100))
    check(!ClipboardRequest(true, 7).confirm(true, off, 100))
    check(!ClipboardRequest(true, 7).confirm(true, denied, 100))
    check(start.confirm(true, wan, 100) && !start.confirm(true, wan, 100))
    check(!start.newCopy(99) && !start.newCopy(100))
    check(start.newCopy(101) && !start.newCopy(101))
    check(start.offer("first"))
    check(start.newCopy(102) && !start.offer("latest"))
    check(start.take() == "latest" && start.take() == null)
    check(start.newCopy(103) && start.offer("queued"))
    start.cancel()
    check(start.take() == null && !start.newCopy(104) && !start.offer("late"))

    val pending = ClipboardRequest(true, 7)
    pending.cancel()
    check(!pending.canApply(true, off) && !pending.confirm(true, wan, 105))
    val reconnect = ClipboardRequest(true, 7)
    check(reconnect.confirm(true, wan, 106) && reconnect.take() == null)
    check(!reconnect.newCopy(103) && reconnect.newCopy(107))
    println("Clipboard consent, fresh copies, byte limits and revocation checks passed")
}
