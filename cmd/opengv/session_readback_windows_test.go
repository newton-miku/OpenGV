package main

import (
	"slices"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"

	"opengv/internal/media"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

// Only the negotiated stream is UHD. One byte of a tiny Go-owned NV12
// buffer identifies each picture all the way through the presenter's copy.
func readbackServer() proto.ServerInfo {
	return proto.ServerInfo{Width: 3840, Height: 2160, FPS: 144}
}

func readbackBurst(first uint16, tags string) []sessionAccessUnit {
	// Old enough for two frames even at 119 Hz, so queue age cannot
	// hide a regression in the frame-rate admission check.
	queued := time.Now().Add(-20 * time.Millisecond)
	units := make([]sessionAccessUnit, len(tags))
	for i := range len(tags) {
		nal, slice := byte(0x41), 0xe0|(byte(i)&15)<<1 // first_mb=0, P, PPS 0, four-bit frame_num
		if i == 0 {
			nal, slice = 0x65, 0xb8 // IDR
		}
		units[i] = sessionAccessUnit{id: first + uint16(i), queuedAt: queued, data: []byte{0, 0, 1, nal, slice, 0x2a, tags[i]}}
	}
	return units
}

type readbackReply struct {
	result  media.ReadbackResult
	pixels  string // scripted drain for restored or new-format pictures
	delay   time.Duration
	rebuild bool
}

type readbackDecoder struct {
	*memoryDecoder
	head, next     readbackReply
	calls          []string
	shown, more    string
	private        bool
	firstFeedDelay time.Duration
}

func newReadbackDecoder() *readbackDecoder {
	return &readbackDecoder{memoryDecoder: decoderSample(4, 4, "d3d11")}
}

func (d *readbackDecoder) submit(au []byte, phase string, reply readbackReply) media.ReadbackResult {
	if d.ready || d.borrowed {
		panic("submitted another AU before draining NV12")
	}
	if d.feeds == 0 {
		reply.delay = d.firstFeedDelay
	}
	tag := string(au[len(au)-1:])
	d.calls = append(d.calls, phase+tag)
	if reply.result == media.ReadbackPlain || reply.result == media.ReadbackReplaced {
		reply.pixels = tag
	}
	d.memoryDecoder.Feed(au)
	d.private = reply.result == media.ReadbackHeld
	d.ready = len(reply.pixels) > 0
	if d.ready {
		d.pix[0], d.more = reply.pixels[0], reply.pixels[1:]
	}
	if reply.rebuild {
		d.rebuild.Store(true)
	}
	time.Sleep(reply.delay) // only synctest time; the worker is still inside Feed
	return reply.result
}

func (d *readbackDecoder) Feed(au []byte) {
	d.submit(au, "", readbackReply{result: media.ReadbackPlain})
}

func (d *readbackDecoder) FeedReadbackPair(au []byte, deferCurrent bool) media.ReadbackResult {
	if deferCurrent {
		return d.submit(au, "head:", d.head)
	}
	return d.submit(au, "next:", d.next)
}

func (d *readbackDecoder) NextRawSized() (unsafe.Pointer, int, int, int, bool) {
	if d.private {
		panic("attempted to drain a private readback")
	}
	return d.memoryDecoder.NextRawSized()
}

func (d *readbackDecoder) Pop() {
	d.memoryDecoder.Pop()
	if len(d.more) > 0 {
		d.pix[0], d.more, d.ready = d.more[0], d.more[1:], true
	}
}

func (d *readbackDecoder) setup(l *liveLink) {
	l.decoderReady = make(chan struct{})
	l.presenter.apply = func(_ liveSessionModel, f liveFrame) []byte {
		if f.pix != nil {
			d.shown += string(f.pix[:1])
		}
		return nil
	}
}

func (d *readbackDecoder) open(int, int, int, bool) (liveVideoDecoder, error) { return d, nil }

func readbackQueue(units []sessionAccessUnit) chan sessionAccessUnit {
	q := make(chan sessionAccessUnit, len(units))
	for _, u := range units {
		q <- u
	}
	return q
}

func (d *readbackDecoder) start(units []sessionAccessUnit) *decodeRig {
	return startDecodeRigForServer(readbackServer(), readbackQueue(units), false, false, true, d.open, d.setup)
}

func (d *readbackDecoder) check(t *testing.T, r *decodeRig, calls []string, shown string, merged uint64) liveDecoderDelays {
	t.Helper()
	select {
	case err := <-r.done:
		t.Fatalf("decoder exited before cancellation: %v", err)
	default:
	}
	total, _, sample := r.link.decodeStats.sample()
	submitted, coalesced := r.link.presenter.frameCounts()
	if len(r.units) != 0 || !slices.Equal(d.calls, calls) || d.feeds != len(calls) {
		t.Fatalf("feeds=%v remaining=%d; want %v once each", d.calls, len(r.units), calls)
	}
	if d.borrowed || d.ready || d.more != "" {
		t.Fatal("undrained NV12 output")
	}
	if d.shown != shown || d.pops != len(shown) || total != uint64(len(shown)) || submitted != total || coalesced != 0 || sample.merged != merged {
		t.Fatalf("pictures=%q pops=%d decoded=%d submitted=%d coalesced=%d merged=%d; want %q merged=%d", d.shown, d.pops, total, submitted, coalesced, sample.merged, shown, merged)
	}
	if again, _, idle := r.link.decodeStats.sample(); again != total || idle.merged != 0 || idle.count != 0 {
		t.Fatalf("second sample: decoded=%d delays=%+v", again, idle)
	}
	return sample
}

func TestSessionReadbackWarmupResults(t *testing.T) {
	held := readbackReply{result: media.ReadbackHeld}
	for _, tc := range []struct {
		name       string
		head, next readbackReply
		shown      string
		merged     uint64
		refresh    int
	}{
		{"replaced", held, readbackReply{result: media.ReadbackReplaced}, "IB", 1, 0},
		{"plain", readbackReply{result: media.ReadbackPlain}, readbackReply{result: media.ReadbackPlain}, "IAB", 0, 0},
		{"plain after hold", held, readbackReply{result: media.ReadbackPlain}, "IB", 0, 0},
		{"tail", held, readbackReply{result: media.ReadbackTail, pixels: "A"}, "IA", 0, 3},
		{"both", held, readbackReply{result: media.ReadbackBoth, pixels: "AB"}, "IAB", 0, 3},
		{"aborted with new output", held, readbackReply{result: media.ReadbackAborted, pixels: "B"}, "IB", 0, 3},
		{"aborted without output", held, readbackReply{result: media.ReadbackAborted}, "I", 0, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := newReadbackDecoder()
				d.head, d.next = tc.head, tc.next
				// A/B span 65535 -> 0. A late and a duplicate AU supply
				// pressure without masking an uncertain last picture.
				units := readbackBurst(65534, "IABxy")
				units[3].id, units[4].id = 65535, 0
				r := d.start(units)
				defer r.cancel()
				r.checkPath(t, "d3d11", true)
				sample := d.check(t, r, []string{"I", "head:A", "next:B"}, tc.shown, tc.merged)
				if sample.count != 3 {
					t.Fatalf("queue samples=%d, want one for each submitted AU", sample.count)
				}
				r.wire.keyframesOnly(t, 0)
				decoderTicks(1)
				r.wire.keyframesOnly(t, min(1, tc.refresh))
				decoderTicks(8)
				r.wire.keyframesOnly(t, tc.refresh)
				if len(d.calls) != 3 || d.shown != tc.shown {
					t.Fatal("idle recovery replayed a picture")
				}
			})
		})
	}
}

