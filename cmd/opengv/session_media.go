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
	"opengv/internal/mediapref"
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

func (l *liveLink) readVideo(ctx context.Context, read sessionPacketReader, units chan sessionAccessUnit) error {
	for ctx.Err() == nil {
		packet, err := read(ctx)
		if err != nil {
			return fmt.Errorf("读取视频：%w", err)
		}
		valid, completed, evicted, dropped := desktopcore.PushAs(&l.receiver, packet, units, asSessionUnit)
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
	TakeRecoveryRequest() bool
	RecoveryError() error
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

func (l *liveLink) decodeVideo(ctx context.Context, server proto.ServerInfo, units <-chan sessionAccessUnit, first chan<- struct{}) error {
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
	preferD3D11 := mediapref.PreferHardwareDecode() // Snapshot once, including all display changes.
	return l.decodeOnWorker(ctx, server, units, first, preferD3D11, func(w, h, fps int, prefer bool) (liveVideoDecoder, error) {
		return media.OpenDecoderPreferred(w, h, fps, prefer)
	})
}

func (l *liveLink) decodeOnWorker(ctx context.Context, server proto.ServerInfo, units <-chan sessionAccessUnit, first chan<- struct{}, preferD3D11 bool, open openLiveDecoder) error {
	dec, err := open(int(server.Width), int(server.Height), int(server.FPS), preferD3D11)
	if err != nil {
		return fmt.Errorf("打开视频解码器：%w", err)
	}
	defer func() { dec.Close() }()

	var lastPath string
	reportPath := func(path string) {
		if path != lastPath {
			lastPath = path
			l.presenter.update(func(m *liveSessionModel) { m.conn.DecoderPath = path })
		}
	}
	reportPath("pending") // An open decoder or a GPU renderer is not output evidence.
	var recoveryTick <-chan time.Time
	if !l.videoOnly || preferD3D11 || l.codecMask != 0 {
		tick := time.NewTicker(liveDisplayIDRInterval)
		defer tick.Stop()
		recoveryTick = tick.C // Also recover when only one AU arrived on a static picture.
	}

	var order desktopcore.Order
	var requested time.Time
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
	var waitingForPicture, fallbackSeen bool
	var bufferedP time.Time
	requestKeyframe := func() error {
		if l.videoOnly {
			return nil // Recover at the sender’s next periodic IDR.
		}
		if time.Since(requested) < liveDisplayIDRInterval {
			return nil
		}
		requested = time.Now()
		if err := l.send(proto.CtrlKeyframe, nil); err != nil {
			return fmt.Errorf("请求视频关键帧：%w", err)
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
		waiting = time.Time{}
		order.Lost()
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
			order.Lost() // Keep the sequence high-water mark; late IDRs remain stale.
			reportPath("pending")
			// The rebuilt decoder owns the outstanding request, including
			// any throttled gap that occurred before the rebuild.
			waitingForPicture = false
			bufferedP = time.Time{}
			recoveryIDRPending = !l.videoOnly
		}
		if recoveryIDRPending {
			// A recent loss/switch request may throttle this one. The idle tick
			// retries it without adding a control channel or requesting input.
			return rebuilt, requestKeyframe()
		}
		return rebuilt, nil
	}
	decodeUnit := func(u sessionAccessUnit) error {
		key := false
		var codec byte
		if l.codecMask != 0 {
			codec, key, u.data = proto.UnpackVideo(u.data)
			if len(u.data) == 0 || codec != 0 && (failed || codec&l.codecMask == 0) {
				return nil
			}
		} else {
			key = sessionHasIDR(u.data)
		}
		if transition != nil && !transition.started {
			// Do not advance sequence on a P-frame before the first IDR;
			// completed access units may arrive out of order.
			if !transition.accepts(u.id) || !key {
				return nil
			}
			transition.started = true
		}
		decode, needIDR := order.Accept(u.id, key)
		if needIDR {
			// A preceding request may still be inside the rate limit.
			// Keep recovery armed even if no further packets arrive.
			waitingForPicture = true
			return requestKeyframe()
		}
		if !decode {
			return nil
		}
		if key {
			recoveryIDRPending = false
			bufferedP = time.Time{}
		}
		if current != codec {
			if !key {
				order.Lost()
				waitingForPicture = true
				return requestKeyframe()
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
		if current != 0 && waiting.IsZero() {
			waiting = time.Now()
		}
		gpu, _ := dec.(*media.Decoder)
		if gpu != nil && l.presenter.allowGPU {
			gpu.ShareFrames(shown && !l.presenter.fallbackGPU.Load())
		}
		startDecode := time.Now()
		dec.Feed(u.data)
		feedTime := time.Since(startDecode)
		var outputs uint64
		defer func() { l.decodeStats.add(outputs, feedTime) }()
		if rebuilt, err := checkRecovery(); rebuilt || err != nil {
			return err
		}
		// An accepted keyframe can be buffered without yielding pixels.
		// Do not mistake that for a successful refresh on a still desktop.
		if key {
			waitingForPicture = true
		}
		for ctx.Err() == nil {
			var texture liveFrame
			if gpu != nil && l.presenter.allowGPU {
				texture.handle, texture.textureID, texture.w, texture.h = gpu.TakeTexture()
			}
			var ptr unsafe.Pointer
			w, h, n, ok := texture.w, texture.h, 0, true
			if texture.handle == 0 {
				ptr, w, h, n, ok = dec.NextRawSized()
			}
			if !ok {
				break
			}
			if want, valid := sessionNV12Size(w, h); !valid || texture.handle == 0 && (ptr == nil || n != want) {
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
				committed = &liveDisplayCommit{index: active}
				if r.Status == proto.DisplaySwitchRestored {
					committed.notice = "切换失败，已恢复原显示屏"
				}
				settle()
			}
			path := dec.Path() // Native evidence for validated NV12, never the bitmap backend.
			waiting = time.Time{}
			outputs++
			waitingForPicture = false
			refresh = desktopcore.IdleRefresh{}
			if texture.handle == 0 && l.presenter.fallbackGPU.Load() {
				fallbackSeen = true
			}
			if texture.handle != 0 {
				l.presenter.deliver(texture, committed)
			} else {
				l.presenter.frame(w, h, unsafe.Slice((*byte)(ptr), n), committed)
			}
			dec.Pop()
			reportPath(path)
			if !shown {
				shown = true
				close(first)
				log.Printf("OpenGV first decoded frame: %d × %d", w, h)
			}
		}
		if outputs != 0 {
			bufferedP = time.Time{}
		} else if current == 0 && !waitingForPicture && !l.videoOnly && sessionHasNonIDRSlice(u.data) {
			// A dependent picture may legitimately be buffered until the next
			// input. Restart the quiet interval, not the idle retry budget.
			bufferedP = time.Now()
		}
		return nil
	}
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return nil
		case idx := <-displayRequests:
			if transition != nil {
				continue // one request may be in flight
			}
			if !shown || idx == active || idx < 0 || idx >= l.displayCount {
				l.presenter.update(func(m *liveSessionModel) { m.displaySettled("") })
				continue
			}
			requestID++
			if requestID == 0 {
				requestID++
			}
			// Send releases on the old display before ordering a switch on the same control stream.
			if l.input != nil {
				if err := l.input.beforeDisplay(ctx); err != nil {
					return err
				}
			}
			req := proto.DisplaySwitchRequest{ID: requestID, Index: uint32(idx)}
			if err := l.send(proto.CtrlDisplaySwitch, req.Marshal()); err != nil {
				return fmt.Errorf("发送切屏请求：%w", err)
			}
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
				l.presenter.update(func(m *liveSessionModel) { m.displaySettled("被控端未切换显示屏，已保留原画面") })
			} else {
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
				bufferedP = time.Time{}
				refresh = desktopcore.IdleRefresh{}
				from = r.FirstFrame
				order.BeginAt(from)
				deadline.Reset(liveDisplayFrameTimeout)
				retry.Reset(liveDisplayIDRInterval)
				retryIDR = retry.C
			}
			for _, u := range prior.replay(from) {
				if err := decodeUnit(u); err != nil {
					return err
				}
			}
		case <-wait:
			if transition.reply.ID == 0 {
				return fmt.Errorf("未收到切屏结果，会话已结束，请重新连接")
			}
			return fmt.Errorf("等待切屏后的首帧超时，会话已结束，请重新连接")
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
			idleP := !bufferedP.IsZero() && len(units) == 0 && now.Sub(bufferedP) >= liveDisplayIDRInterval
			// A tick just inside the send throttle must not consume a retry.
			if time.Since(requested) >= liveDisplayIDRInterval && refresh.Due(&l.receiver, !shown || waitingForPicture || idleP) {
				if err := requestKeyframe(); err != nil {
					return err
				}
			}
		case <-retryIDR:
			if err := requestKeyframe(); err != nil {
				return err
			}
		case u := <-units:
			if transition != nil && transition.reply.ID == 0 {
				transition.remember(u)
				continue
			}
			if err := decodeUnit(u); err != nil {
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
