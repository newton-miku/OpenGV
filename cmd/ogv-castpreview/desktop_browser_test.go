package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"testing"
	"time"

	"opengv/internal/castpair"
)

const desktopBrowserBudget = 100 * time.Second

// desktopPixelHome mirrors the real launcher without opening a user browser.
// Its private TLS listener is opened lazily by the normal sender setup route.
func desktopPixelHome(t *testing.T, opts options) (*launcher, string) {
	t.Helper()
	setup, err := newSecret()
	if err != nil {
		t.Fatal("create setup credential")
	}
	owner, err := newSecret()
	if err != nil {
		t.Fatal("create owner credential")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal("open private launcher homepage")
	}
	host := ln.Addr().String()
	l := &launcher{opt: opts, localHost: host, setup: setup, owner: owner, gateway: castpair.New(setup), quit: func() {}, open: openEndpoint}
	srv := httpServer(filtered(host, nil, http.HandlerFunc(l.local)))
	base, cancel := context.WithCancel(context.Background())
	srv.BaseContext = func(net.Listener) context.Context { return base }
	done := make(chan error, 1)
	t.Cleanup(func() {
		// Cancel in-flight gateway forwards, drain both servers, then force-close
		// any remaining sockets. The gateway has no separate listener or worker.
		cancel()
		ctx, stop := context.WithTimeout(context.Background(), 4*time.Second)
		defer stop()
		_ = srv.Shutdown(ctx)
		_ = srv.Close()
		_ = ln.Close()
		l.close(ctx)
		select {
		case e := <-done:
			if e != nil && !errors.Is(e, http.ErrServerClosed) && !errors.Is(e, net.ErrClosed) {
				t.Error("launcher listener exited unexpectedly")
			}
		case <-time.After(time.Second):
			t.Error("launcher listener did not exit")
		}
	})
	go func() { done <- srv.Serve(ln) }()
	return l, "http://" + host + "/#setup=" + setup
}

// Drain stdout without retaining more than a small report or echoing any part of it.
type desktopReportSink struct {
	buf      [4096]byte
	n        int
	overflow bool
}

func (s *desktopReportSink) Write(p []byte) (int, error) {
	n := copy(s.buf[s.n:], p)
	s.n += n
	if n != len(p) {
		s.overflow = true
	}
	return len(p), nil
}

type desktopPixelMetrics struct {
	preFrames, preCapture, presented, decoded, bytes, firstPatternMs, patterns, oldCode int64
	allStopped, direct                                                                  bool
}

// Decode exactly one object, with ten distinct case-sensitive scalar keys.
// Missing zeros, duplicate keys, unexpected text/URLs and trailing output all fail.
func decodeDesktopPixelMetrics(raw []byte) (m desktopPixelMetrics, ok bool) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if v, err := d.Token(); err != nil || v != json.Delim('{') {
		return m, false
	}
	ints := map[string]*int64{"preFrames": &m.preFrames, "preCapture": &m.preCapture, "presented": &m.presented, "decoded": &m.decoded, "bytes": &m.bytes, "firstPatternMs": &m.firstPatternMs, "patterns": &m.patterns, "oldCode": &m.oldCode}
	flags := map[string]*bool{"direct": &m.direct, "allStopped": &m.allStopped}
	for d.More() {
		k, err := d.Token()
		key, isKey := k.(string)
		if err != nil || !isKey {
			return m, false
		}
		v, err := d.Token()
		if err != nil {
			return m, false
		}
		switch {
		case ints[key] != nil:
			n, numeric := v.(json.Number)
			if !numeric {
				return m, false
			}
			value, err := n.Int64()
			if err != nil {
				return m, false
			}
			*ints[key] = value
			delete(ints, key)
		case flags[key] != nil:
			value, flag := v.(bool)
			if !flag {
				return m, false
			}
			*flags[key] = value
			delete(flags, key)
		default:
			return m, false
		}
	}
	if v, err := d.Token(); err != nil || v != json.Delim('}') || len(ints)+len(flags) != 0 {
		return m, false
	}
	_, err := d.Token()
	return m, err == io.EOF
}

