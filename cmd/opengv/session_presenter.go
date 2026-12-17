package main

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"opengv/internal/desktopui"
	"opengv/internal/keymap"
	"opengv/internal/power"
	"opengv/internal/proto"
)

type liveSessionModel struct {
	ratesAt, hostTimingAfter      time.Time
	peerName, displayName, status string
	conn                          desktopui.SessionConnection
	stats                         desktopui.SessionStats
	ended, audioReady, videoReady bool
	displays                      []string // immutable after negotiation
	displayIndex                  int
	displaySwitchV1, displayBusy  bool
	appWindowsV1, limitedAssist   bool
	clipboardLimit                int // positive UTF-8 budget only after scope is known
	smartMouse                    bool
	relativeDisplay               int // one-based; zero means free pointer
	relativeUntil                 time.Time
	displayNotice                 string
	displayNoticeUntil            time.Time
	quality                       liveQualityState
	// privacy is what the host confirmed, not what the panel asked for.
	privacy bool
}

type liveFrame struct {
	mark      *loopbackFrame
	handle    uintptr
	textureID uint64
	w, h      int
	pix       []byte
}

func (f liveFrame) hasImage() bool { return f.pix != nil || f.handle != 0 }

func (f liveFrame) release() {
	if f.handle != 0 {
		syscall.CloseHandle(syscall.Handle(f.handle))
	}
}

// livePresenter separates the main thread from the decoder. There is at most
// one pending UI callback: a slower renderer consumes the latest frame, not
// a growing queue of older ones. The presented backing slice is returned by
// apply only after the bitmap has stopped referring to it.
type livePresenter struct {
	pipeline         *loopbackPipeline // set before starting playback workers; nil outside synthetic probes
	presented        atomic.Uint64
	presentGaps      livePresentGaps
	allowGPU         bool
	fallbackGPU      atomic.Bool
	drawn            atomic.Uint64
	apps             *appWorkspace
	audioMuted       atomic.Bool // UI sets it; the audio thread owns the renderer.
	qualityRequests  chan proto.QualityChange
	settingsRequests chan proto.QualitySettings
	displayRequests  chan int      // main thread produces; decode worker owns transitions
	readWindowHz     func() uint32 // immutable, captures this window’s HWND; queried only on automatic control
	mu               sync.Mutex
	closed, queued   bool
	minimized        bool // Defer ordinary desktop frames, not model changes.
	modelDirty       bool
	frameWithModel   bool // First frame, resize or display commit; sticky across replacements.
	applyVideo       func(liveFrame, int) []byte
	model            liveSessionModel
	pending          liveFrame
	frameW, frameH   int
	spare            [2][]byte // retired UI frame and superseded pending frame
	schedule         func(func())
	postApp          func(func())      // Optional UI dispatch without refreshing the parent desktop.
	scheduleVideo    func(func() bool) // Optional UI-thread paint-only mailbox; see build-video.ps1.
	apply            func(liveSessionModel, liveFrame) []byte
	// control forwards interaction switches to the live transport once it exists.
	// The UI thread reads it through sendControl, so the handoff uses the mutex.
	control func(typ uint32, data []byte) error
	// toolControl is sendTool: tool payloads travel with the blob prefix on both
	// transports, unlike the interaction switches above.
	toolControl func(typ uint32, data []byte) error
	// term, ports and files belong to the optional tool windows; nil until one
	// opens.
	term  *terminalState
	ports *portMapHub
	files *fileWindow
	// input is the sender queue, nil in a watching session. Key mapping lives
	// there because the rewrite must happen after a key is encoded and before it
	// is queued, in the same order the user pressed it.
	input *liveInputQueue
	// autoTool is the tool requested by --tool. setToolControl consumes it once
	// the control channel exists, so a reconnect never reopens a closed window.
	autoTool string
	// Published together: even a full off/on cycle between polls changes
	// the epoch and establishes a new baseline for both directions.
	clipEpoch atomic.Pointer[clipboardEpoch]
	clipOwner uintptr // session HWND, captured before starting its workers
	// pendingPower is the action asked for and not yet answered. A result only
	// reports acceptance, so the notice must name what was actually requested.
	pendingPower         atomic.Uint32
	submitted, coalesced uint64
}

// setControl publishes the transport to the UI thread. It is called once, before
// any control can be requested.
func (p *livePresenter) setControl(fn func(uint32, []byte) error) {
	p.mu.Lock()
	p.control = fn
	p.mu.Unlock()
}

// sendControl reports whether the switch reached the transport. The panel keeps
// the peer's confirmation authoritative, so a false return is not an error state.
func (p *livePresenter) sendControl(typ uint32, data []byte) bool {
	p.mu.Lock()
	fn := p.control
	p.mu.Unlock()
	if fn == nil {
		return false
	}
	return fn(typ, data) == nil
}

