package host

import (
	"opengv/internal/proto"
	"opengv/internal/winapi"
)

// sessionInputOps lets tests observe cleanup without sending keys or changing
// the cursor on the physical desktop. It is fixed before the session starts.
type sessionInputOps struct {
	setRect  func(l, t, r, b int)
	absolute func(x, y int)
	relative func(dx, dy int)
	observe  func(x, y, w, h int) winapi.HiddenPointer
	clip     func(on bool, l, t, r, b int)
	key      func(vk, scan int, down, extended bool)
	text     func(text string)
	button   func(button int, down bool)
	rejected func() int
}

var nativeSessionInput = sessionInputOps{
	setRect:  winapi.SetRect,
	absolute: winapi.MouseAbs,
	relative: winapi.MouseRel,
	observe:  winapi.ObservePointer,
	clip:     winapi.ClipCursor,
	key:      winapi.Key,
	text:     winapi.KeyText,
	button:   winapi.MouseButton,
	rejected: winapi.InputRejected,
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

// The native counter is a process-wide LONG. Read it only around an admitted
// operation under inputMu; unsigned subtraction handles a 32-bit wrap.
func (ops *sessionInputOps) rejectedCount() uint32 {
	if ops.rejected == nil {
		return 0
	}
	return uint32(ops.rejected())
}

func (s *session) recordInputRejections(before uint32) {
	delta := s.inputAPI().rejectedCount() - before
	if delta == 0 {
		return
	}
	if s.inputRejected == 0 {
		log.Printf("Windows 未完整接受输入（本次有 %d 批 SendInput 未全部写入）。仅凭返回值无法确定原因，可能与目标窗口权限有关。", delta)
	}
	s.inputRejected += uint64(delta)
}

// Pause input while the local user reviews the additional window permission.
// Keep display geometry updates active so a concurrent switch cannot leave
// stale coordinates behind after the prompt is dismissed.
func (s *session) canInjectLocked() bool {
	return s.inputAllowedLocked() && (s.apps == nil || !s.apps.prompt)
}

func (s *session) applyInput(e proto.InputEvent) {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	if s.canInjectLocked() {
		s.changeInputOwner(proto.WindowStream{})
		s.videoInput.Store(true) // wake capture before an admitted event changes pixels
		rejected := s.inputRejected
		before := s.inputAPI().rejectedCount()
		s.inject(e)
		s.recordInputRejections(before)
		if s.smartMouse && e.Type == proto.InMouseAbs && validDesktopInput(e) && s.inputRejected == rejected {
			s.mouseTarget = e
		}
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
	if !s.canInjectLocked() {
		return
	}
	s.injectTextLocked(text)
}

// The caller holds inputMu and has admitted the specific input source. A
// window commit must never fall back to the unrestricted desktop text route.
func (s *session) injectTextLocked(text string) {
	s.videoInput.Store(true)
	input := s.inputAPI()
	before := input.rejectedCount()
	input.text(text)
	s.recordInputRejections(before)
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
	before := s.inputAPI().rejectedCount()
	if n := s.releaseAll(); n > 0 {
		s.recordInputRejections(before)
		log.Printf("input_release_all count=%d", n)
	}
}

func (s *session) finishStreaming(closeTransport, waitWorkers func()) {
	s.stopInput()
	s.stop.Store(true)
	closeTransport() // wake pending writes before joining the media workers
	waitWorkers()
}