// A pair is only a request. A driver may buffer A instead of returning
// Held, emit A on B, and stay one picture behind on ordinary submissions.
type bufferedPairDecoder struct {
	*readbackDecoder
	catchUp bool
}

func (d *bufferedPairDecoder) FeedReadbackPair(au []byte, head bool) media.ReadbackResult {
	result := d.readbackDecoder.FeedReadbackPair(au, head)
	if head {
		d.ready = false
	} else {
		d.pix[0] = 'A'
		if d.catchUp {
			d.more = "B"
		}
	}
	return result
}

func (d *bufferedPairDecoder) Feed(au []byte) {
	d.readbackDecoder.Feed(au)
	if !d.catchUp && d.pix[0] == 'C' {
		d.pix[0] = 'B'
	}
}

func TestSessionReadbackBufferedPair(t *testing.T) {
	for _, catchUp := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			d := &bufferedPairDecoder{newReadbackDecoder(), catchUp}
			open := func(int, int, int, bool) (liveVideoDecoder, error) { return d, nil }
			units := readbackBurst(65534, "IABCx")
			units[4].id = units[2].id // pressure without another opportunity to drain
			r := startDecodeRigForServer(readbackServer(), readbackQueue(units), false, false, true, open, d.setup)
			defer r.cancel()
			want, refresh := "IAB", 1
			if catchUp {
				want, refresh = "IABC", 0
			}
			d.check(t, r, []string{"I", "head:A", "next:B", "C"}, want, 0)
			r.wire.keyframesOnly(t, 0)
			decoderTicks(1)
			r.wire.keyframesOnly(t, refresh)
			r.units <- readbackBurst(2, "K")[0]
			synctest.Wait()
			decoderTicks(5)
			r.wire.keyframesOnly(t, refresh)
			if d.shown != want+"K" {
				t.Fatalf("final picture: %q", d.shown)
			}
		})
	}
}

