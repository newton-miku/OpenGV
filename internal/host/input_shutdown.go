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
	wheel    func(delta int)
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
	wheel:    winapi.MouseWheel,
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
	if s.watchOnly || s.inputStopped || s.stop.Load() || (s.h != nil && s.h.closing.Load()) {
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

func (s *session) inputAccepted(before uint32) bool {
	delta := s.inputAPI().rejectedCount() - before
	if delta == 0 {
		return true
	}
	if s.inputRejected == 0 {
		log.Printf("Windows 未完整接受输入（本次有 %d 批 SendInput 未全部写入）。仅凭返回值无法确定原因，可能与目标窗口权限有关。", delta)
	}
	s.inputRejected += uint64(delta)
	return false
}

// Pause input while the local user reviews the additional window permission.
// Keep display geometry updates active so a concurrent switch cannot leave
// stale coordinates behind after the prompt is dismissed.
func (s *session) canInjectLocked() bool {
	return s.inputAllowedLocked() && !s.extraPrompt && (s.apps == nil || !s.apps.prompt)
}

func (s *session) applyInput(e proto.InputEvent) {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	if !s.canInjectLocked() {
		return
	}
	if s.inputOwner != (proto.WindowStream{}) {
		s.changeInputOwner(proto.WindowStream{})
		if !s.canInjectLocked() {
			return
		}
	}
	s.videoInput.Store(true) // wake capture before an admitted event changes pixels
	rejected := s.inputRejected
	s.inject(e)
	if s.smartMouse && e.Type == proto.InMouseAbs && validDesktopInput(e) && s.inputRejected == rejected {
		s.mouseTarget = e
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
	// Unlike a desktop click, a delayed text commit has no target. It must
	// not change ownership or type into a foreground independent window.
	if !s.canInjectLocked() || s.inputOwner != (proto.WindowStream{}) {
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
	s.inputAccepted(before)
}

// Release as soon as the host, local decision or peer becomes terminal, even
// if a control write or a native media worker has not finished. Joining the
// watcher keeps all final input effects within this session's capture lease.
func (s *session) watchInputStop() func() {
	var hostDone <-chan struct{}
	if s.h != nil {
		hostDone = s.h.done
	}
	if s.watchOnly || (s.inputLocalDone == nil && s.inputPeerDone == nil && hostDone == nil) {
		return func() {}
	}
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-s.inputLocalDone:
		case <-s.inputPeerDone:
		case <-hostDone:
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
	s.inputOwner = proto.WindowStream{}
	if s.mouseRelative {
		s.mouseRelative = false
		s.inputAPI().clip(false, 0, 0, 0, 0)
	}
	rejected := s.inputRejected
	if n := s.releaseAll(); n > 0 {
		// The capture lease ends here. Even a failed final release cannot
		// be retried by a late blur against a new session or local input.
		if s.inputRejected != rejected {
			s.heldMu.Lock()
			clear(s.heldKey)
			clear(s.heldBtn)
			s.heldMu.Unlock()
		}
		log.Printf("input_release_all count=%d rejected=%d", n, s.inputRejected-rejected)
	}
}

func (s *session) finishStreaming(closeTransport, waitWorkers func()) {
	s.stop.Store(true)
	s.stopInput()
	closeTransport() // wake pending writes before joining the media workers
	waitWorkers()
}
