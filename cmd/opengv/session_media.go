package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"log"
	"net"
	"runtime"
	"time"
	"unsafe"

	"opengv/internal/codec"
	"opengv/internal/desktopcore"
	"opengv/internal/media"
	"opengv/internal/proto"
)

// sessionPacketReader returns one datagram or typed media message. Its bytes
// are consumed before the next read and need not have independent storage.
type sessionPacketReader func(context.Context) ([]byte, error)

func datagramReader(conn *net.UDPConn) sessionPacketReader {
	// Read a full datagram: Windows can return WSAEMSGSIZE on truncation.
	buf := make([]byte, 65536)
	return func(context.Context) ([]byte, error) {
		n, err := conn.Read(buf)
		return buf[:n], err
	}
}

// The normal path never waits for this timer. Give an overtaken reference
// a short grace period, not another full frame interval (or the idle tick
// when the very last picture on a still desktop was the dependent).
const lanReorderGrace = 3 * time.Millisecond

const (
	liveQueueDepth   = 3
	liveWarmupWindow = 80 * time.Millisecond
)

// Opening the MFT alone does not initialize its output surfaces. The first
// Feed can still take 35–55ms. Cover 60ms plus one output setup frame,
// capped at sixteen, without delaying delivery to the decoder.
func (l *liveLink) queueCapacity(fps uint32) int {
	if l.decoderReady == nil {
		return liveQueueDepth
	}
	const warmMS = 60
	return max(liveQueueDepth, 1+int((min(fps, 240)*warmMS+999)/1000))
}

func (l *liveLink) readVideo(ctx context.Context, read sessionPacketReader, units chan sessionAccessUnit) error {
	warming := l.decoderReady != nil && cap(units) > liveQueueDepth
	canRelieve := warming && l.presenter != nil
	heldSince, heldID := l.receiver.ReferenceWaitStart(), l.receiver.ReferenceWaitID()
	var until time.Time
	for ctx.Err() == nil {
		packet, err := read(ctx)
		if err != nil {
			return fmt.Errorf("读取视频：%w", err)
		}
		if warming {
			now := time.Now()
			if until.IsZero() {
				until = now.Add(liveWarmupWindow)
			}
			l.receiver.QueueLimit = l.warmQueueLimit(now, until, len(units), cap(units))
			warming = l.receiver.QueueLimit > liveQueueDepth
		}
		// An earned steady lease can exceed the shrinking boot allowance.
		// Apply it even on the last warm packet: a one-packet AU gets no
		// second chance to retain its references. Never renew either lease.
		if canRelieve && len(units) >= liveQueueDepth-1 && (!warming || l.receiver.QueueLimit < sharedQueueDepth) {
			var limit int
			if l.presenter.allowGPU && !l.pressureReadback.Load() {
				limit = l.sharedQueueLimit(len(units))
			} else {
				limit = l.readbackQueueLimit(len(units))
			}
			if !warming || limit > l.receiver.QueueLimit {
				l.receiver.QueueLimit = limit
			}
		}
		valid, completed, evicted, dropped := desktopcore.PushAs(&l.receiver, packet, units, l.asSessionUnit)
		if canRelieve && !warming && completed && l.presenter.pipeline != nil {
			depth := len(units)
			sharing := l.presenter.allowGPU && !l.pressureReadback.Load()
			if sharing && l.receiver.QueueLimit > liveQueueDepth && depth > liveQueueDepth {
				p := l.presenter.pipeline
				p.mu.Lock()
				p.interval.SharedDepth = max(p.interval.SharedDepth, depth)
				p.mu.Unlock()
			} else if !sharing && depth > readbackRegular {
				p := l.presenter.pipeline
				p.mu.Lock()
				p.interval.SpikeDepth = max(p.interval.SpikeDepth, depth)
				p.mu.Unlock()
			}
		}
		if l.gapTimer != nil && (completed || evicted != 0) {
			// A stale completion must neither postpone the existing
			// deadline nor re-arm it after the decoder received it.
			if start, id := l.receiver.ReferenceWaitStart(), l.receiver.ReferenceWaitID(); start != heldSince || id != heldID {
				heldSince, heldID = start, id
				if start.IsZero() {
					l.holdStart = time.Time{}
					l.gapTimer.Stop()
				} else {
					l.holdStart = l.frameClock.Stamp(start)
					l.gapTimer.Reset(time.Until(start.Add(lanReorderGrace)))
				}
				if l.repair != nil {
					l.offerRepair(start)
				}
			}
		}
		if valid {
			l.bytes.Add(uint64(len(packet)))
		}
		if completed {
			l.completed.Add(1)
		}
		if evicted != 0 {
			l.lost.Add(evicted)
		}
		if dropped != 0 {
			if canRelieve && l.presenter.pipeline != nil && !until.IsZero() {
				l.presenter.pipeline.eviction(time.Since(until)+liveWarmupWindow, l.completed.Load(), l.receiver.QueueLimit, warming)
			}
			l.queueDrops.Add(dropped)
		}
	}
	return nil
}

