package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"opengv/internal/proto"
)

// On an idle interactive desktop, point OGV_MYGO_TEST_CLIENT at a local
// tools/build-video.ps1 build (DXGI feedback, default MyGo launch behavior).
// Set OGV_TEST_MINIMIZE=1 and run go test -count=1 -v -run '^TestMyGoMinimizeLoopback$' ./cmd/opengv
func TestMyGoMinimizeLoopback(t *testing.T) {
	if os.Getenv("OGV_TEST_MINIMIZE") != "1" {
		t.Skip("set OGV_TEST_MINIMIZE=1 to test a real Windows session window")
	}
	path := os.Getenv("OGV_MYGO_TEST_CLIENT")
	if path == "" {
		t.Fatal("set OGV_MYGO_TEST_CLIENT to the video build with loopback metrics")
	}
	exe, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	live, still := encodeMyGoLiveStill(t)
	s := startMinimizeSession(t, exe, &mygoFixtureSwitch{})
	idle, nextID := s.checkMinimizeLive(t, live)
	s.setMinimized(t, true)
	s.checkMinimizeStill(t, idle, nextID, still)
	s.close(t)
}

func (s *minimizeSession) checkMinimizeLive(t *testing.T, live []byte) (loopbackReading, uint16) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	feedDone := make(chan struct{})
	var nextID uint16
	var feedErr error
	go func() {
		defer close(feedDone)
		nextID, feedErr = streamMyGoFixture(ctx, s.video, s.dst, live)
	}()
	stop := func() { cancel(); <-feedDone }
	defer stop()

	// Keep sending through both native transitions. Just one presentation
	// could be the parked frame rather than continuous playback.
	playing := func(a, b loopbackReading) bool {
		return b.Received > a.Received && b.Decoded > a.Decoded && b.Submitted > a.Submitted &&
			b.Drawn > a.Drawn && b.Presented > a.Presented+1
	}
	s.wait(t, "ready and playing (requires DXGI feedback)", playing)
	s.setMinimized(t, true)
	s.wait(t, "decode while minimized", func(a, b loopbackReading) bool {
		if !sameMinimizeOutput(a, b) {
			t.Fatalf("minimized window consumed video: %+v -> %+v", a, b)
		}
		return b.Received > a.Received && b.Decoded > a.Decoded
	})
	s.setMinimized(t, false)
	s.wait(t, "continuous playback restored", playing)

	// Start the still case with no in-flight work from the live case.
	stop()
	if feedErr != nil {
		t.Fatal(feedErr)
	}
	return s.wait(t, "visible stream drained", sameMinimizeFrames), nextID
}

func (s *minimizeSession) checkMinimizeStill(t *testing.T, idle loopbackReading, nextID uint16, still []byte) {
	t.Helper()
	// Send only the new picture while iconic, repeated for decoder buffering.
	// Keep its dimensions unchanged: a resize would force a model flush.
	const copies = 12
	for i := range copies {
		if !s.window(t, nil) {
			t.Fatal("window restored before the still stream ended")
		}
		if err := sendMyGoFixtureAU(s.video, s.dst, nextID+uint16(i), still); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second / fixtureFPS)
	}
	// No further AUs, not even on a keyframe request. A whole quiet interval
	// rules out mistaking late decode or a stale sample for a restore wakeup.
	parked := s.wait(t, "new still decoded and parked", func(a, b loopbackReading) bool {
		if !sameMinimizeOutput(idle, b) {
			t.Fatalf("still consumed before restore: %+v -> %+v", idle, b)
		}
		return b.Received == idle.Received+copies && b.Decoded > idle.Decoded+1 &&
			sameMinimizeFrames(a, b)
	})
	s.setMinimized(t, false)
	s.wait(t, "one new DXGI presentation without more video", func(a, b loopbackReading) bool {
		if b.Received != parked.Received || b.Decoded != parked.Decoded {
			t.Fatalf("video arrived during still restore: %+v -> %+v", parked, b)
		}
		return b.Submitted == parked.Submitted+1 && b.Drawn == parked.Drawn+1 &&
			b.Presented == parked.Presented+1 && b.Coalesced == parked.Coalesced &&
			sameMinimizeFrames(a, b)
	})
}