type emptyPair struct{ *readbackDecoder }

func (d *emptyPair) FeedReadbackPair(au []byte, head bool) media.ReadbackResult {
	result := d.readbackDecoder.FeedReadbackPair(au, head)
	d.ready = false
	return result
}

// The legacy peer has no repair negotiation. Pairing, rather than a
// watermark, is what made this delayed output observable in the first place.
func TestSessionReadbackTwoEmptyPictures(t *testing.T) {
	for _, count := range []int{1, 2} {
		synctest.Test(t, func(t *testing.T) {
			d := &emptyPair{newReadbackDecoder()}
			units := readbackBurst(65534, "IABxy")
			units[3].id, units[4].id = 65535, 0
			open := func(int, int, int, bool) (liveVideoDecoder, error) { return d, nil }
			r := startDecodeRigForServer(readbackServer(), readbackQueue(units), false, false, true, open, d.setup)
			defer r.cancel()
			d.check(t, r, []string{"I", "head:A", "next:B"}, "I", 0)
			for i := 1; i <= count; i++ {
				r.units <- sessionAccessUnit{id: uint16(i), data: []byte{0, 0, 1, 9, 0xf0}}
				synctest.Wait()
			}
			decoderTicks(1)
			r.wire.keyframesOnly(t, 2-count)
		})
	}
}

func TestSessionReadbackWarmupRebuild(t *testing.T) {
	for _, at := range []string{"head", "next", "abort"} {
		t.Run(at, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := newReadbackDecoder()
				d.head = readbackReply{result: media.ReadbackHeld, rebuild: at == "head"}
				d.next = readbackReply{result: media.ReadbackReplaced, rebuild: at != "head"}
				if at == "abort" {
					d.next.result = media.ReadbackAborted
				}
				r := d.start(readbackBurst(10, "IABCD"))
				defer r.cancel()
				calls := []string{"I", "head:A"}
				if at != "head" {
					calls = append(calls, "next:B")
				}
				r.checkPath(t, "pending", true)
				d.check(t, r, calls, "I", 0)
				r.wire.keyframesOnly(t, 1)
				r.send(14, true) // stale, even if the reference was lost mid-pair
				r.send(15, false)
				if !slices.Equal(d.calls, calls) {
					t.Fatalf("fed stale/dependent AU after rebuild: %v", d.calls)
				}
				r.units <- readbackBurst(16, "K")[0]
				synctest.Wait()
				r.checkPath(t, "system-memory", true)
				d.check(t, r, append(calls, "K"), "IK", 0)
				r.wire.keyframesOnly(t, 1)
			})
		})
	}
}

