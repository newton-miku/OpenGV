package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"opengv/internal/proto"
)

const isolationFixturePassword = "isolation-fixture"

// Two real control windows, but only synthetic video and loopback peers.
func TestMyGoSessionIsolationLoopback(t *testing.T) {
	exe := os.Getenv("OGV_ISOLATION_TEST_CLIENT")
	if exe == "" {
		t.Skip("set OGV_ISOLATION_TEST_CLIENT to the built OpenGV.exe")
	}
	exe, err := filepath.Abs(exe)
	if err != nil {
		t.Fatal(err)
	}
	skipRunningOpenGV(t)
	runIsolationLoopback(t, exe, t.TempDir(), newSessionRegistry(), nil)
}

// The optional native main window owns this same registry. Check its view of
// the exact endpoints, not just the number of surviving processes.
func runIsolationLoopback(t *testing.T, exe, profile string, registry *sessionRegistry, checkMain func(...string)) {
	t.Helper()
	idr := encodeMyGoFixture(t, fixtureWidth, fixtureHeight)
	first := startIsolationSession(t, registry, exe, profile, idr)
	second := startIsolationSession(t, registry, exe, profile, idr)
	waitIsolation(t, "both ready windows and decode reports", 25*time.Second, func() bool {
		return first.ready(t, registry, 1) && second.ready(t, registry, 1)
	})
	if checkMain != nil {
		checkMain(first.addr, second.addr)
	}

	// No ended event: the registry must reap just this particular child.
	if err := first.crash(registry); err != nil {
		t.Fatal(err)
	}
	waitIsolation(t, "crashed child removal", 5*time.Second, func() bool { return first.stopped(registry) })
	if !registry.active(second.addr) {
		t.Fatal("crashing the first session removed the second")
	}
	// The first report can straddle the crash. Require another full interval.
	want := second.samples.Load() + 2
	waitIsolation(t, "survivor decoding after crash", 8*time.Second, func() bool {
		return second.ready(t, registry, want)
	})
	if checkMain != nil {
		checkMain(second.addr)
	}

	tryIncoming := func() error {
		release, err := acquireSessionRoleIn(filepath.Join(profile, "OpenGV"), true)
		if release != nil {
			release()
		}
		return err
	}
	if err := tryIncoming(); !errors.Is(err, errSessionRoleBusy) {
		t.Fatalf("incoming role with one controller still running: got %v, want busy", err)
	}

	// A crash on WM_CLOSE would also release the lease. Keep a query-only
	// handle from this child since the registry owns Wait and closes its handle.
	var exitHandle windows.Handle
	if err := withIsolationChild(second.process, func(h windows.Handle) error {
		self := windows.CurrentProcess()
		return windows.DuplicateHandle(self, h, self, &exitHandle, windows.PROCESS_QUERY_LIMITED_INFORMATION, false, 0)
	}); err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(exitHandle)
	if err := registry.disconnect(second.addr); err != nil {
		t.Fatal(err)
	}
	waitIsolation(t, "second window and process exit", 5*time.Second, func() bool { return second.stopped(registry) })
	var code uint32
	if err := windows.GetExitCodeProcess(exitHandle, &code); err != nil || code != 0 {
		t.Fatalf("second session exit code %d: %v", code, err)
	}
	if err := tryIncoming(); err != nil {
		t.Fatalf("incoming role after both children exited: %v", err)
	}
	if checkMain != nil {
		checkMain()
	}
}

type isolationSession struct {
	addr    string
	process *os.Process
	samples atomic.Uint32
	failed  chan error
}

// Keep the original Start handle pinned. Never reopen a PID from the desktop
// or the registry, even for error cleanup before a child reports its HWND.
func withIsolationChild(p *os.Process, action func(windows.Handle) error) error {
	if p == nil || p.Pid <= 0 || p.Pid == os.Getpid() {
		return errors.New("missing isolation child")
	}
	var result error
	if err := p.WithHandle(func(h uintptr) {
		handle := windows.Handle(h)
		pid, err := windows.GetProcessId(handle)
		if err != nil || int(pid) != p.Pid {
			result = fmt.Errorf("cannot verify isolation child PID %d: got %d (%v)", p.Pid, pid, err)
			return
		}
		result = action(handle)
	}); err != nil {
		return err
	}
	return result
}

func waitIsolation(t *testing.T, stage string, timeout time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", stage)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (s *isolationSession) ready(t *testing.T, r *sessionRegistry, want uint32) bool {
	t.Helper()
	select {
	case err := <-s.failed:
		t.Fatalf("%s: fixture ended before decode report %d: %v", s.addr, want, err)
	default:
	}
	return r.active(s.addr) && s.samples.Load() >= want
}