func sameMinimizeOutput(a, b loopbackReading) bool {
	return a.Submitted == b.Submitted && a.Coalesced == b.Coalesced &&
		a.Drawn == b.Drawn && a.Presented == b.Presented
}

func sameMinimizeFrames(a, b loopbackReading) bool {
	return a.Received == b.Received && a.Decoded == b.Decoded && sameMinimizeOutput(a, b)
}

type minimizeSession struct {
	child            *os.Process
	hwnd             uintptr
	minimized        bool
	wmCloseSent      bool
	events, metrics  mygoFixtureLog
	samples          func() (uintptr, []loopbackReading)
	video            *net.UDPConn
	dst              *net.UDPAddr
	done, ctrlDone   chan struct{}
	exitErr, ctrlErr error
}

func (s *minimizeSession) checkRunning(t *testing.T, stage string) {
	t.Helper()
	select {
	case <-s.done:
		t.Fatalf("%s: child exited: %v", stage, s.exitErr)
	case <-s.ctrlDone:
		t.Fatalf("%s: control ended: %v", stage, s.ctrlErr)
	default:
	}
}

func (s *minimizeSession) wait(t *testing.T, stage string, accept func(loopbackReading, loopbackReading) bool) loopbackReading {
	t.Helper()
	// The first new sample may straddle a transition. Require two fresh
	// snapshots so both endpoints of the measured interval are in this phase.
	_, initial := s.samples()
	start := len(initial)
	var last loopbackReading
	waitIsolation(t, stage, 8*time.Second, func() bool {
		s.checkRunning(t, stage)
		hwnd, data := s.samples()
		if s.hwnd == 0 {
			if hwnd == 0 {
				return false
			}
			s.hwnd = hwnd
		} else if hwnd != s.hwnd {
			t.Fatalf("%s: child changed its window", stage)
		}
		if s.window(t, nil) != s.minimized {
			t.Fatalf("%s: unexpected window state", stage)
		}
		if len(data) < start+2 {
			return false
		}
		prev := data[len(data)-2]
		last = data[len(data)-1]
		if last.ElapsedMS <= prev.ElapsedMS || start > 0 && prev.ElapsedMS <= data[start-1].ElapsedMS {
			t.Fatalf("%s: stale metrics: %+v -> %+v", stage, prev, last)
		}
		return accept(prev, last)
	})
	t.Logf("%s: %+v", stage, last)
	return last
}

var minimizeGetAncestor = sessionUser32.NewProc("GetAncestor")