func TestSessionReadbackWarmupDeadline(t *testing.T) {
	const age = 2 * time.Second / 144
	for _, tc := range []struct {
		delay time.Duration
		pair  bool
	}{
		{age - time.Nanosecond, false}, {age, true},
		{time.Second - time.Nanosecond, true}, {time.Second, false},
	} {
		t.Run(tc.delay.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				units := readbackBurst(1, "IABCD")
				for i := range units {
					units[i].queuedAt = time.Now()
				}
				d := newReadbackDecoder()
				d.firstFeedDelay = tc.delay
				d.head.result, d.next.result = media.ReadbackHeld, media.ReadbackReplaced
				// A pair admitted one nanosecond before expiry still owns
				// its successor when the private copy finishes after expiry.
				d.head.delay = 2 * time.Nanosecond
				r := d.start(units)
				defer r.cancel()
				time.Sleep(tc.delay + d.head.delay)
				synctest.Wait()
				if tc.pair {
					d.check(t, r, []string{"I", "head:A", "next:B", "C", "D"}, "IBCD", 1)
				} else {
					d.check(t, r, []string{"I", "A", "B", "C", "D"}, "IABCD", 0)
				}
				r.wire.keyframesOnly(t, 0)
			})
		})
	}
}

func TestSessionReadbackWarmupBudget(t *testing.T) {
	// Limit attempts, not just successful substitutions. At 240 Hz
	// even the fifth candidate pair fits the startup FIFO.
	for _, mode := range []string{"replaced", "plain"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const tags = "SABCDEFGHIJKL"
				s := readbackServer()
				s.FPS = 240
				d := newReadbackDecoder()
				shown, merged := tags, uint64(0)
				if mode == "replaced" {
					d.head.result, d.next.result = media.ReadbackHeld, media.ReadbackReplaced
					shown, merged = "SBDFHIJKL", 4
				}
				q := readbackQueue(readbackBurst(1, tags))
				r := startDecodeRigForServer(s, q, false, false, true, d.open, d.setup)
				defer r.cancel()
				d.check(t, r, []string{
					"S", "head:A", "next:B", "head:C", "next:D", "head:E", "next:F", "head:G", "next:H",
					"I", "J", "K", "L",
				}, shown, merged)
				r.wire.keyframesOnly(t, 0)
			})
		})
	}
}

func TestSessionReadbackWarmupAbortStopsPairing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newReadbackDecoder()
		d.head.result = media.ReadbackHeld
		d.next = readbackReply{result: media.ReadbackAborted, pixels: "B"}
		// C proves progress after the abort. D/E have enough backlog for
		// another pair, but a type change ends warmup for this decoder.
		r := d.start(readbackBurst(1, "IABCDEFG"))
		defer r.cancel()
		d.check(t, r, []string{"I", "head:A", "next:B", "C", "D", "E", "F", "G"}, "IBCDEFG", 0)
		decoderTicks(6)
		r.wire.keyframesOnly(t, 0)
	})
}

// The ID is a monotonic message correlation token, not proof that the
// decoder changed. A refusal leaves the original cadence and stream intact.
func TestSessionReadbackRejectedDisplayRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newReadbackDecoder()
		r := startDecodeRigForServer(readbackServer(), make(chan sessionAccessUnit, 8), false, false, true, d.open, d.setup, func(l *liveLink) {
			l.started = time.Now()
		})
		defer r.cancel()
		var id uint16
		send := func() {
			id++
			r.send(id, id == 1)
		}
		for range fastRecoveryPictures {
			send()
		}
		for attempt := uint32(1); attempt <= 2; attempt++ {
			l := r.link
			if l.readbackQueueLimit(3) <= liveQueueDepth {
				t.Fatal("no proof before switch", attempt)
			}
			if !l.presenter.requestDisplay(1) {
				t.Fatal("request refused")
			}
			synctest.Wait()
			if l.readbackQueueLimit(3) != liveQueueDepth {
				t.Fatal("stale proof across request")
			}
			if attempt > 1 {
				l.displayResults <- proto.DisplaySwitchResult{ID: attempt - 1, Index: 0, Status: proto.DisplaySwitchRejected}
				synctest.Wait()
				if !decoderModel(l.presenter).displayBusy {
					t.Fatal("stale reply accepted")
				}
			}
			l.displayResults <- proto.DisplaySwitchResult{ID: attempt, Index: 0, Status: proto.DisplaySwitchRejected}
			synctest.Wait()
			if decoderModel(l.presenter).displayBusy {
				t.Fatal("rejection did not settle")
			}
			for range fastRecoveryPictures - 1 {
				send()
			}
			if l.readbackQueueLimit(3) != liveQueueDepth {
				t.Fatal("restored without fresh outputs")
			}
			send()
			if l.readbackQueueLimit(3) <= liveQueueDepth {
				t.Fatal("failed to re-earn room", attempt)
			}
		}
	})
}

