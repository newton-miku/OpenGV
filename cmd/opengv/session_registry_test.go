package main

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

func TestSessionRegistryEndpointKeys(t *testing.T) {
	for _, tt := range []struct{ input, want string }{
		{" Desk.LOCAL ", "desk.local:47000"},
		{"desk.local:047000", "desk.local:47000"},
		{"[FE80:0::0001%LAN]:47001", "[fe80::1%LAN]:47001"},
		{"fe80::1%lan", "[fe80::1%lan]:47000"},
	} {
		got, err := sessionEndpointKey(tt.input)
		if err != nil || got != tt.want {
			t.Fatalf("key(%q) = %q, %v; want %q", tt.input, got, err, tt.want)
		}
	}
}

func TestSessionRegistryRejectsDuplicatesWhileConnectingAndActive(t *testing.T) {
	r := newSessionRegistry()
	const key = "desk.local:47000"
	record := &sessionRecord{pid: 123}
	r.byAddr[key] = record
	r.ownerPID = func(uintptr) int { return record.pid }
	cmd := &exec.Cmd{Args: []string{"unused.exe", "--connect-session", key}}
	checkDuplicate := func() {
		t.Helper()
		if err := r.start("Desk.Local:047000", cmd, nil); err == nil || !strings.Contains(err.Error(), "已有会话") {
			t.Fatalf("duplicate start: %v", err)
		}
		if len(cmd.Args) != 3 || cmd.Process != nil {
			t.Fatalf("duplicate command was changed or started: %q", cmd.Args)
		}
	}
	checkDuplicate()
	if r.active(key) {
		t.Fatal("connecting session is active before any ready event")
	}
	if err := r.disconnect(key); err == nil {
		t.Fatal("closed a session without a valid window")
	}
	r.applyEvent(key, record, sessionEvent{Event: "ready", HWND: 55})
	checkDuplicate()
	if !r.active("DESK.Local") || r.active("desk.local:47001") {
		t.Fatal("active state was not isolated by canonical endpoint")
	}
}

func TestSessionRegistryDisconnectAndPIDIsolation(t *testing.T) {
	r := newSessionRegistry()
	const a, b = "desk:47000", "desk:47001"
	one, two := &sessionRecord{pid: 101}, &sessionRecord{pid: 202}
	r.byAddr[a], r.byAddr[b] = one, two
	pids := map[uintptr]int{11: 101, 22: 202}
	r.ownerPID = func(hwnd uintptr) int { return pids[hwnd] }
	var shown, closed []uintptr
	r.showWindow = func(hwnd uintptr) error { shown = append(shown, hwnd); return nil }
	r.closeWindow = func(hwnd uintptr) error { closed = append(closed, hwnd); return nil }
	notifications := 0
	r.changed = func() { notifications++; _ = r.active(a) }

	// Cross-endpoint records and HWNDs owned by another PID are ignored.
	r.applyEvent(a, two, sessionEvent{Event: "ready", HWND: 22})
	r.applyEvent(a, one, sessionEvent{Event: "ready", HWND: 22})
	if r.active(a) || notifications != 0 {
		t.Fatal("wrong child became active")
	}
	r.applyEvent(a, one, sessionEvent{Event: "ready", HWND: 11})
	r.applyEvent(b, two, sessionEvent{Event: "ready", HWND: 22})
	if err := r.show("DESK"); err != nil {
		t.Fatal(err)
	}
	if err := r.disconnect("DESK"); err != nil {
		t.Fatal(err)
	}
	if err := r.disconnect(a); err != nil {
		t.Fatal(err)
	}
	if err := r.show(a); err == nil {
		t.Fatal("show succeeded while closing")
	}
	if !r.active(b) || !reflect.DeepEqual(shown, []uintptr{11}) || !reflect.DeepEqual(closed, []uintptr{11}) {
		t.Fatalf("another endpoint was affected: show=%v close=%v", shown, closed)
	}

	// ID is checked again, even after a valid ready event.
	pids[22] = 303
	if r.show(b) == nil || r.disconnect(b) == nil || len(shown) != 1 || len(closed) != 1 {
		t.Fatal("an action used a replaced HWND")
	}
	r.applyEvent(a, one, sessionEvent{Event: "ended"})
	if r.active(a) || !r.active(b) {
		t.Fatal("ended removed the wrong active state")
	}
	replacement := &sessionRecord{pid: 303}
	r.byAddr[a] = replacement
	r.applyEvent(a, replacement, sessionEvent{Event: "ready", HWND: 22})
	r.finish(a, one) // Delayed Wait from the old instance.
	r.applyEvent(a, one, sessionEvent{Event: "ended"})
	if !r.active(a) || notifications != 4 {
		t.Fatalf("stale state affected replacement: active=%v notifications=%d", r.active(a), notifications)
	}
	r.finish(b, two) // No ended event, e.g. a crash.
	if r.active(b) || !r.active(a) {
		t.Fatal("exit cleanup affected the wrong record")
	}
}