// All native decoder operations, including path/recovery inspection, stay on
// the one worker that owns the Media Foundation apartment and borrowed frames.
type liveVideoDecoder interface {
	Feed([]byte)
	NextRawSized() (unsafe.Pointer, int, int, int, bool)
	Pop()
	Close()
	Path() string
	ErrCount() uint32
	TakeRecoveryRequest() bool
	RecoveryError() error
}

type directNV12Decoder interface {
	FeedInto(au, dst []byte, w, h int, timed bool) (bool, media.ReadbackTiming)
}

type openLiveDecoder func(w, h, fps int, preferD3D11 bool) (liveVideoDecoder, error)

// Check only empty AVC drains: an Annex B delimiter or parameter set alone
// has no picture to wait for. Ordinary non-IDR slices use NAL type 1.
func sessionHasNonIDRSlice(au []byte) bool {
	for i := 0; i+3 < len(au); i++ {
		if au[i] == 0 && au[i+1] == 0 && au[i+2] == 1 && au[i+3]&31 == 1 {
			return true
		}
	}
	return false
}

func (l *liveLink) decodeVideo(ctx context.Context, server proto.ServerInfo, units <-chan sessionAccessUnit, first chan<- struct{}, preferD3D11 bool) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// A viewer owns a decoder, not the simultaneous capture/encoder of this process.
	closeCOM, err := media.OpenCOM()
	if err != nil {
		return fmt.Errorf("初始化视频解码：%w", err)
	}
	defer closeCOM()
	if err = media.StartFoundation(); err != nil {
		return fmt.Errorf("初始化视频解码：%w", err)
	}
	defer media.StopFoundation()
	return l.decodeOnWorker(ctx, server, units, first, preferD3D11, func(w, h, fps int, prefer bool) (liveVideoDecoder, error) {
		return media.OpenDecoderPreferred(w, h, fps, prefer)
	})
}

// Recover a second, independent loss without freezing a healthy LAN
// stream for the rest of the 500 ms idle/rebuild retry interval. Never
// accelerate retries for an unanswered request, even if more P frames arrive.
const fastRecoveryPictures = 4

type liveKeyframeBudget struct {
	last, early time.Time
	pictures    int
}

func (b *liveKeyframeBudget) admit(l *liveLink, now time.Time, gap bool) bool {
	if elapsed := now.Sub(b.last); elapsed < liveDisplayIDRInterval {
		if !gap || b.pictures < fastRecoveryPictures || elapsed < 100*time.Millisecond ||
			now.Sub(b.early) < 2*time.Second || l.videoOnly || l.watchOnly || l.desktop != nil {
			return false
		}
		// Use only local route evidence and a recent measured round trip.
		// Do not consume a sample meant for the automatic quality controller.
		l.pingMu.Lock()
		age := now.Sub(l.lastPong)
		// A local pong can arrive in the same clock tick. Its timestamp
		// distinguishes a measured zero from a missing observation.
		fast := !l.lastPong.IsZero() && age >= 0 && age <= liveRTTFreshness && l.rtt >= 0 && l.rtt <= 35*time.Millisecond
		l.pingMu.Unlock()
		if !fast {
			return false
		}
		l.presenter.mu.Lock()
		local := classifyInitialQualityRoute(l.presenter.model.conn) == qualityLAN
		l.presenter.mu.Unlock()
		if !local {
			return false
		}
		b.early = now
	}
	b.last, b.pictures = now, 0
	return true
}