func TestSessionReadbackWarmupDisplaySwitch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newReadbackDecoder()
		units := make(chan sessionAccessUnit, 8)
		units <- readbackBurst(8, "I")[0]
		next := readbackBurst(10, "KABCDE")
		opens := 0
		open := func(int, int, int, bool) (liveVideoDecoder, error) {
			opens++
			if opens == 2 {
				// Fresh backlog is ready as soon as the replay commits.
				for _, u := range next[2:] {
					units <- u
				}
			}
			return d, nil
		}
		r := startDecodeRigForServer(readbackServer(), units, false, false, true, open, d.setup)
		defer r.cancel()
		p := r.link.presenter
		if !p.requestDisplay(1) {
			t.Fatal("display switch was not queued")
		}
		synctest.Wait()
		r.send(9, true) // stale picture from the first screen
		units <- next[1]
		units <- next[0] // new IDR overtaken by its successor, both before the reply
		synctest.Wait()
		if m := decoderModel(p); !m.displayBusy || m.displayIndex != 0 || d.shown != "I" || len(d.calls) != 1 {
			t.Fatalf("decoded during switch: feeds=%v shown=%q", d.calls, d.shown)
		}
		r.link.displayResults <- proto.DisplaySwitchResult{ID: 1, Index: 1, Status: proto.DisplaySwitchApplied, Width: 4, Height: 4, FirstFrame: 10}
		synctest.Wait()
		if m := decoderModel(p); opens != 2 || m.displayBusy || m.displayIndex != 1 {
			t.Fatalf("opens=%d busy=%t display=%d", opens, m.displayBusy, m.displayIndex)
		}
		d.check(t, r, []string{"I", "K", "A", "B", "C", "D", "E"}, "IKABCDE", 0)
	})
}

func TestSessionReadbackWarmupDisabled(t *testing.T) {
	for _, mode := range []string{
		"software preference", "shared textures", "no LAN warmup", "non-direct", "watch", "video only",
		"below UHD", "119 Hz", "241 Hz", "system memory", "fallback", "switch busy",
		"applied color", "selected color", "pending color", "deferred settings",
	} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := newReadbackDecoder()
				server := readbackServer()
				switch mode {
				case "below UHD":
					server.Width -= 2
				case "119 Hz":
					server.FPS = 119
				case "241 Hz":
					server.FPS = 241
				case "system memory":
					d.path = "system-memory"
				}
				q := readbackQueue(readbackBurst(1, "IABCD"))
				r := startDecodeRigForServer(server, q, mode == "watch", mode == "video only", mode != "software preference", d.open, d.setup, func(l *liveLink) {
					p := l.presenter
					switch mode {
					case "shared textures":
						p.allowGPU = true
					case "no LAN warmup":
						l.decoderReady = nil
					case "non-direct":
						l.desktop = struct{ nat.DesktopLink }{}
					case "fallback":
						p.fallbackGPU.Store(true)
					case "switch busy":
						p.model.displayBusy = true
					case "applied color":
						p.model.quality.appliedCol = proto.QualityColorTrue
					case "selected color":
						p.model.quality.color = proto.QualityColorHDR
					case "pending color":
						p.model.quality.pendingSettings.Color = proto.QualityColorTrue
					case "deferred settings":
						p.model.quality.deferredManual = &liveQualityIntent{}
					}
				})
				defer r.cancel()
				d.check(t, r, []string{"I", "A", "B", "C", "D"}, "IABCD", 0)
				r.wire.keyframesOnly(t, 0)
			})
		})
	}
}