func TestSessionRegistrySwitcherUsesOriginalWindow(t *testing.T) {
	r := newSessionRegistry()
	const a, b = "one:47000", "two:47000"
	r.byAddr[b] = &sessionRecord{pid: 20, hwnd: 2}
	r.byAddr[a] = &sessionRecord{pid: 10, hwnd: 1}
	r.byAddr["pending"] = &sessionRecord{pid: 30}
	r.byAddr["closing"] = &sessionRecord{pid: 40, hwnd: 4, closing: true}
	pids := map[uintptr]int{1: 10, 2: 20}
	r.ownerPID = func(h uintptr) int { return pids[h] }
	var shown []uintptr
	r.showWindow = func(h uintptr) error { shown = append(shown, h); return nil }
	rows := r.switchableWindows()
	if len(rows) != 2 || rows[0].Address != a || rows[1].Address != b {
		t.Fatalf("unexpected switcher rows: %+v", rows)
	}
	if err := rows[1].Show(); err != nil {
		t.Fatal(err)
	}
	r.byAddr[a] = &sessionRecord{pid: 10, hwnd: 1} // Even matching PID/HWND is a different session.
	if err := rows[0].Show(); err == nil {
		t.Fatal("stale click selected replacement")
	}
	pids[2] = 99
	if err := rows[1].Show(); err == nil {
		t.Fatal("stale click used recycled HWND")
	}
	r.byAddr[b].closing = true
	if len(r.switchableWindows()) != 1 || !reflect.DeepEqual(shown, []uintptr{2}) {
		t.Fatalf("wrong window activated: %v", shown)
	}
}

func TestSessionRegistryReportWire(t *testing.T) {
	var wire bytes.Buffer
	reporter := sessionReporter{out: &wire}
	reporter.ready(0)
	reporter.ready(44)
	reporter.ready(55)
	reporter.end()
	reporter.end()
	reporter.ready(66)
	const want = "{\"event\":\"ready\",\"hwnd\":44}\n{\"event\":\"ended\"}\n"
	if wire.String() != want {
		t.Fatalf("wire = %q; want %q", wire.String(), want)
	}

	r := newSessionRegistry()
	const key = "desk:47000"
	record := &sessionRecord{pid: 9}
	r.byAddr[key] = record
	r.ownerPID = func(hwnd uintptr) int {
		if hwnd == 44 {
			return 9
		}
		return 0
	}
	var stateChanges []bool
	r.changed = func() { stateChanges = append(stateChanges, r.active(key)) }
	input := "diagnostic log\n" + strings.Repeat("x", 300) + "\n" + want
	r.readEvents(key, record, strings.NewReader(input))
	if r.byAddr[key] != nil || !reflect.DeepEqual(stateChanges, []bool{true, false}) {
		t.Fatalf("incorrect state changes after an oversized line: %v", stateChanges)
	}

	wire.Reset()
	reporter = sessionReporter{out: &wire}
	reporter.end()
	reporter.ready(44)
	if wire.String() != "{\"event\":\"ended\"}\n" {
		t.Fatalf("late ready after end: %q", wire.String())
	}
}

