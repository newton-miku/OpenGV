// Offline JVM regression of the production Kotlin policy. No Android, network or broker.
// From the repo root (Kotlin 2.3.21 + JDK 17+, output in a temp directory):
// kotlinc mobile/android/app/src/main/java/com/opengv/controller/data/AccountDirectory{Records,Policy}.kt -d "$OUT"
// java -cp "$OUT:$KOTLIN_HOME/lib/kotlin-stdlib.jar" mobile/tools/package/AccountDirectoryCheck.java
package com.opengv.controller.account;

import java.util.ArrayDeque;
import java.util.List;
import java.util.Objects;
import kotlin.Unit;
import kotlin.jvm.functions.Function0;

public final class AccountDirectoryCheck {
    static final String SELF = "123456789", ONLINE = "234567891", OFFLINE = "345678912";
    static final String ORIGIN = "https://unit.invalid", SECRET = "fixture-private-input";
    static void check(boolean ok, String name) { if (!ok) throw new AssertionError(name); }
    static DirectorySnapshot snapshot(String name) {
        return new DirectorySnapshot(name, SELF, List.of(new DirectoryDevice(SELF, "Phone", true),
                new DirectoryDevice(ONLINE, "PC", true), new DirectoryDevice(OFFLINE, "Away", false)));
    }
    static final class Fake implements DirectoryConnection {
        int logins, reads, dials, signouts, closes; String user, target;
        String loginError, readError, logoutError, snapshotUser; Runnable duringLogin, duringRead;
        public void login(String name, String pw) {
            logins++; user = name; check(pw.equals(SECRET), "credential handed only to login");
            if (duringLogin != null) duringLogin.run();
            if (loginError != null) throw new IllegalStateException(loginError);
        }
        public DirectorySnapshot devices() {
            reads++; if (duringRead != null) duringRead.run();
            if (readError != null) throw new IllegalStateException(readError);
            return snapshot(snapshotUser != null ? snapshotUser : user);
        }
        public long connectDirectory(String id) { target = id; return ++dials; }
        public void logout() { signouts++; if (logoutError != null) throw new IllegalStateException(logoutError); }
        public void close() { closes++; }
    }
    static final class Rig {
        final ArrayDeque<Function0<Unit>> jobs = new ArrayDeque<>();
        Object page = new Object(); long clock = 1_000; int opens; Fake api = new Fake();
        final AccountDirectoryPolicy<Fake> p = new AccountDirectoryPolicy<>(work -> { jobs.add(work); return Unit.INSTANCE; },
                state -> Unit.INSTANCE, () -> clock);
        Rig() { p.attach(page); check(jobs.isEmpty(), "opening UI is inert"); }
        void drain() { while (!jobs.isEmpty()) jobs.remove().invoke(); }
        long v() { return p.state().getVersion(); }
        void begin(String name) { p.login(page, v(), ORIGIN, name, SECRET, origin -> {
            check(origin.equals(ORIGIN), "only confirmed HTTPS origin"); opens++; return api; }); }
        void signIn(String name) { begin(name); drain(); check(p.state().getPhase() == DirectoryPhase.READY, "ready"); }
        String ticket() { return Objects.requireNonNull(p.issue(page, v(), ONLINE)); }
        void denied(String id, String ticket) { int dials = api.dials;
            try { p.enter(id, ticket); throw new AssertionError("unexpected grant"); }
            catch (IllegalStateException e) { check(DirectoryMessage.TICKET.equals(e.getMessage()), "fixed refusal"); }
            check(api.dials == dials, "rejected before dial");
        }
    }
    static void originAndSnapshotValidation() {
        check("https://unit.invalid".equals(AccountDirectoryRecordsKt.accountOrigin("HTTPS://UNIT.INVALID:443/")), "canonical origin");
        check("https://unit.invalid:8443".equals(AccountDirectoryRecordsKt.accountOrigin("https://unit.invalid:8443")), "custom TLS port");
        for (String origin : List.of("http://unit.invalid", "https://u:pw@unit.invalid", "https://unit.invalid/external",
                "https://unit.invalid?", "https://unit.invalid#x", "https://unit.invalid:0", "https://unit.invalid:65536"))
            check(AccountDirectoryRecordsKt.accountOrigin(origin) == null, "reject unsafe origin");
        Rig r = new Rig();
        r.p.login(r.page, r.v(), "http://unit.invalid", "alpha", SECRET, input -> { throw new AssertionError("sent insecure login"); });
        check(r.jobs.isEmpty() && DirectoryMessage.ORIGIN.equals(r.p.state().getMessage()), "no insecure dispatch");
        for (List<DirectoryDevice> bad : List.of(List.of(new DirectoryDevice(ONLINE, "no self", true)),
                List.of(new DirectoryDevice(SELF, "first", true), new DirectoryDevice(SELF, "duplicate", true)))) {
            try { new DirectorySnapshot("alpha", SELF, bad); throw new AssertionError("malformed snapshot accepted"); }
            catch (IllegalArgumentException e) { check(DirectoryMessage.INVALID_SNAPSHOT.equals(e.getMessage()), "safe malformed snapshot"); }
        }
    }
    static void actionsAndExpiry() {
        Rig r = new Rig(); r.signIn("Alpha");
        check(r.api.logins == 1 && r.api.reads == 1 && r.api.dials == 0, "login only reads directory");
        check(r.p.issue(r.page, r.v(), SELF) == null && r.p.issue(r.page, r.v(), OFFLINE) == null, "self and offline excluded");
        long shown = r.v(); String old = r.ticket();
        check(r.p.issue(r.page, shown, ONLINE) == null && r.p.issue(r.page, r.v(), ONLINE) == null, "double tap blocked");
        r.denied(SELF, old); r.denied(OFFLINE, old); r.denied(ONLINE, "other");
        r.p.refresh(r.page, r.v()); r.denied(ONLINE, old); r.drain(); r.denied(ONLINE, old);
        check(r.api.reads == 2 && r.api.dials == 0, "refresh never dials");
        String one = r.ticket(); DirectoryAttempt<Fake> attempt = r.p.enter(ONLINE, one);
        check(attempt.getClient() == r.api && attempt.getId() == 1 && ONLINE.equals(r.api.target), "bound client/target");
        r.denied(ONLINE, one); r.p.refresh(r.page, r.v()); r.drain();
        String expired = r.ticket(); r.clock += 16_000; r.denied(ONLINE, expired);
        r.p.refresh(r.page, r.v()); r.drain(); r.clock += AccountDirectoryPolicy.SNAPSHOT_MS;
        check(r.p.issue(r.page, r.v(), ONLINE) == null && r.api.dials == 1, "stale snapshots never authorize");
    }
    static void lifecycleAndLateResults() {
        Rig r = new Rig(); Fake a = r.api; Object firstPage = r.page;
        r.begin("alpha"); a.duringLogin = () -> { r.p.detach(firstPage); r.page = new Object(); r.p.attach(r.page); };
        r.drain(); check(r.p.state().getPhase() == DirectoryPhase.SIGNED_OUT && a.reads == 0 && a.signouts == 1 && a.closes == 1, "late login revoked");
        r.api = new Fake(); r.signIn("bravo"); Object oldPage = r.page; String t = r.ticket();
        r.page = new Object(); r.p.attach(r.page); r.p.detach(oldPage); r.denied(ONLINE, t);
        r.p.logout(oldPage, r.v()); check(r.p.state().getPhase() == DirectoryPhase.READY, "old Activity cannot clear new identity");
        Fake b = r.api; int reads = b.reads; r.p.refresh(r.page, r.v());
        r.p.detach(r.page); r.page = new Object(); r.p.attach(r.page); r.drain();
        check(b.reads == reads && r.p.state().getSnapshot() == null, "do not dispatch queued request from departed page");
        b.duringRead = () -> r.p.logout(r.page, r.v()); r.p.refresh(r.page, r.v()); r.drain();
        check(r.p.state().getSnapshot() == null && b.signouts == 1 && b.closes == 1 && b.dials == 0, "late refresh after signout ignored");
        r.api = new Fake(); r.signIn("charlie"); r.denied(ONLINE, t);
        r.api.snapshotUser = "bravo"; r.p.refresh(r.page, r.v()); r.drain();
        check(r.p.state().getPhase() == DirectoryPhase.SIGNED_OUT && r.p.state().getSnapshot() == null, "identity mismatch fails closed");
    }
    static void errorsAndRestart() {
        Rig r = new Rig(); r.api.loginError = "account/private bearer " + SECRET; r.begin("alpha"); r.drain();
        check(r.p.state().getMessage().equals(DirectoryMessage.LOGIN) && r.api.closes == 1, "login errors are sanitized");
        r.api = new Fake(); r.signIn("alpha"); String t = r.ticket();
        r.api.readError = SECRET; r.p.refresh(r.page, r.v()); r.drain(); r.denied(ONLINE, t);
        check(r.p.state().getMessage().equals(DirectoryMessage.REFRESH) && r.p.state().getSnapshot() == null, "read failure removes previous rows");
        r.api.readError = null; r.p.refresh(r.page, r.v()); r.drain(); check(r.api.dials == 0, "retry only lists");
        String exit = r.ticket(); r.api.logoutError = SECRET; r.p.logout(r.page, r.v()); r.denied(ONLINE, exit); r.drain();
        check(r.p.state().getMessage().contains(DirectoryMessage.REMOTE_LOGOUT) && !r.p.state().getMessage().contains(SECRET), "remote revocation failure stated locally");
        Rig restart = new Rig(); restart.denied(ONLINE, exit); check(restart.opens == 0 && restart.api.logins == 0, "process restart inert");
    }
    public static void main(String[] args) {
        originAndSnapshotValidation(); actionsAndExpiry(); lifecycleAndLateResults(); errorsAndRestart();
        System.out.println("PASS: HTTPS, snapshot validation, self/offline, ticket expiry/replay, no dial on refresh, stale Activity/login/refresh, signout/switch, safe errors and restart.");
    }
}