func TestSessionReadbackWarmupIDRFlush(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newReadbackDecoder()
		d.head = readbackReply{result: media.ReadbackHeld, delay: time.Millisecond}
		d.next.result = media.ReadbackReplaced
		r := d.start(readbackBurst(1, "IABCD"))
		defer r.cancel()
		// Pause inside the first pair submission. The producer may evict
		// C/D but cannot take B back from the worker or strand A.
		if len(r.units) != 2 || !d.private || d.shown != "I" || r.link.decodeStats.count() != 1 {
			t.Fatalf("before flush: feeds=%v queued=%d shown=%q", d.calls, len(r.units), d.shown)
		}
		key := readbackBurst(6, "K")[0]
		r.receive(t, liveTestFragment(key.id, 0, 1, key.data))
		if drops := r.link.queueDrops.Load(); drops != 2 || len(r.units) != 1 {
			t.Fatalf("IDR dropped %d AUs, queued=%d", drops, len(r.units))
		}
		time.Sleep(d.head.delay)
		synctest.Wait()
		d.check(t, r, []string{"I", "head:A", "next:B", "K"}, "IBK", 1)
		decoderTicks(4)
		r.wire.keyframesOnly(t, 0)
	})
}

func TestSessionReadbackWarmupPairGuards(t *testing.T) {
	for _, mode := range []string{"shallow", "held head", "held next", "same tick head", "same tick next", "missing time", "reversed time", "future next", "B slice", "IDR"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				units := readbackBurst(1, "IABCD")
				switch mode {
				case "shallow":
					units = units[:4]
				case "held head":
					units[1].held = time.Millisecond
				case "held next":
					units[2].held = time.Millisecond
				case "same tick head":
					units[1].reordered = true
				case "same tick next":
					units[2].reordered = true
				case "missing time":
					units[1].queuedAt = time.Time{}
				case "reversed time":
					units[2].queuedAt = units[1].queuedAt.Add(-time.Nanosecond)
				case "future next":
					units[2].queuedAt = time.Now().Add(time.Nanosecond)
				case "B slice":
					units[2].data[4] = 0xa8
				case "IDR":
					units[2].data = readbackBurst(3, "B")[0].data
				}
				d := newReadbackDecoder()
				r := d.start(units)
				defer r.cancel()
				n := len(units)
				sample := d.check(t, r, []string{"I", "A", "B", "C", "D"}[:n], "IABCD"[:n], 0)
				if mode == "missing time" || mode == "future next" {
					n-- // Invalid enqueue time excludes a measurement, not the AU.
				}
				if sample.count != n {
					t.Fatalf("queue samples=%d, want %d", sample.count, n)
				}
				r.wire.keyframesOnly(t, 0)
			})
		})
	}
}

func TestSessionReadbackWarmupGap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		units := readbackBurst(1, "IAB")
		units[2].id++ // peeked B is missing its reference
		units = append(units, readbackBurst(5, "KCDEF")...)
		d := newReadbackDecoder()
		r := d.start(units)
		defer r.cancel()
		// The peek must preserve gap recovery. Even after K satisfies
		// the request, this is no longer a clean startup.
		d.check(t, r, []string{"I", "A", "K", "C", "D", "E", "F"}, "IAKCDEF", 0)
		decoderTicks(5)
		r.wire.keyframesOnly(t, 1)
	})
}