// setKeymap replaces the mapping the sender applies. The queue holds it under
// its own lock, so this is safe from the UI thread at any time.
func (p *livePresenter) setKeymap(t keymap.Table) {
	if p.input != nil {
		p.input.setKeymap(t)
	}
}

// requestPower asks the host to restart or shut down. The action is recorded
// before it goes on the wire so the result can name it; if the switch never left
// this process the host cannot answer, so the action is cleared and the failure
// is reported instead of leaving the panel waiting.
func (p *livePresenter) requestPower(a power.Action) bool {
	p.pendingPower.Store(uint32(a))
	if p.sendControl(proto.CtrlPowerAction, proto.U32(uint32(a))) {
		return true
	}
	p.pendingPower.Store(0)
	p.update(func(m *liveSessionModel) {
		m.status = a.Label() + "请求没有发出：控制通道尚未就绪"
	})
	return false
}

func (p *livePresenter) update(fn func(*liveSessionModel)) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	fn(&p.model)
	p.afterChangeLocked()
}

// requestDisplay is non-blocking and keeps the selected monitor unchanged
// until the decoder has pixels from the new stream.
func (p *livePresenter) requestDisplay(index int) bool {
	p.mu.Lock()
	m := &p.model
	if p.closed || m.ended || !m.videoReady || !m.displaySwitchV1 || m.displayBusy ||
		index < 0 || index >= len(m.displays) || index == m.displayIndex {
		p.mu.Unlock()
		return false
	}
	select {
	case p.displayRequests <- index:
		m.quality.pendingSource = qualitySourceReport{}
		m.displayBusy, m.displayNotice = true, "正在切换显示屏…"
		m.relativeDisplay, m.relativeUntil = 0, time.Time{}
		m.displayNoticeUntil = time.Time{}
		p.afterChangeLocked()
		return true
	default:
		p.mu.Unlock()
		return false
	}
}

func (m *liveSessionModel) mouseDeadline() time.Time {
	if !m.smartMouse || !m.videoReady || m.displayBusy || m.relativeDisplay != m.displayIndex+1 || m.ended {
		return time.Time{}
	}
	return m.relativeUntil
}

func (m *liveSessionModel) displaySettled(notice string) {
	m.displayBusy, m.displayNotice = false, notice
	m.quality.pendingSource = qualitySourceReport{}
	m.displayNoticeUntil = time.Time{}
	if notice != "" {
		m.displayNoticeUntil = time.Now().Add(5 * time.Second)
	}
}

// frame copies out of the decoder's borrowed buffer before its next Pop.
// The new monitor's label, resolution and pixels occupy the same UI update.
func (p *livePresenter) frame(w, h int, pix []byte, commit *liveDisplayCommit) {
	n, ok := sessionNV12Size(w, h)
	if !ok || n != len(pix) {
		return
	}
	buf := p.reserveNV12(n)
	if buf == nil {
		return
	}
	copy(buf, pix)
	p.deliver(liveFrame{w: w, h: h, pix: buf}, commit)
}

// The worker exclusively owns the returned slice until deliver or discard.
// Never lend pending or displayed pixels, even if the window is minimized.
// No UI lock is held during allocation, native decoding or the copy.
func (p *livePresenter) reserveNV12(n int) []byte {
	p.mu.Lock()
	if p.closed || p.model.ended || n <= 0 {
		p.mu.Unlock()
		return nil
	}
	buf := p.spare[0]
	p.spare[0], p.spare[1] = p.spare[1], nil
	p.mu.Unlock()
	if cap(buf) < n {
		buf = make([]byte, n)
	}
	return buf[:n]
}

func (p *livePresenter) discardNV12(buf []byte) {
	p.mu.Lock()
	p.recycleLocked(buf)
	p.mu.Unlock()
}

// deliver takes ownership of either a copied NV12 frame or a shared handle.
func (p *livePresenter) deliver(f liveFrame, commit *liveDisplayCommit) {
	if t := p.pipeline; t != nil {
		f.mark = &loopbackFrame{pipeline: t, queued: t.clock.Now()}
	}
	w, h := f.w, f.h
	p.mu.Lock()
	if p.closed || p.model.ended {
		p.mu.Unlock()
		f.release()
		return
	}
	first := !p.model.videoReady
	if first {
		// Sharing is deliberately disabled until this first verified
		// picture. If coalesced it cannot excuse a later NV12 fallback.
		if f.mark != nil && p.allowGPU && !p.fallbackGPU.Load() && f.handle == 0 {
			f.mark.initial = true
		}
		p.model.videoReady, p.model.status = true, ""
	}
	if commit != nil && commit.index >= 0 && commit.index < len(p.model.displays) {
		p.model.displayIndex = commit.index
		p.model.displayName = p.model.displays[commit.index]
		p.model.commitSource(commit.id, w, h)
		p.model.displaySettled(commit.notice)
	}
	resized := p.frameW != w || p.frameH != h
	if resized {
		p.frameW, p.frameH = w, h
		p.model.stats.Resolution = fmt.Sprintf("%d × %d", w, h)
	}
	if first || resized || commit != nil {
		p.tryInitialQualityLocked()
		p.modelDirty, p.frameWithModel = true, true
	}
	if p.pending.hasImage() {
		if !p.minimized {
			p.coalesced++ // Deliberately parked frames are not UI backlog.
		}
		p.pending.release()
		p.recycleLocked(p.pending.pix)
	}
	p.pending = f
	p.postLocked()
}