func TestDesktopWindowEventsRequireOwnedRenderedWindow(t *testing.T) {
	const ready = `{"event":"ready","hwnd":44}` + "\n"
	const ended = `{"event":"ended"}` + "\n"
	const foreign = `{"event":"ready","hwnd":88}` + "\n"
	for _, tt := range []struct {
		name, wire string
		want       []bool
	}{
		{"closed before frame", "", []bool{false}},
		{"foreign handle", foreign, []bool{false}},
		{"no handle", `{"event":"ready"}` + "\n", []bool{false}},
		{"partial line", strings.TrimSpace(ready), []bool{false}},
		{"ended before frame", ended + ready, []bool{false}},
		{"ready then EOF", ready, []bool{true, false}},
		{"duplicate and late", foreign + ready + ready + ended + ready + ended, []bool{true, false}},
		{"ignore oversized record", strings.Repeat(" ", 320) + ready + ended, []bool{false}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var got []bool
			var ref *renderedDesktopWindow
			readDesktopWindowEvents(t.Context(), strings.NewReader(tt.wire), false, func(hwnd uintptr, action func(uintptr) error) error {
				if hwnd != 44 || action != nil {
					return errors.New("wrong window or unsolicited activation")
				}
				return nil
			}, func(s desktopWindowState) {
				v := s.window
				got = append(got, v != nil)
				if v != nil {
					ref = v
				}
			})
			if ref != nil && (ref.hwnd != 44 || ref.show() == nil) {
				t.Fatal("the original handle must expire on end or EOF")
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("states = %v; want %v", got, tt.want)
			}
		})
	}
}

func TestDesktopWindowShowRechecksOwnerAndCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const hwnd = 44
	ownerOK, checks, shows := true, 0, 0
	owned := func(h uintptr, action func(uintptr) error) error {
		checks++
		if h != hwnd || !ownerOK {
			return errors.New("window owner changed")
		}
		if action != nil {
			shows++
		} // Do not call user32 with a synthetic HWND.
		return nil
	}
	readDesktopWindowEvents(ctx, strings.NewReader("{\"event\":\"ready\",\"hwnd\":44}\n"), false, owned, func(s desktopWindowState) {
		v := s.window
		if v == nil {
			return
		}
		if err := v.show(); err != nil || shows != 1 {
			t.Fatalf("live window: %v, shows=%d", err, shows)
		}
		ownerOK = false
		if v.show() == nil || shows != 1 || checks != 3 {
			t.Fatal("did not recheck before showing")
		}
		cancel()
		ownerOK = true
		if v.show() == nil || checks != 3 {
			t.Fatal("cancelled session touched the window")
		}
	})
	if shows != 1 {
		t.Fatal("did not exercise the ready callback")
	}
}

func TestSessionRegistryReportFlagOnlyForControl(t *testing.T) {
	const exe, addr = "unused.exe", "one.local:47000"
	control, err := newSessionProcessCommand(exe, addr, "not-on-argv", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := prepareReportedSessionCommand(addr, control); err != nil {
		t.Fatal(err)
	}
	if want := []string{exe, "--connect-session", addr, reportSessionStateFlag}; !reflect.DeepEqual(control.Args, want) {
		t.Fatalf("control args = %q; want %q", control.Args, want)
	}
	watch, err := newWatchCommand(exe, addr, "")
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := newSessionCommand(exe, addr, "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := newSessionProcessCommand(exe, "other.local", "", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []*exec.Cmd{watch, legacy, other} {
		if err := prepareReportedSessionCommand(addr, cmd); err == nil {
			t.Fatalf("accepted incompatible command %v", cmd.Args)
		}
	}
}