func TestSessionReadbackAV1Admission(t *testing.T) {
	now := time.Unix(100, 0)
	// Representative envelope and layout only. Native tests exercise tile
	// payload validation; real MFT stamps are required to skip a Map.
	raw := make([]byte, 4+24+2+24)
	copy(raw, []byte{0x12, 0, 0x1a, 24, 0x30})
	raw[28], raw[29] = 0x22, 24
	picture := func() []byte { return proto.PackVideo(proto.AV1, false, raw) }
	for _, name := range []string{"ok", "key", "delimiter", "untagged", "codec", "avc", "hevc",
		"tile", "truncated", "split", "hidden", "sequence", "reorder", "repaired", "future", "reverse", "too new", "gap", "requested", "steady"} {
		t.Run(name, func(t *testing.T) {
			plan := readbackPlan{until: now.Add(time.Second), minAge: 14 * time.Millisecond, left: readbackBurstLimit, recent: now}
			budget := liveKeyframeBudget{pictures: fastRecoveryPictures}
			units := make([]sessionAccessUnit, 4)
			for i := range units {
				units[i] = sessionAccessUnit{id: 65535 + uint16(i), queuedAt: now.Add(-25 * time.Millisecond), data: picture()}
			}
			next := &units[1]
			codec := proto.AV1
			switch name {
			case "key":
				next.data = proto.PackVideo(proto.AV1, true, raw)
			case "delimiter":
				next.data = proto.PackVideo(proto.AV1, false, []byte{0x12, 0})
			case "untagged":
				next.data = raw
			case "codec":
				next.data = proto.PackVideo(proto.HEVC, false, raw)
			case "avc":
				codec = 0
			case "hevc":
				codec = proto.HEVC
			case "tile":
				next.data[5+28] = 0x32
			case "truncated":
				next.data = next.data[:len(next.data)-1]
			case "split":
				next.data = next.data[:5+28]
			case "hidden":
				next.data[5+4] = 0x20
			case "sequence":
				next.data[5+2] = 0x0a
			case "reorder":
				next.reordered = true
			case "repaired":
				next.held = time.Millisecond
			case "future":
				next.queuedAt = now.Add(time.Nanosecond)
			case "reverse":
				next.queuedAt = units[0].queuedAt.Add(-time.Nanosecond)
			case "too new":
				units[0].queuedAt, next.queuedAt = now, now
			case "gap":
				next.id++
			case "requested":
				budget.last = now.Add(-time.Second)
			case "steady":
				plan.until = now
			}
			for attempt := range readbackBurstLimit + 1 {
				q := readbackQueue(units[1:])
				var calls []readbackPart
				err := plan.dispatch(now, units[0], q, budget, codec, func(u sessionAccessUnit, part readbackPart) error {
					if u.id != units[len(calls)].id || !slices.Equal(u.data, units[len(calls)].data) {
						t.Fatal("access units lost or reordered")
					}
					calls = append(calls, part)
					return nil
				})
				if err != nil || len(calls) == 0 || len(calls)+len(q) != len(units) {
					t.Fatalf("calls=%v queued=%d error=%v", calls, len(q), err)
				}
				if name == "ok" && attempt < readbackBurstLimit {
					if !slices.Equal(calls, []readbackPart{readHead, readNext}) || plan.left != readbackBurstLimit-1-attempt {
						t.Fatalf("attempt %d calls=%v remaining=%d", attempt, calls, plan.left)
					}
				} else if slices.ContainsFunc(calls, func(part readbackPart) bool { return part != readNormally }) ||
					name != "ok" && plan.left != readbackBurstLimit || plan.credits != 0 {
					t.Fatalf("unexpected pair: calls=%v plan=%+v", calls, plan)
				}
			}
		})
	}
}