// Keep decoding and replacing pending even when minimized. A still desktop
// may send nothing after restore, so wake the same mailbox without waiting
// for another frame or duplicating a callback already in flight.
func (p *livePresenter) setMinimized(minimized bool) {
	p.mu.Lock()
	if p.closed || p.minimized == minimized {
		p.mu.Unlock()
		return
	}
	p.minimized = minimized
	if p.readWindowHz != nil {
		p.invalidateQualityWindowLocked()
	}
	p.presentGaps.reset() // Never measure an interval across a visibility change.
	p.postLocked()
}

func (p *livePresenter) afterChangeLocked() {
	p.modelDirty = true
	p.postLocked()
}

func (p *livePresenter) needsFlushLocked() bool {
	return p.modelDirty || !p.minimized && p.pending.hasImage()
}

// Even an asynchronous window post can stall in the native wake call.
// Keep it off the decoder's OS thread. Only the notification crosses this
// channel: frames stay in pending, and flush still runs on the UI thread.
func videoNotifications(ctx context.Context, workers *sync.WaitGroup, post func(func() bool)) func(func() bool) {
	wake := make(chan func() bool, 1)
	workers.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case drain := <-wake:
				if ctx.Err() != nil {
					return
				}
				post(drain)
			}
		}
	})
	return func(drain func() bool) {
		// queued stays true until flush runs. Even if the UI drains
		// before post returns, there can be only one more wake.
		select {
		case wake <- drain:
		case <-ctx.Done():
		}
	}
}

// Always unlock before posting: a test scheduler can drain synchronously.
func (p *livePresenter) postLocked() {
	if p.queued || !p.needsFlushLocked() {
		p.mu.Unlock()
		return
	}
	p.queued = true
	post := p.scheduleVideo
	p.mu.Unlock()
	if post != nil {
		post(p.flush)
	} else {
		p.schedule(func() { p.flush() })
	}
}

// flush reports whether the already mounted video element is the only thing
// that changed. An intervening model update always wins, even on a busy UI.
func (p *livePresenter) flush() bool {
	p.mu.Lock()
	p.queued = false
	// The window may have been minimized after a video post.
	if p.closed || !p.needsFlushLocked() {
		p.mu.Unlock()
		return false
	}
	// A stats or control update must not consume the last parked image.
	// Disconnect still hands pending to apply for release, never presentation.
	var next liveFrame
	if !p.minimized || p.frameWithModel || p.model.ended {
		next, p.pending = p.pending, liveFrame{}
	}
	index := p.model.displayIndex
	submit := next.hasImage() && !p.model.ended
	videoOnly := submit && !p.modelDirty && p.applyVideo != nil
	var model liveSessionModel
	if !videoOnly {
		model = p.model
	}
	p.modelDirty, p.frameWithModel = false, false
	p.mu.Unlock()

	var old []byte
	if videoOnly {
		old = p.applyVideo(next, index)
	} else {
		old = p.apply(model, next)
	}
	if old != nil || submit {
		p.mu.Lock()
		if submit {
			p.submitted++ // Bitmap update only; this is not a monitor scan-out.
		}
		p.recycleLocked(old)
		p.mu.Unlock()
	}
	return videoOnly
}

func (p *livePresenter) recycleLocked(buf []byte) {
	if p.closed || cap(buf) == 0 {
		return
	}
	// Alternating between one and two frames per UI tick can retire
	// two buffers before the next Pop. Keep both without growing a queue.
	if cap(buf) > cap(p.spare[0]) {
		buf, p.spare[0] = p.spare[0], buf[:0]
	}
	if cap(buf) > cap(p.spare[1]) {
		p.spare[1] = buf[:0]
	}
}

func (p *livePresenter) frameCounts() (submitted, coalesced uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.submitted, p.coalesced
}

// close is called from the UI thread, like flush. Already queued callbacks
// and late worker updates then become no-ops.
func (p *livePresenter) close() {
	p.mu.Lock()
	p.closed = true
	p.pending.release()
	p.pending, p.spare = liveFrame{}, [2][]byte{}
	p.mu.Unlock()
}
