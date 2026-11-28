package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"

	"opengv/internal/desktopui"
)

type sessionEndReason string

const sessionEndFirstFrameTimeout sessionEndReason = "first_frame_timeout"

// The private stdout stream carries no endpoint, credentials, or peer text.
type sessionEvent struct {
	Event   string           `json:"event"`
	HWND    uintptr          `json:"hwnd,omitempty"`
	Preview []byte           `json:"preview,omitempty"` // Optional one-shot image, directory sessions only.
	Reason  sessionEndReason `json:"reason,omitempty"`  // Fixed local terminal category; no error text.
}

type sessionReporter struct {
	out              io.Writer // Set before starting the UI and worker; never changed.
	mu               sync.Mutex
	sentReady, ended bool
}

func (s *sessionReporter) ready(hwnd uintptr) { s.readyFrame(hwnd, nil) }

func (s *sessionReporter) readyFrame(hwnd uintptr, preview []byte) {
	if s.out == nil || hwnd == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ended && !s.sentReady {
		s.sentReady = true
		_ = json.NewEncoder(s.out).Encode(sessionEvent{Event: "ready", HWND: hwnd, Preview: preview})
	}
}

func (s *sessionReporter) end() { s.finish("") }

func (s *sessionReporter) finish(reason sessionEndReason) {
	if s.out == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ended {
		s.ended = true
		if s.sentReady || reason.notice() == "" {
			reason = ""
		}
		_ = json.NewEncoder(s.out).Encode(sessionEvent{Event: "ended", Reason: reason})
	}
}

type sessionRecord struct {
	pid     int
	process *os.Process
	hwnd    uintptr
	closing bool
}

type sessionRegistry struct {
	mu      sync.Mutex
	byAddr  map[string]*sessionRecord
	changed func() // Set before the first start; invoked without mu, on a worker.

	ownerPID    func(uintptr) int
	showWindow  func(uintptr) error
	closeWindow func(uintptr) error
}

func newSessionRegistry() *sessionRegistry {
	return &sessionRegistry{
		byAddr:      make(map[string]*sessionRecord),
		ownerPID:    sessionWindowPID,
		showWindow:  showSessionWindow,
		closeWindow: closeSessionWindow,
	}
}

func sessionEndpointKey(addr string) (string, error) {
	addr, err := normalizeSessionAddress(addr)
	if err != nil {
		return "", err
	}
	host, port, _ := net.SplitHostPort(addr)
	if ip, err := netip.ParseAddr(host); err == nil {
		host = ip.String() // Preserves the case-sensitive IPv6 zone.
	} else {
		host = strings.ToLower(host)
	}
	return net.JoinHostPort(host, port), nil
}

// start is exclusively for normal (non-watch, non-legacy) OpenGV control.
func (r *sessionRegistry) start(addr string, cmd *exec.Cmd, err error) error {
	if err != nil {
		return err
	}
	key, err := sessionEndpointKey(addr)
	if err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byAddr[key] != nil {
		return fmt.Errorf("地址 %s 已有会话正在连接或已打开", key)
	}
	if err := prepareReportedSessionCommand(key, cmd); err != nil {
		return err
	}
	// An explicit pipe permits Wait to observe the child's exit independently
	// of the reader; a descendant keeping stdout open cannot retain the entry.
	read, write, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("读取会话状态：%w", err)
	}
	cmd.Stdout, cmd.Stderr = write, os.Stderr
	err = cmd.Start()
	_ = write.Close()
	if err != nil {
		_ = read.Close()
		return fmt.Errorf("打开会话客户端：%w", err)
	}
	rec := &sessionRecord{pid: cmd.Process.Pid, process: cmd.Process}
	r.byAddr[key] = rec
	go r.readEvents(key, rec, read)
	go func() {
		err := cmd.Wait()
		_ = read.Close()
		r.finish(key, rec)
		if err != nil {
			log.Printf("会话进程退出：%v", err)
		}
	}()
	return nil
}

func (r *sessionRegistry) readEvents(key string, rec *sessionRecord, reader io.Reader) {
	readSessionEvents(reader, func(ev sessionEvent) { r.applyEvent(key, rec, ev) })
}

// LAN and assistance retain the small, lifecycle-only record format.
func readSessionEvents(reader io.Reader, apply func(sessionEvent)) {
	readWindowRecords(reader, false, apply)
}

