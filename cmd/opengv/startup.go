package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Only fixed phase identifiers are recorded. Never persist arguments, paths,
// account data, error strings, panic values, or session logs here.
type startupTrace struct {
	start              time.Time
	mu                 sync.Mutex
	events             chan string
	flushed            chan struct{}
	phase              string
	frame, shown, done bool
	timer              *time.Timer
}

func beginStartup() *startupTrace {
	dir, _ := os.UserCacheDir()
	return beginStartupIn(dir)
}

func beginStartupIn(dir string) *startupTrace {
	s := &startupTrace{start: time.Now(), events: make(chan string, 64), flushed: make(chan struct{})}
	go s.writeTrace(dir)
	s.mark("start")
	return s
}

// Keep even slow or unavailable profile storage off the UI and watchdog paths.
func (s *startupTrace) writeTrace(dir string) {
	defer close(s.flushed)
	var file *os.File
	if dir != "" {
		dir = filepath.Join(dir, "OpenGV")
		if os.MkdirAll(dir, 0700) == nil {
			path := filepath.Join(dir, "startup.log")
			if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && info.Size() >= 256<<10 {
				_ = os.Rename(path, path+".previous")
			}
			if info, err := os.Lstat(path); os.IsNotExist(err) || err == nil && info.Mode().IsRegular() {
				file, _ = os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
			}
		}
	}
	if file == nil {
		return
	}
	defer file.Close()
	for line := range s.events {
		_, _ = file.WriteString(line)
	}
}

func (s *startupTrace) record(phase string) {
	// One launch has fewer than 24 fixed events. Never wait for disk.
	select {
	case s.events <- fmt.Sprintf("%s pid=%d +%dms %s\n", time.Now().UTC().Format(time.RFC3339Nano), os.Getpid(), time.Since(s.start).Milliseconds(), phase):
	default:
	}
}

func (s *startupTrace) mark(phase string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done {
		return
	}
	s.phase = phase
	s.record(phase)
	if phase == "first-frame" {
		s.frame = true
	}
	if phase == "shown" {
		s.shown = true
	}
	if s.frame && s.shown {
		s.finishLocked("ready")
	}
}

func (s *startupTrace) finishLocked(reason string) {
	if s.done {
		return
	}
	s.done = true
	if s.timer != nil {
		s.timer.Stop()
	}
	s.record(reason)
	close(s.events)
}

func (s *startupTrace) finish(reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finishLocked(reason)
}

func (s *startupTrace) watch(delay time.Duration, notify func(string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done {
		return
	}
	s.timer = time.AfterFunc(delay, func() {
		s.mu.Lock()
		if s.done {
			s.mu.Unlock()
			return
		}
		phase := s.phase
		s.record("slow-at-" + phase)
		s.mu.Unlock()
		notify(fmt.Sprintf("启动超过 %d 秒，尚未完成首屏显示。请勿反复启动。阶段：%s", int(delay.Seconds()), phase))
	})
}

func (s *startupTrace) fail(reason string) {
	s.mu.Lock()
	if s.done {
		s.mu.Unlock()
		return
	}
	phase := s.phase
	s.finishLocked("failed-" + reason)
	s.mu.Unlock()
	s.flush()
	startupNotice("主窗口未能正常启动。阶段：" + phase + "，错误：" + reason)
}

func (s *startupTrace) flush() {
	select {
	case <-s.flushed:
	case <-time.After(250 * time.Millisecond):
	}
}

func (s *startupTrace) end() {
	defer s.flush()
	if v := recover(); v != nil {
		s.fail("panic")
		panic(v)
	}
	s.finish("exit")
}