// Only the private child pipe supplies the HWND. Pin the original Start
// handle across every ownership check and operation, including WM_CLOSE.
func (s *minimizeSession) window(t *testing.T, action func(uintptr) error) bool {
	t.Helper()
	var iconic bool
	err := withIsolationChild(s.child, func(h windows.Handle) error {
		state, err := windows.WaitForSingleObject(h, 0)
		if err != nil || state != uint32(windows.WAIT_TIMEOUT) {
			return fmt.Errorf("child no longer running: state=%d err=%v", state, err)
		}
		hwnd := s.hwnd
		if hwnd == 0 || sessionWindowPID(hwnd) != s.child.Pid {
			return errors.New("missing or replaced session window")
		}
		const gaRoot = 2
		root, _, _ := minimizeGetAncestor.Call(hwnd, gaRoot)
		if root != hwnd || !windows.IsWindowVisible(windows.HWND(hwnd)) {
			return errors.New("expected a visible top-level session HWND")
		}
		v, _, _ := sessionIsIconic.Call(hwnd)
		iconic = v != 0
		if action != nil {
			if iconic != s.minimized || sessionWindowPID(hwnd) != s.child.Pid {
				return errors.New("window state or owner changed before action")
			}
			return action(hwnd)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return iconic
}

func (s *minimizeSession) setMinimized(t *testing.T, want bool) {
	t.Helper()
	if s.minimized == want {
		t.Fatalf("window already minimized=%v before transition", want)
	}
	// Neither action requests activation. In particular, don't use the
	// registry's normal user-initiated show/foreground path.
	mode := uintptr(windows.SW_SHOWNOACTIVATE)
	if want {
		mode = windows.SW_SHOWMINNOACTIVE
	}
	s.window(t, func(hwnd uintptr) error {
		if ok, _, err := sessionShowWindowAsync.Call(hwnd, mode); ok == 0 {
			return fmt.Errorf("ShowWindowAsync(%d): %w", mode, err)
		}
		return nil
	})
	waitIsolation(t, fmt.Sprintf("IsIconic=%v", want), 4*time.Second, func() bool {
		return s.window(t, nil) == want
	})
	s.minimized = want
}

func (s *minimizeSession) close(t *testing.T) {
	t.Helper()
	s.closeFixture(t, true)
}

func (s *minimizeSession) closeFixture(t *testing.T, expectEnded bool) {
	t.Helper()
	s.window(t, closeSessionWindow)
	s.wmCloseSent = true
	select {
	case <-s.done:
		if _, ended := s.events.sessionEvent("ended"); ended != expectEnded || s.exitErr != nil {
			t.Fatalf("session close: ended=%v exit=%v", ended, s.exitErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("session did not exit after WM_CLOSE")
	}
	select {
	case <-s.ctrlDone:
		if !errors.Is(s.ctrlErr, io.EOF) && !errors.Is(s.ctrlErr, windows.WSAECONNRESET) {
			t.Fatalf("control channel: %v", s.ctrlErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("control channel remained open after child exit")
	}
}

func startMinimizeSession(t *testing.T, exe string, hooks *mygoFixtureSwitch) *minimizeSession {
	t.Helper()
	s := startMinimizeFixture(t, exe, hooks, false)
	s.samples = func() (uintptr, []loopbackReading) {
		event, _ := s.events.sessionEvent("ready")
		return event.HWND, s.metrics.loopbackReadings()
	}
	return s
}

func startMinimizeFixture(t *testing.T, exe string, hooks *mygoFixtureSwitch, watchOnly bool) *minimizeSession {
	t.Helper()
	ip := net.IPv4(127, 0, 0, 1)
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: ip})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	udp := func() *net.UDPConn {
		c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ip})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	video, audio := udp(), udp()
	deadline := time.Now().Add(25 * time.Second)
	if err := ln.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	const password = "minimize-fixture"
	var cmd *exec.Cmd
	if watchOnly {
		cmd, err = newWatchCommand(exe, ln.Addr().String(), password)
	} else {
		cmd, err = newSessionProcessCommand(exe, ln.Addr().String(), password, false)
	}
	if err != nil {
		t.Fatal(err)
	}
	if !watchOnly {
		cmd.Args = append(cmd.Args, reportSessionStateFlag)
	}
	cmd.Dir = t.TempDir()
	// Ask MyGo to show the initial window inactive too. Don't inherit the
	// caller's OpenGV environment or use its profile.
	cmd.Env = []string{
		"SystemRoot=" + os.Getenv("SystemRoot"), "WINDIR=" + os.Getenv("SystemRoot"),
		"PATH=" + os.Getenv("PATH"), "MYGO_DEV_BACKGROUND=1", "OGV_LOOPBACK_METRICS=1",
	}
	for _, key := range []string{"APPDATA", "LOCALAPPDATA", "USERPROFILE", "HOME", "TEMP", "TMP"} {
		cmd.Env = append(cmd.Env, key+"="+cmd.Dir)
	}
	forceReadback := os.Getenv("OGV_DISABLE_SHARED_VIDEO") == "1"
	if forceReadback {
		cmd.Env = append(cmd.Env, "OGV_DISABLE_SHARED_VIDEO=1")
	}
	s := &minimizeSession{video: video, done: make(chan struct{})}
	cmd.Stdout, cmd.Stderr = &s.events, &s.metrics
	cmd.WaitDelay = 2 * time.Second
	t.Logf("fixture pid=%d starting child forceReadback=%t", os.Getpid(), forceReadback)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	s.child = cmd.Process
	t.Logf("fixture pid=%d child pid=%d started", os.Getpid(), s.child.Pid)
	go func() {
		s.exitErr = cmd.Wait()
		// Unblock both AcceptTCP and either UDP registration on early exit.
		_ = ln.Close()
		_ = video.Close()
		_ = audio.Close()
		close(s.done)
	}()
	t.Cleanup(func() {
		// Control EOF can precede Wait. Give the child a chance to publish
		// its own exit code before resorting to forced cleanup.
		var killAttempted, killed bool
		select {
		case <-s.done:
		case <-time.After(250 * time.Millisecond):
			killAttempted = true
			killed = s.child.Kill() == nil
			<-s.done
		}
		// ProcessState is published by done, even before samples is installed.
		code := "unavailable"
		if state := cmd.ProcessState; state != nil {
			code = fmt.Sprintf("%d (0x%08X)", state.ExitCode(), uint32(state.ExitCode()))
		}
		_, ended := s.events.sessionEvent("ended")
		t.Logf("fixture pid=%d child pid=%d exitCode=%s ended=%t wmCloseSent=%t cleanupKillAttempted=%t cleanupKilled=%t",
			os.Getpid(), s.child.Pid, code, ended, s.wmCloseSent, killAttempted, killed)
		if t.Failed() && s.samples != nil {
			_, data := s.samples()
			t.Logf("loopback metrics: %+v", data)
		}
	})

	ctrl, err := ln.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = ctrl.Close()
		if s.ctrlDone != nil {
			<-s.ctrlDone
		}
	})
	if !ctrl.RemoteAddr().(*net.TCPAddr).IP.Equal(ip) {
		t.Fatal("unexpected control peer")
	}
	if err := ctrl.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	binding, err := proto.NewMediaBinding()
	if err != nil {
		t.Fatal(err)
	}
	server := proto.ServerInfo{Width: fixtureWidth, Height: fixtureHeight, FPS: fixtureFPS, BitrateKbps: 1000}
	if hooks != nil && hooks.profile != nil {
		server = *hooks.profile
	}
	server.VideoPort = uint32(video.LocalAddr().(*net.UDPAddr).Port)
	server.AudioPort = uint32(audio.LocalAddr().(*net.UDPAddr).Port)
	display := proto.DisplayDesc{Name: fixtureDisplayName, Width: server.Width, Height: server.Height}
	if err := serveConsentFixture(ctrl, password, nil, watchOnly, binding, display, server); err != nil {
		t.Fatal(err)
	}
	t.Logf("fixture pid=%d child pid=%d negotiated", os.Getpid(), s.child.Pid)
	if hooks != nil && hooks.profile != nil && hooks.onHeartbeat != nil {
		// Advertise limited scope and the optional repair channel before
		// the sender starts a short GOP. Later beats carry its watermark.
		if err := hooks.onHeartbeat(ctrl); err != nil {
			t.Fatal(err)
		}
	}
	punch := func(c *net.UDPConn, marker byte) *net.UDPAddr {
		dst, err := readMyGoFixturePunch(c, binding, marker, deadline)
		if err != nil || !dst.IP.Equal(ip) {
			t.Fatalf("media registration %d: %v", marker, err)
		}
		return dst
	}
	s.dst = punch(video, proto.PunchVideo)
	punch(audio, proto.PunchAudio)
	t.Logf("fixture pid=%d child pid=%d media registered", os.Getpid(), s.child.Pid)
	if err := ctrl.SetDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	// No clipboard or input capability. Only the test-owned control
	// reader writes responses so reports cannot bisect a pong.
	s.ctrlDone = make(chan struct{})
	go func() {
		s.ctrlErr = serveMyGoFixtureControl(ctrl, nil, hooks, watchOnly, nil, nil)
		close(s.ctrlDone)
	}()
	return s
}