func (l *liveLink) decodeOnWorker(ctx context.Context, server proto.ServerInfo, units <-chan sessionAccessUnit, first chan<- struct{}, preferD3D11 bool, open openLiveDecoder) error {
	dec, err := open(int(server.Width), int(server.Height), int(server.FPS), preferD3D11)
	if err != nil {
		return fmt.Errorf("打开视频解码器：%w", err)
	}
	defer func() { dec.Close() }()
	if l.decoderReady != nil {
		close(l.decoderReady)
	}

	var lastPath string
	var lastW, lastH int
	reportPath := func(path string) {
		if path != lastPath {
			lastPath = path
			l.presenter.update(func(m *liveSessionModel) { m.conn.DecoderPath = path })
		}
	}
	reportPath("pending") // An open decoder or a GPU renderer is not output evidence.
	var gapDeadline <-chan time.Time
	if l.gapTimer != nil {
		gapDeadline = l.gapTimer.C
	}
	var recoveryTick <-chan time.Time
	if !l.videoOnly || preferD3D11 || l.codecMask != 0 {
		tick := time.NewTicker(liveDisplayIDRInterval)
		defer tick.Stop()
		recoveryTick = tick.C // Also recover when only one AU arrived on a static picture.
	}

	var order desktopcore.Order
	var requests liveKeyframeBudget
	shown := false
	active := l.initialDisplay
	var requestID uint32
	var transition *liveDisplayTransition
	deadline := time.NewTimer(liveDisplayAckTimeout)
	deadline.Stop()
	defer deadline.Stop()
	retry := time.NewTicker(liveDisplayIDRInterval)
	retry.Stop()
	defer retry.Stop()
	var wait, retryIDR <-chan time.Time
	settle := func() {
		transition = nil
		deadline.Stop()
		retry.Stop()
		wait, retryIDR = nil, nil
	}
	displayRequests := (<-chan int)(l.presenter.displayRequests)
	if l.videoOnly {
		displayRequests = nil // The viewer receives one approved display; no upstream channel.
	}
	var recoveryIDRPending bool
	var refresh desktopcore.IdleRefresh
	var tail liveTailProbe
	var waitingForPicture, fallbackSeen bool
	var buffered liveDecodeTail
	plan := l.newReadbackPlan(server, preferD3D11)
	shared := l.newSharedQueuePlan(server, preferD3D11)
	bootRemaining := 0
	if l.uhdColdBase > 0 {
		bootRemaining = cap(units)
	}
	trace := l.presenter.pipeline
	requestKeyframe := func(gap bool) error {
		l.uhdFirstKey.Store(false)
		shared.clear(l)
		l.clearReadbackRoom()
		if l.videoOnly || !requests.admit(l, time.Now(), gap && transition == nil) {
			if trace != nil && !l.videoOnly {
				trace.mu.Lock()
				trace.interval.Throttled++
				trace.mu.Unlock()
			}
			return nil // Video-only viewers wait for a periodic IDR.
		}
		if err := l.send(proto.CtrlKeyframe, nil); err != nil {
			return fmt.Errorf("请求视频关键帧：%w", err)
		}
		if trace != nil {
			trace.mu.Lock()
			trace.interval.IDRRequests++
			trace.mu.Unlock()
		}
		recoveryIDRPending = false
		return nil
	}
	openModern := l.openModern
	if openModern == nil {
		openModern = func(w, h, fps int, prefer bool, codec byte) (liveVideoDecoder, error) {
			return media.OpenModernDecoder(w, h, fps, prefer, codec)
		}
	}
	var current byte
	var failed bool
	var waiting time.Time
	width, height := int(server.Width), int(server.Height)
	fallback := func() error {
		if failed {
			return nil
		}
		failed = true
		l.uhdFirstKey.Store(false)
		shared.clear(l)
		buffered = liveDecodeTail{}
		l.clearReadbackRoom()
		waiting = time.Time{}
		order.Lost()
		waitingForPicture = true // the fallback IDR can itself be lost on a quiet desktop
		refresh = desktopcore.IdleRefresh{}
		requests.pictures = 0
		if err := l.send(proto.CtrlVideoAVC, nil); err != nil {
			return err
		}
		next, err := open(width, height, int(server.FPS), preferD3D11)
		if err != nil {
			return err
		}
		dec, current = next, 0
		reportPath("pending")
		return nil
	}
	checkRecovery := func() (bool, error) {
		// This may rebuild the MFT and clear its queue. Never call with a borrowed frame.
		if !waiting.IsZero() && time.Since(waiting) > 2*time.Second {
			return true, fallback()
		}
		rebuilt := dec.TakeRecoveryRequest()
		if current != 0 && (rebuilt || dec.RecoveryError() != nil) {
			return true, fallback()
		}
		if err := dec.RecoveryError(); err != nil {
			return rebuilt, fmt.Errorf("重建视频解码器：%w", err)
		}
		if !rebuilt && lastPath != "pending" && dec.Path() == "pending" {
			// A native stream change invalidates the previous surface evidence.
			// Keep the last picture, but wait for output on the new type.
			reportPath("pending")
		}
		if rebuilt {
			plan.proven = false
			requests.pictures = 0
			order.Lost() // Keep the sequence high-water mark; late IDRs remain stale.
			reportPath("pending")
			// The rebuilt decoder owns the outstanding request, including
			// any throttled gap that occurred before the rebuild.
			waitingForPicture = false
			buffered = liveDecodeTail{}
			recoveryIDRPending = !l.videoOnly
		}
		if recoveryIDRPending {
			// A recent loss/switch request may throttle this one. The idle tick
			// retries it without adding a control channel or requesting input.
			return rebuilt, requestKeyframe(false)
		}
		return rebuilt, nil
	}
	decodeUnit := func(u sessionAccessUnit, part readbackPart) error {
		if ctx.Err() != nil {
			return nil // Close releases a private copy if cancellation split a pair.
		}
		// Match the assembler even on AVC-only links: bytes inside a
		// foreign or malformed wrapper cannot establish an AVC reference.
		codec, key, body := proto.UnpackVideo(u.data)
		if len(body) == 0 || codec != 0 && (failed || codec&l.negotiatedCodecs() == 0) {
			return nil
		}
		u.data = body
		if transition != nil && !transition.started {
			// Do not advance sequence on a P-frame before the first IDR;
			// completed access units may arrive out of order.
			if !transition.accepts(u.id) || !key {
				return nil
			}
			transition.started = true
		}
		decode, needIDR := order.Accept(u.id, key)
		if trace != nil && (needIDR || decode && key) {
			trace.reference(needIDR)
		}
		if needIDR {
			// A preceding request may still be inside the rate limit.
			// Keep recovery armed even if no further packets arrive.
			waitingForPicture = true
			return requestKeyframe(true)
		}
		if !decode {
			return nil
		}
		var priorDebt uint64
		if key {
			// A second buffered picture, even an IDR, does not flush the
			// current transform. A codec replacement really does.
			if codec == current {
				priorDebt = buffered.unmatched
			}
			buffered = liveDecodeTail{}
			recoveryIDRPending = false
			if !shown && l.uhdColdBase > 0 && (shared.period != 0 || codec != 0) &&
				!failed && requestID == 0 && transition == nil {
				l.uhdFirstKey.Store(true)
			}
		}
		if current != codec {
			shared.clear(l)
			l.clearReadbackRoom()
			l.lastReadbackMerge.Store(nil)
			plan.proven = false
			requests.pictures = 0
			if !key {
				order.Lost()
				waitingForPicture = true
				return requestKeyframe(false)
			}
			if codec == 0 {
				next, err := open(width, height, int(server.FPS), preferD3D11)
				if err != nil {
					return err
				}
				dec = next
			} else {
				next, err := openModern(width, height, int(server.FPS), preferD3D11, codec)
				if err != nil {
					return fallback()
				}
				dec = next
			}
			current = codec
			waiting = time.Time{}
			reportPath("pending")
		}
		// Feeding a standalone delimiter can flush a delayed picture, but
		// cannot by itself produce one. Don't start a 2s AVC fallback timer
		// merely because the last operation on a still desktop was an AUD.
		if current != 0 && waiting.IsZero() && tailPicture(current, u.data) {
			waiting = time.Now()
		}
		gpu, _ := dec.(*media.Decoder)
		readbackOnly := l.pressureReadback.Load()
		if gpu != nil && l.presenter.allowGPU {
			gpu.ShareFrames(shown && !readbackOnly && !l.presenter.fallbackGPU.Load())
		}
		// System-memory AVC reports output failures without rebuilding.
		// Scope the counter to this Feed; a reopen or device fallback may
		// reset or advance it independently of the new reference chain.
		checkAVCErrors := current == 0 && lastPath != "d3d11"
		var beforeErrors uint32
		if checkAVCErrors {
			beforeErrors = dec.ErrCount()
		}
		startDecode := l.frameClock.Now()
		if trace != nil {
			trace.beginWorker(startDecode)
		}
		if shared.period != 0 && !u.reordered && u.held == 0 {
			shared.begin(l, startDecode, u.queuedAt)
		}
		result := media.ReadbackPlain
		var timing media.ReadbackTiming
		// Normally only reuse geometry from a validated output. The
		// very first UHD picture is always read back (even before sharing).
		// Its bounded loan is only a hint: native code must still prove
		// an exact visible layout and successful D3D11 Map to write it.
		var loan []byte
		var direct bool
		into, canWrite := dec.(directNV12Decoder)
		loanW, loanH := lastW, lastH
		initial := !shown && key && gpu != nil && !failed && l.uhdColdBase > 0 && l.uhdFirstKey.Load() &&
			width <= 4096 && height <= 2160 && requestID == 0 && part == readNormally
		if initial {
			loanW, loanH = width, height
		}
		if canWrite && transition == nil && (initial ||
			(part == readNormally || part == readNext && gpu != nil) && shown && lastPath == "d3d11" &&
				(readbackOnly || !l.presenter.allowGPU || l.presenter.fallbackGPU.Load())) {
			n, _ := sessionNV12Size(loanW, loanH)
			loan = l.presenter.reserveNV12(n)
		}
		if loan != nil && part == readNext {
			result, direct, timing = gpu.FinishReadbackInto(u.data, loan, lastW, lastH, trace != nil)
		} else if loan != nil {
			direct, timing = into.FeedInto(u.data, loan, loanW, loanH, trace != nil)
		} else if trace != nil && gpu != nil {
			result, timing = gpu.FeedTimed(u.data, part != readNormally, part == readHead)
		} else if part != readNormally {
			if driver, ok := dec.(pairDecoder); ok {
				result = driver.FeedReadbackPair(u.data, part == readHead)
			} else {
				dec.Feed(u.data)
			}
		} else {
			dec.Feed(u.data)
		}
		feedTime := max(0, l.frameClock.Now().Sub(startDecode))
		var outputs uint64
		var textureOutput bool
		defer func() {
			if loan != nil {
				l.presenter.discardNV12(loan)
			}
			merge := noMerge
			if bootRemaining > 0 {
				bootRemaining--
				if outputs == 1 && lastPath == "d3d11" && !waitingForPicture && !buffered.pending() &&
					!failed && !recoveryIDRPending && requestID == 0 && l.uhdFirstKey.Load() {
					l.uhdBootLast.Store(int64(time.Since(l.started)))
				}
			}
			if shared.period != 0 {
				valid := textureOutput && outputs == 1 && lastPath == "d3d11" && !failed &&
					transition == nil && !waitingForPicture && !recoveryIDRPending && !buffered.pending() &&
					lastW == int(server.Width) && lastH == int(server.Height)
				queued := len(units)
				shared.completed(l, server, startDecode, l.frameClock.Now().Sub(startDecode), queued, valid)
				if u.reordered || u.held != 0 {
					shared.progress = sharedRenderProgress{}
				} else if shared.starved(l, u.queuedAt, queued) {
					// Keep the MFT and its references. The current texture is
					// valid, so this is not a failed import needing a new IDR.
					shared.clear(l)
					shared = sharedQueuePlan{}
					l.pressureReadback.Store(true)
					plan = readbackBudget(l.started, server.FPS)
					plan.pressurePairs = true
					log.Print("OpenGV shared video stalled, switching to D3D11 NV12 readback")
				}
			}
			if plan.minAge != 0 && !textureOutput {
				// The next AU can start only after the drain and handoff.
				// Keep these costs out of the separate Feed measurement.
				finished := l.frameClock.Now()
				active := current == 0 || current == proto.AV1 && finished.Before(plan.until) && lastW == int(server.Width) && lastH == int(server.Height)
				// After a renderer stall all three codecs can earn the
				// ordinary, expiring allowance through actual output.
				if readbackOnly {
					active = lastW == int(server.Width) && lastH == int(server.Height)
				}
				eligible := lastPath == "d3d11" && active && !failed && transition == nil &&
					requests.pictures >= fastRecoveryPictures && !waitingForPicture && !recoveryIDRPending && !buffered.pending()
				arrival := u.queuedAt
				if u.reordered || u.held != 0 {
					arrival = time.Time{}
				}
				merge = plan.completed(l, server, part, result, outputs, arrival, finished, eligible, len(units))
			}
			l.decodeStats.recordFeed(outputs, feedTime, u, startDecode, merge)
			if trace != nil {
				trace.record(feedTime, max(0, trace.clock.Now().Sub(startDecode)), timing)
			}
		}()
		if result == media.ReadbackAborted {
			plan = readbackPlan{} // inspect recovery and drain any valid new-format output
			l.lastReadbackMerge.Store(nil)
			l.clearReadbackRoom()
		}
		if rebuilt, err := checkRecovery(); rebuilt || err != nil {
			return err
		}
		if !direct && loan != nil {
			l.presenter.discardNV12(loan)
			loan = nil // allow the ordinary drain to reuse it immediately
		}
		if result == media.ReadbackHeld {
			return nil // no borrowed output; the successor is already in hand
		}
		for ctx.Err() == nil {
			var texture liveFrame
			if direct {
				texture.w, texture.h, texture.pix = loanW, loanH, loan
			} else if gpu != nil && l.presenter.allowGPU {
				texture.handle, texture.textureID, texture.w, texture.h = gpu.TakeTexture()
			}
			var ptr unsafe.Pointer
			w, h, n, ok := texture.w, texture.h, 0, true
			if !texture.hasImage() {
				ptr, w, h, n, ok = dec.NextRawSized()
			}
			if !ok {
				break
			}
			if want, valid := sessionNV12Size(w, h); !valid || !texture.hasImage() && (ptr == nil || n != want) {
				texture.release()
				dec.Pop()
				return fmt.Errorf("视频解码器输出了暂未支持的 NV12 布局：%d × %d，%d 字节", w, h, n)
			}
			var committed *liveDisplayCommit
			if transition != nil {
				r := transition.reply
				if w != int(r.Width) || h != int(r.Height) {
					texture.release()
					dec.Pop()
					return fmt.Errorf("切屏后的画面尺寸与被控端回执不一致：%d × %d", w, h)
				}
				active = int(r.Index)
				committed = &liveDisplayCommit{index: active, id: r.ID}
				if r.Status == proto.DisplaySwitchRestored {
					committed.notice = "切换失败，已恢复原显示屏"
					if transition.request.Tier != 0 {
						committed.notice = "传输分辨率调整失败，已恢复原画质"
					}
				}
				settle()
			}
			path := dec.Path() // Native evidence for validated NV12, never the bitmap backend.
			textureOutput = texture.handle != 0
			lastW, lastH = w, h
			waiting = time.Time{}
			outputs++
			tail = liveTailProbe{}
			if texture.handle == 0 && l.presenter.fallbackGPU.Load() {
				fallbackSeen = true
			}
			var handingOff time.Time
			if trace != nil {
				handingOff = trace.clock.Now()
			}
			if texture.hasImage() {
				l.presenter.deliver(texture, committed)
			} else {
				l.presenter.frame(w, h, unsafe.Slice((*byte)(ptr), n), committed)
			}
			if trace != nil {
				trace.elapsed(&trace.handoff, handingOff)
			}
			if direct {
				loan, direct = nil, false // first picture was not queued
			} else {
				dec.Pop()
			}
			reportPath(path)
			if !shown {
				if path != "d3d11" {
					l.uhdFirstKey.Store(false)
				}
				shown = true
				l.firstWidth, l.firstHeight = w, h
				close(first)
			}
		}
		if checkAVCErrors && dec.ErrCount() != beforeErrors {
			// A delayed picture drained above may predate the failure.
			// Keep it, but don't trust the reference or renew idle retries.
			order.Lost()
			requests.pictures = 0
			buffered = liveDecodeTail{}
			if waitingForPicture {
				return nil // Failed replacement: the existing idle budget owns retries.
			}
			waitingForPicture = true
			return requestKeyframe(false)
		}
		if outputs != 0 {
			waitingForPicture = false
			refresh = desktopcore.IdleRefresh{}
			// A single drain can produce buffered pictures. Count distinct
			// submissions yielding validated output, not the number of pops.
			if requests.pictures < fastRecoveryPictures {
				requests.pictures++
			}
		} else if key {
			// An accepted but buffered IDR is not a successful refresh.
			waitingForPicture = true
		}
		if !l.videoOnly && (!waitingForPicture || key || buffered.unmatched != 0) {
			// A pending first key can emerge on a later P submission.
			// Keep the count provisional until the first validated surface;
			// never infer a delayed picture from a sparse software transform.
			track := outputs == 0 && (part == readHead ||
				(lastPath == "d3d11" || lastPath == "pending" && preferD3D11) &&
					!l.watchOnly && (l.desktop == nil && l.repair != nil && l.repair.enabled.Load() ||
					l.desktop != nil && l.publicVideo.Load() != 0))
			if key {
				if track && result == media.ReadbackPlain {
					buffered.unmatched = priorDebt + 1 // waitingForPicture owns the initial retry
				}
			} else {
				if outputs > 0 && lastPath != "d3d11" {
					buffered.unmatched = 0
				}
				buffered.drain(result, outputs, track, current, u.data)
			}
		}
		return nil
	}
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return nil
		case idx := <-displayRequests:
			l.clearReadbackRoom()
			if transition != nil {
				continue // one request may be in flight
			}
			var tier uint32
			if idx == active {
				l.presenter.mu.Lock()
				tier = l.presenter.model.stream.pending
				l.presenter.mu.Unlock()
			}
			if !shown || idx == active && tier == 0 || idx < 0 || idx >= l.displayCount {
				l.presenter.update(func(m *liveSessionModel) {
					if m.stream.pending != 0 {
						m.stream.finish(false, time.Now())
					}
					m.displaySettled("")
				})
				continue
			}
			shared.clear(l)
			// A request is not a decoder switch. Clear proof immediately,
			// without resetting the request number or refilling pair credits.
			plan.recent, plan.quietSince, plan.proven = time.Time{}, time.Time{}, false
			l.lastReadbackMerge.Store(nil)
			l.uhdFirstKey.Store(false)
			requestID++
			if requestID == 0 {
				requestID++
			}
			// Send releases on the old display before ordering a switch on the same control stream.
			if tier == 0 && l.input != nil {
				if err := l.input.beforeDisplay(ctx); err != nil {
					return err
				}
			}
			req := proto.DisplaySwitchRequest{ID: requestID, Index: uint32(idx), Tier: tier}
			typ, wire := uint32(proto.CtrlDisplaySwitch), req.Marshal()
			if tier != 0 {
				typ, wire = proto.CtrlStreamSize, req.MarshalStreamSize()
			}
			if err := l.send(typ, wire); err != nil {
				if tier != 0 {
					return fmt.Errorf("发送传输分辨率请求：%w", err)
				}
				return fmt.Errorf("发送切屏请求：%w", err)
			}
			requests.pictures = 0
			tail = liveTailProbe{}
			l.hostTail.Store(nil)
			transition = &liveDisplayTransition{request: req}
			deadline.Reset(liveDisplayAckTimeout)
			wait = deadline.C
		case r := <-l.displayResults:
			if transition == nil {
				continue
			}
			ok, err := transition.acknowledge(r, active, l.displayCount)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			prior := transition
			from := order.Last() + 1
			if r.Status == proto.DisplaySwitchRejected {
				settle()
				l.presenter.update(func(m *liveSessionModel) {
					if prior.request.Tier != 0 {
						m.stream.finish(false, time.Now())
						m.displaySettled("被控端未调整传输分辨率，已保留原画面")
					} else {
						m.displaySettled("被控端未切换显示屏，已保留原画面")
					}
				})
			} else {
				// An applied or restored display opens a new decoder. Its
				// dimensions and cadence need not match the original offer.
				plan, shared = readbackPlan{}, sharedQueuePlan{}
				// Reopen resets the process-wide MFT and output queue on this worker.
				next, err := open(int(r.Width), int(r.Height), int(server.FPS), preferD3D11)
				if err != nil {
					return fmt.Errorf("打开切屏后的视频解码器：%w", err)
				}
				dec = next
				current = 0
				waiting = time.Time{}
				width, height = int(r.Width), int(r.Height)
				reportPath("pending")
				recoveryIDRPending, waitingForPicture = false, false
				buffered = liveDecodeTail{}
				refresh = desktopcore.IdleRefresh{}
				from = r.FirstFrame
				order.BeginAt(from)
				l.hostTail.Store(nil)
				deadline.Reset(liveDisplayFrameTimeout)
				retry.Reset(liveDisplayIDRInterval)
				retryIDR = retry.C
			}
			for _, u := range prior.replay(from) {
				if err := decodeUnit(u, readNormally); err != nil {
					return err
				}
			}
		case <-wait:
			if transition.request.Tier != 0 && transition.reply.ID == 0 {
				// A resize cannot change the physical input target. Drop the
				// unbound tail, keep the displayed frame, and require a fresh
				// IDR. Never infer success from a changed size or late reply.
				// Physical switches retain their stricter timeout below.
				for _, u := range transition.tail {
					if int16(u.id-order.Last()) > 0 {
						order.BeginAt(u.id + 1)
					}
				}
				settle()
				l.presenter.update(func(m *liveSessionModel) { m.streamSizeTimedOut() })
				order.Lost()
				waiting = time.Time{}
				waitingForPicture = true
				buffered, refresh, tail = liveDecodeTail{}, desktopcore.IdleRefresh{}, liveTailProbe{}
				l.hostTail.Store(nil)
				if err := requestKeyframe(false); err != nil {
					return err
				}
				continue
			}
			if transition.reply.ID == 0 {
				return fmt.Errorf("未收到切屏结果，会话已结束，请重新连接")
			}
			if transition.request.Tier != 0 {
				return fmt.Errorf("调整传输分辨率后未收到有效画面，请重新连接")
			}
			return fmt.Errorf("等待切屏后的首帧超时，会话已结束，请重新连接")
		case <-gapDeadline:
			// A later completion may already be queued. Never flush the
			// decoder here: a late fragment can still repair the chain.
			if shown && !waitingForPicture && transition == nil && len(units) == 0 {
				if err := requestKeyframe(true); err != nil {
					return err
				}
			}
		case now := <-recoveryTick:
			rebuilt, err := checkRecovery()
			if err != nil {
				return err
			}
			// The modern codec watchdog and display-switch timers own their
			// recovery. A video-only account must never send control packets.
			if rebuilt || l.videoOnly || transition != nil || !waiting.IsZero() {
				continue
			}
			if !fallbackSeen && l.presenter.fallbackGPU.Load() {
				fallbackSeen, waitingForPicture = true, true
			}
			// Leave queued successors and the decoder's reference chain intact.
			idleP := !buffered.since.IsZero() && len(units) == 0 && now.Sub(buffered.since) >= liveDisplayIDRInterval
			// A completely lost final picture leaves no UDP fragment to
			// detect. Confirm an unchanged local and host watermark first.
			tailLost := tail.missing(now, l.hostTail.Load(), order.Last(), shown && len(units) == 0)
			// A tick just inside the send throttle must not consume a retry.
			if time.Since(requests.last) >= liveDisplayIDRInterval && refresh.Due(&l.receiver, !shown || waitingForPicture || idleP || tailLost) {
				if err := requestKeyframe(false); err != nil {
					return err
				}
			}
		case <-retryIDR:
			if err := requestKeyframe(false); err != nil {
				return err
			}
		case u := <-units:
			if transition != nil && transition.reply.ID == 0 {
				transition.remember(u)
				continue
			}
			// Forced AV1 may use the cold budget. For modern codecs only
			// automatic fallback can use steady credits. Never pair an
			// unconfirmed size or a decoder with an outstanding picture.
			if plan.minAge > 0 && len(units) >= liveQueueDepth-1 && shown && !failed &&
				(current == 0 || (current == proto.AV1 || current == proto.HEVC && plan.pressurePairs) &&
					l.negotiatedCodecs()&current != 0 && requests.pictures >= 2 && buffered.unmatched == 0 &&
					lastW == int(server.Width) && lastH == int(server.Height)) &&
				lastPath == "d3d11" && transition == nil && len(displayRequests) == 0 &&
				!waitingForPicture && !recoveryIDRPending && !buffered.pending() &&
				u.id == order.Last()+1 && l.checkReadbackSettings(server) {
				// Prove the chain without advancing it. The real order is still
				// checked on each submission, including any intervening rebuild.
				probe := order
				_, capable := dec.(pairDecoder)
				if ok, _ := probe.Accept(u.id, false); capable && ok {
					if err := plan.dispatch(l.frameClock.Now(), u, units, requests, current, decodeUnit); err != nil {
						return err
					}
					continue
				}
			}
			if err := decodeUnit(u, readNormally); err != nil {
				return err
			}
		}
	}
	return nil
}