func (s *isolationSession) crash(r *sessionRegistry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec := r.byAddr[s.addr]
	if rec == nil || s.process == nil || rec.process != s.process || rec.pid != s.process.Pid {
		return errors.New("refusing to crash a missing or replaced isolation child")
	}
	return r.withWindow(rec, rec.hwnd, func(uintptr) error { return s.kill() })
}

func (s *isolationSession) kill() error {
	return withIsolationChild(s.process, func(windows.Handle) error { return s.process.Kill() })
}

func (s *isolationSession) stopped(r *sessionRegistry) bool {
	// An ended event alone can leave an error window alive. Only the registry
	// calls cmd.Wait; check the original process handle, never a recycled PID.
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.byAddr[s.addr] == nil && withSessionProcess(s.process, func() error { return nil }) != nil
}

func startIsolationSession(t *testing.T, r *sessionRegistry, exe, profile string, idr []byte) *isolationSession {
	t.Helper()
	ip := net.IPv4(127, 0, 0, 1)
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: ip})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	openUDP := func() *net.UDPConn {
		t.Helper()
		c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ip})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	video, audio := openUDP(), openUDP()
	deadline := time.Now().Add(25 * time.Second)
	if err := ln.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	s := &isolationSession{addr: ln.Addr().String(), failed: make(chan error, 2)}
	cmd, err := newSessionProcessCommand(exe, s.addr, isolationFixturePassword, false)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Dir = profile
	cmd.Env = append(cmd.Environ(), "APPDATA="+profile, "LOCALAPPDATA="+profile)
	if err := r.start(s.addr, cmd, nil); err != nil {
		t.Fatal(err)
	}
	s.process = cmd.Process
	t.Cleanup(func() {
		if !s.stopped(r) {
			if err := s.kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				t.Errorf("clean up %s: %v", s.addr, err)
			}
			waitIsolation(t, "fixture child cleanup", 5*time.Second, func() bool { return s.stopped(r) })
		}
	})

	ctrl, err := ln.AcceptTCP()
	if err != nil {
		t.Fatalf("accept %s: %v", s.addr, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	var workers sync.WaitGroup
	t.Cleanup(func() {
		cancel()
		_ = ctrl.Close()
		workers.Wait()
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
	display := proto.DisplayDesc{Name: fixtureDisplayName, Width: fixtureWidth, Height: fixtureHeight}
	server := proto.ServerInfo{
		VideoPort: uint32(video.LocalAddr().(*net.UDPAddr).Port),
		AudioPort: uint32(audio.LocalAddr().(*net.UDPAddr).Port),
		Width:     fixtureWidth, Height: fixtureHeight, FPS: fixtureFPS, BitrateKbps: 1000,
	}
	if err := serveConsentFixture(ctrl, isolationFixturePassword, nil, false, binding, display, server); err != nil {
		t.Fatalf("negotiate %s: %v", s.addr, err)
	}
	punch := func(c *net.UDPConn, marker byte) *net.UDPAddr {
		t.Helper()
		dst, err := readMyGoFixturePunch(c, binding, marker, deadline)
		if err != nil || !dst.IP.Equal(ip) {
			t.Fatalf("%s media registration %d: %v, %v", s.addr, marker, dst, err)
		}
		return dst
	}
	dst := punch(video, proto.PunchVideo)
	punch(audio, proto.PunchAudio)
	if err := ctrl.SetDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	workers.Go(func() {
		defer cancel()
		s.failed <- s.readReports(ctrl)
	})
	workers.Go(func() {
		_, err := streamMyGoFixture(ctx, video, dst, idr)
		if err != nil {
			s.failed <- err
		}
	})
	return s
}

// serveMyGoFixtureControl signals only the first good sample. Count every
// measured decode interval here, keeping the same TCP connection throughout.
func (s *isolationSession) readReports(ctrl net.Conn) error {
	for {
		typ, err := proto.ReadType(ctrl)
		if err != nil {
			return err
		}
		switch typ {
		case proto.CtrlPing:
			if err := proto.WriteMsg(ctrl, proto.CtrlPong, nil); err != nil {
				return err
			}
		case proto.CtrlKeyframe: // Every fixture frame is an IDR.
		case proto.CtrlStats:
			b, err := proto.ReadN(ctrl, 20)
			if err != nil {
				return err
			}
			st, err := proto.ParseStats(b)
			if err != nil {
				return err
			}
			if st.FPSx10 > 0 && st.RecvKbps > 0 {
				s.samples.Add(1)
			}
		default:
			return fmt.Errorf("unexpected control message %d", typ)
		}
	}
}