// Only the parent that launched a same-account directory session opts into the
// larger first-frame record. Oversized lines are drained without growing memory.
func readWindowRecords(reader io.Reader, directory bool, apply func(sessionEvent)) {
	// ReadSlice bounds each record and keeps draining even if a dependency
	// writes an oversized, unrelated line to stdout.
	const lifecycleLimit = 256
	limit := lifecycleLimit
	if directory {
		limit = 4*((detailPreviewBytes+2)/3) + 96
	}
	stream := bufio.NewReaderSize(reader, limit)
	oversized := false
	for {
		line, err := stream.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			oversized = true
			continue
		}
		if err != nil {
			return
		}
		if !oversized {
			var ev sessionEvent
			if json.Unmarshal(line, &ev) == nil {
				if len(ev.Preview) == 0 {
					if len(line) <= lifecycleLimit {
						apply(ev)
					}
				} else if directory && ev.Event == "ready" && ev.HWND != 0 && len(ev.Preview) <= detailPreviewBytes {
					apply(ev)
				}
			}
		}
		oversized = false
	}
}

func (r *sessionRegistry) applyEvent(key string, rec *sessionRecord, ev sessionEvent) {
	switch ev.Event {
	case "ready":
		r.mu.Lock()
		ready := r.byAddr[key] == rec && rec.hwnd == 0 && r.withWindow(rec, ev.HWND, nil) == nil
		if ready {
			rec.hwnd = ev.HWND
		}
		r.mu.Unlock()
		if ready {
			r.notifyChanged()
		}
	case "ended":
		if ev.HWND == 0 {
			r.finish(key, rec)
		}
	}
}

// An ended event is sent after the child has finished tearing down its live
// session. Its error window may stay open, but that child can no longer connect.
// On a crash, Wait clears the entry instead. Neither can clear a replacement.
func (r *sessionRegistry) finish(key string, rec *sessionRecord) {
	r.mu.Lock()
	current := r.byAddr[key] == rec
	if current {
		delete(r.byAddr, key)
	}
	r.mu.Unlock()
	if current {
		r.notifyChanged()
	}
}

func (r *sessionRegistry) active(addr string) bool {
	key, err := sessionEndpointKey(addr)
	if err != nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	rec := r.byAddr[key]
	return rec != nil && rec.hwnd != 0
}

// switchableWindows snapshots only ready LAN control children. Never resolve a
// delayed click by address alone: a new session may already own that address.
func (r *sessionRegistry) switchableWindows() []desktopui.LANSessionWindow {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []desktopui.LANSessionWindow
	for addr, rec := range r.byAddr {
		if rec.hwnd == 0 || rec.closing {
			continue
		}
		out = append(out, desktopui.LANSessionWindow{Address: addr, Show: func() error {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.byAddr[addr] != rec || rec.closing || rec.hwnd == 0 {
				return fmt.Errorf("原会话窗口已结束或正在关闭")
			}
			return r.withWindow(rec, rec.hwnd, r.showWindow)
		}})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Address < out[j].Address })
	return out
}

func (r *sessionRegistry) show(addr string) error       { return r.windowAction(addr, false) }
func (r *sessionRegistry) disconnect(addr string) error { return r.windowAction(addr, true) }

func (r *sessionRegistry) windowAction(addr string, close bool) error {
	key, err := sessionEndpointKey(addr)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	rec := r.byAddr[key]
	if rec == nil {
		return fmt.Errorf("地址 %s 没有既有会话", key)
	}
	if rec.hwnd == 0 {
		return fmt.Errorf("会话窗口尚未准备好")
	}
	if rec.closing {
		if close {
			return nil
		}
		return fmt.Errorf("会话窗口正在关闭")
	}
	if close {
		if err := r.withWindow(rec, rec.hwnd, r.closeWindow); err != nil {
			return err
		}
		rec.closing = true
		return nil
	}
	return r.withWindow(rec, rec.hwnd, r.showWindow)
}

func (r *sessionRegistry) withWindow(rec *sessionRecord, hwnd uintptr, action func(uintptr) error) error {
	return rec.withOwnedWindow(hwnd, r.ownerPID, action)
}

// Hold the original process handle across both HWND ownership verification and use.
func (rec *sessionRecord) withOwnedWindow(hwnd uintptr, owner func(uintptr) int, action func(uintptr) error) error {
	return withSessionProcess(rec.process, func() error {
		if hwnd == 0 || rec.pid <= 0 || owner(hwnd) != rec.pid {
			return fmt.Errorf("会话窗口无效或进程不匹配")
		}
		if action != nil {
			return action(hwnd)
		}
		return nil
	})
}

func (r *sessionRegistry) notifyChanged() {
	if r.changed != nil {
		r.changed()
	}
}
