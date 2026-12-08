package host

import (
	"opengv/internal/proto"
	"opengv/internal/winapi"
)

// sessionInputOps lets tests observe cleanup without sending keys or changing
// the cursor on the physical desktop. It is fixed before the session starts.
type sessionInputOps struct {
	setRect func(l, t, r, b int)
	clip    func(on bool, l, t, r, b int)
	key     func(vk, scan int, down, extended bool)
	text    func(text string)
	button  func(button int, down bool)
}

var nativeSessionInput = sessionInputOps{
	setRect: winapi.SetRect,
	clip:    winapi.ClipCursor,
	key:     winapi.Key,
	text:    winapi.KeyText,
	button:  winapi.MouseButton,
}

func (s *session) inputAPI() *sessionInputOps {
	if s.inputOps != nil {
		return s.inputOps
	}
	return &nativeSessionInput
}

// Check the terminal signals as well as the gate: queued input or a late
// display switch must not wait for the watcher goroutine to observe closure.
func (s *session) inputAllowedLocked() bool {
	if s.watchOnly || s.inputStopped {
		return false
	}
	select {
	case <-s.inputLocalDone:
		return false
	case <-s.inputPeerDone:
		return false
	default:
		return true
	}
}

func (s *session) applyInput(e proto.InputEvent) {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	if s.inputAllowedLocked() {
		s.videoInput.Store(true) // wake capture before an admitted event changes pixels
		s.inject(e)
	}
}

// typeText injects text that has no InputEvent shape. It shares the input gate
// with applyInput: a watch-only session, or one that already stopped taking
// input, must not type anything. Text bypasses the key whitelist on purpose:
// that whitelist describes virtual-key codes, while a text payload carries the
// characters the client could not express as key codes at all.
func (s *session) typeText(text string) {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	if !s.inputAllowedLocked() {
		return
	}
	s.videoInput.Store(true)
	s.inputAPI().text(text)
}

// Release as soon as the local decision or typed peer becomes terminal, even
// if a control write or a native media worker has not finished. Joining the
// watcher keeps all final input effects within this session's capture lease.
func (s *session) watchInputStop() func() {
	if s.watchOnly || (s.inputLocalDone == nil && s.inputPeerDone == nil) {
		return func() {}
	}
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-s.inputLocalDone:
		case <-s.inputPeerDone:
		case <-quit:
			return
		}
		s.stopInput()
	}()
	return func() {
		close(quit)
		<-done
	}
}

func (s *session) stopInput() {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	if s.watchOnly || s.inputStopped {
		return
	}
	s.inputStopped = true
	if s.mouseRelative {
		s.mouseRelative = false
		s.inputAPI().clip(false, 0, 0, 0, 0)
	}
	if n := s.releaseAll(); n > 0 {
		log.Printf("input_release_all count=%d", n)
	}
}

func (s *session) finishStreaming(closeTransport, waitWorkers func()) {
	s.stopInput()
	s.stop.Store(true)
	closeTransport() // wake pending writes before joining the media workers
	waitWorkers()
}