// Audio is optional for the viewer. A missing playback device does not abort
// the video session. The renderer and its COM apartment share one OS thread.
func playSessionAudio(ctx context.Context, read sessionPacketReader, p *livePresenter) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	closeCOM, err := media.OpenCOM()
	if err != nil {
		log.Printf("audio disabled: %v", err)
		return
	}
	defer closeCOM()
	renderer, err := media.OpenRenderer()
	if err != nil {
		log.Printf("audio disabled: %v", err)
		return
	}
	defer renderer.Close()
	decoder := codec.NewDecoder()
	pcm := make([]int16, codec.BlockSamples*2)
	var last uint16
	seen := false
	defer func() {
		if seen {
			p.update(func(m *liveSessionModel) { m.audioReady = false })
		}
	}()
	for ctx.Err() == nil {
		buf, err := read(ctx)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("audio ended: %v", err)
			}
			return
		}
		if len(buf) != 6+codec.PacketSize || binary.LittleEndian.Uint16(buf) != proto.AudioMagic ||
			binary.LittleEndian.Uint16(buf[4:]) != codec.PacketSize {
			continue
		}
		seq := binary.LittleEndian.Uint16(buf[2:])
		if seen && int16(seq-last) <= 0 {
			continue
		}
		if frames := decoder.DecodePacket(buf[6:], pcm); frames > 0 {
			if !seen {
				p.update(func(m *liveSessionModel) { m.audioReady = true })
			}
			last, seen = seq, true
			if !p.audioMuted.Load() {
				renderer.Write(pcm[:frames*2], 20)
			}
		}
	}
}