func TestSessionReadbackModernSteady(t *testing.T) {
	now := time.Unix(100, 0)
	hevc := []byte{0, 0, 0, 1, 2, 1, 0xd0, 9, 0xe0, 0x22, 0xca, 0x50, 0xbb, 0xf1, 0x15, 0x1e, 0x44, 0x80}
	av1 := make([]byte, 4+24+2+24)
	copy(av1, []byte{0x12, 0, 0x1a, 24, 0x30})
	av1[28], av1[29] = 0x22, 24
	for _, test := range []struct {
		name  string
		codec byte
		raw   []byte
	}{
		{"hevc", proto.HEVC, hevc},
		{"av1", proto.AV1, av1},
	} {
		for _, reason := range []string{"ok", "forced", "gap", "key", "wrong codec", "expired", "cold", "reordered", "not inter", "too new"} {
			t.Run(test.name+"/"+reason, func(t *testing.T) {
				plan := readbackBudget(now.Add(-time.Second), 144)
				plan.pressurePairs = reason != "forced"
				plan.recent = now.Add(-time.Millisecond)
				budget := liveKeyframeBudget{pictures: fastRecoveryPictures}
				v := make([]sessionAccessUnit, 3)
				for i := range v {
					v[i] = sessionAccessUnit{id: 65535 + uint16(i), queuedAt: now.Add(-10 * time.Millisecond),
						data: proto.PackVideo(test.codec, false, test.raw)}
				}
				switch reason {
				case "gap":
					v[1].id++
				case "key":
					v[1].data = proto.PackVideo(test.codec, true, test.raw)
				case "wrong codec":
					v[1].data = proto.PackVideo(test.codec^3, false, test.raw)
				case "expired":
					plan.recent = now.Add(-readbackProgress - 1)
				case "cold":
					plan.until = now.Add(1)
				case "reordered":
					v[1].reordered = true
				case "not inter":
					if test.codec == proto.HEVC {
						v[1].data[5+6] = 0xd8
					} else {
						v[1].data[5+4] = 0x10
					}
				case "too new":
					v[0].queuedAt = now
				}
				q := readbackQueue(v[1:])
				var got []readbackPart
				err := plan.dispatch(now, v[0], q, budget, test.codec, func(u sessionAccessUnit, part readbackPart) error {
					if u.id != v[len(got)].id {
						t.Fatal("order changed")
					}
					got = append(got, part)
					return nil
				})
				if err != nil || len(got)+len(q) != len(v) {
					t.Fatalf("lost AU: %v %v", got, err)
				}
				if reason == "ok" {
					if !slices.Equal(got, []readbackPart{readHead, readNext}) || plan.credits != readbackBurstLimit-1 || plan.left != readbackBurstLimit {
						t.Fatalf("no bounded steady replacement: %+v %+v", got, plan)
					}
				} else if slices.ContainsFunc(got, func(part readbackPart) bool { return part != readNormally }) {
					t.Fatalf("unsafe dispatch: %+v", got)
				}
			})
		}
	}
}

func TestSessionReadbackHEVCTail(t *testing.T) {
	var tail liveDecodeTail
	tail.drain(media.ReadbackTail, 1, false, proto.HEVC, []byte{0, 0, 0, 1, 2, 1, 0xd0})
	if !tail.pending() || tail.since.IsZero() {
		t.Fatal("restored predecessor hid the missing final HEVC picture")
	}
	tail.drain(media.ReadbackPlain, 1, false, proto.HEVC, []byte{0, 0, 1, 70, 1, 0x30})
	if !tail.since.IsZero() || !tail.pending() {
		t.Fatal("AUD must settle the idle guard without re-enabling pairs")
	}
}

func TestSessionReadbackAV1Tail(t *testing.T) {
	var tail liveDecodeTail
	tail.drain(media.ReadbackTail, 1, false, proto.AV1, []byte{0x12, 0, 0x1a})
	if !tail.pending() || tail.since.IsZero() {
		t.Fatal("restored predecessor hid the missing final AV1 picture")
	}
	tail.drain(media.ReadbackPlain, 1, false, proto.AV1, []byte{0x12, 0})
	if !tail.since.IsZero() || !tail.pending() {
		t.Fatal("delimiter must settle the idle guard, not re-enable pairs before the next key")
	}
}

func TestSessionReadbackColdQueue(t *testing.T) {
	var l liveLink
	until := time.Unix(1, 0)
	if l.coldQueueLimit(until, until, 5, 10) != 3 {
		t.Fatal("no evidence")
	}
	last := until.Add(-time.Millisecond)
	l.lastReadbackMerge.Store(&last)
	if l.coldQueueLimit(until, until, 5, 10) != 6 {
		t.Fatal("premature drop during catch-up")
	}
	l.receiver.QueueLimit = 5
	if l.coldQueueLimit(until, until, 5, 10) != 5 {
		t.Fatal("regrew cold queue")
	}
	for _, tc := range []struct {
		now, last time.Duration
		queued    int
	}{
		{0, -1, 2}, {0, -1, 10}, {0, 1, 4}, {19, -1, 5}, {32, 31, 5},
	} {
		at := until.Add(tc.last * time.Millisecond)
		l.lastReadbackMerge.Store(&at)
		if l.coldQueueLimit(until.Add(tc.now*time.Millisecond), until, tc.queued, 10) != 3 {
			t.Fatal("failed to converge", tc)
		}
	}
}