// Normal browser/profile disposal belongs to the dedicated driver. If it hangs,
// terminate our own Node process (and its own process tree on Windows). Never
// enumerate processes, match a browser by name, or attach to an existing session.
func stopDesktopPixelDriver(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return os.ErrProcessDone
	}
	if runtime.GOOS == "windows" {
		root := os.Getenv("SystemRoot")
		if filepath.IsAbs(root) {
			ctx, end := context.WithTimeout(context.Background(), 3*time.Second)
			defer end()
			kill := exec.CommandContext(ctx, filepath.Join(root, "System32", "taskkill.exe"), "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F")
			if kill.Run() == nil {
				return nil
			}
		}
		return cmd.Process.Kill()
	}
	// SIGTERM allows the driver to dispose its private browser and profile.
	// WaitDelay below is the bounded fallback if it ignores termination.
	return cmd.Process.Signal(syscall.SIGTERM)
}

// Only a dedicated headless browser and the synthetic canvas fixture are used.
// This exercises the two complete launchers on one machine, not two LAN devices.
func TestOwnInterfaceDesktopBrowserPixels(t *testing.T) {
	if os.Getenv("OGV_CAST_OWN_LAN_BROWSER") != "1" {
		t.Skip("opt-in own-interface synthetic browser pixel check")
	}
	driver, err := filepath.Abs(filepath.Join("..", "..", "tools", "cast-preview-qa", "desktop.mjs"))
	if err != nil {
		t.Fatal("resolve synthetic QA driver")
	}
	if s, err := os.Stat(driver); err != nil || !s.Mode().IsRegular() {
		t.Fatal("synthetic QA driver missing")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal("Node required for the opted-in browser test")
	}
	devs, err := candidates()
	if err != nil {
		t.Fatal("read local interface list")
	}
	d, err := selectNIC(devs, os.Getenv("OGV_CAST_TEST_LAN_IP"))
	if err != nil || d.ip.To4() == nil || !d.ip.IsPrivate() {
		t.Fatal("test requires an existing RFC1918 IPv4 on this machine")
	}
	sender, senderURL := desktopPixelHome(t, options{ip: d.ip.String()})
	receiver, receiverURL := desktopPixelHome(t, options{})
	var input bytes.Buffer
	if err := json.NewEncoder(&input).Encode(map[string]string{"sender": senderURL, "receiver": receiverURL}); err != nil {
		t.Fatal("encode private driver input")
	}
	ctx, cancel := context.WithTimeout(t.Context(), desktopBrowserBudget)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, driver)
	cmd.Cancel = func() error { return stopDesktopPixelDriver(cmd) }
	cmd.WaitDelay = 5 * time.Second
	var out desktopReportSink
	cmd.Stdin, cmd.Stdout = &input, &out
	// A nil Stderr connects the child to the null device. No raw error, URL, token,
	// process diagnostics or unvalidated report is ever written to test output.
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			t.Fatal("synthetic browser driver timed out or was cancelled")
		}
		if cmd.ProcessState != nil {
			t.Fatalf("synthetic browser driver exited: code=%d", cmd.ProcessState.ExitCode())
		}
		t.Fatal("synthetic browser driver did not start")
	}
	if out.overflow {
		t.Fatal("browser metrics exceeded the report size limit")
	}
	m, ok := decodeDesktopPixelMetrics(out.buf[:out.n])
	if !ok {
		t.Fatal("invalid browser metrics object")
	}
	if sender.active() == nil || receiver.active() != nil {
		t.Fatal("wrong launcher role after browser flow")
	}
	if m.preFrames != 0 || m.preCapture != 0 {
		t.Fatal("browser reported frames or capture before approval")
	}
	if m.patterns != 2 || m.presented <= 0 || m.decoded <= 0 || m.bytes <= 0 {
		t.Fatal("missing dynamic pixel or RTP evidence")
	}
	if m.firstPatternMs <= 0 || m.firstPatternMs > desktopBrowserBudget.Milliseconds() {
		t.Fatal("invalid first-pattern timing")
	}
	if !m.direct || !m.allStopped {
		t.Fatal("missing direct path or stop evidence")
	}
	if m.oldCode != 401 && m.oldCode != 403 && m.oldCode != 410 {
		t.Fatal("old credential did not expire")
	}
	t.Logf("PASS own-interface synthetic pixels: preFrames=%d preCapture=%d presented=%d decoded=%d bytes=%d firstPatternMs=%d patterns=%d direct=%t allStopped=%t oldCode=%d",
		m.preFrames, m.preCapture, m.presented, m.decoded, m.bytes, m.firstPatternMs, m.patterns, m.direct, m.allStopped, m.oldCode)
}
