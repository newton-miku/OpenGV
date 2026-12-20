package main

import (
	"bytes"
	"slices"
	"testing"
	"testing/synctest"

	"opengv/internal/proto"
)

// Record exact submissions, not just the pictures that survived presentation.
// A system-memory MFT can report a failed ProcessOutput without a rebuild.
type receiverDecoder struct {
	*memoryDecoder
	submitted [][]byte
	resume    <-chan struct{}
	fail      bool
	errors    uint32
}

func (d *receiverDecoder) Feed(au []byte) {
	d.submitted = append(d.submitted, bytes.Clone(au))
	if d.resume != nil {
		<-d.resume
	}
	d.memoryDecoder.Feed(au)
	if d.fail {
		d.errors++
	}
}

func (d *receiverDecoder) ErrCount() uint32 { return d.errors }

func (d *receiverDecoder) check(t *testing.T, want ...[]byte) {
	t.Helper()
	if !slices.EqualFunc(d.submitted, want, bytes.Equal) {
		t.Fatalf("decoder got %x, want %x", d.submitted, want)
	}
}

func startReceiverRig(t *testing.T, videoOnly bool) (*decodeRig, *receiverDecoder) {
	d := &receiverDecoder{memoryDecoder: decoderSample(4, 4, "system-memory")}
	open := func(int, int, int, bool) (liveVideoDecoder, error) { return d, nil }
	server := proto.ServerInfo{Width: 4, Height: 4, FPS: 60}
	r := startDecodeRigForServer(server, make(chan sessionAccessUnit, liveQueueDepth), videoOnly, videoOnly, false, open, func(l *liveLink) {
		if !videoOnly {
			// Account desktop: typed control, AVC only, no LAN repair timer.
			l.desktop = viewerClipboardDesktop{wire: l.ctrl.(*decodeWire)}
			l.desktopCtx = t.Context()
		}
		l.ctrl = nil
	})
	return r, d
}

func TestSessionReceiverAVCOutputError(t *testing.T) {
	for _, mode := range []string{"empty", "delayed output", "video only"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, d := startReceiverRig(t, mode == "video only")
				defer r.cancel()
				key, p := []byte{0, 0, 1, 0x65}, []byte{0, 0, 1, 0x41}
				r.send(1, true)
				d.stall = true
				r.send(2, false) // Ordinary buffering must allow the next P.
				r.wire.keyframesOnly(t, 0)
				d.stall, d.fail = mode != "delayed output", true
				r.send(3, false) // May drain an older picture before failing.
				requests, pictures := 1, 1
				if mode == "video only" {
					requests = 0
				}
				if mode == "delayed output" {
					pictures++
				}
				r.wire.keyframesOnly(t, requests)
				d.stall, d.fail = false, false
				r.send(3, true) // Stale IDR cannot reopen the chain.
				r.send(4, false)
				d.check(t, key, p, p)
				r.send(5, true)
				r.send(6, false)
				decoderTicks(3)
				d.check(t, key, p, p, key, p)
				r.wire.keyframesOnly(t, requests)
				if d.pops != pictures+2 || d.borrowed {
					t.Fatalf("pops=%d borrowed=%t", d.pops, d.borrowed)
				}
			})
		})
	}
}

func TestSessionReceiverAVCFailedReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, d := startReceiverRig(t, false)
		defer r.cancel()
		r.send(1, true)
		r.send(3, false) // Gap spends this interval's IDR request.
		d.stall, d.fail = true, true
		r.send(4, true) // A failed IDR must not count as recovery.
		r.wire.keyframesOnly(t, 1)
		decoderTicks(1)
		r.wire.keyframesOnly(t, 2)
		r.send(5, false)
		if d.feeds != 2 || d.pops != 1 {
			t.Fatal("failed IDR admitted a dependent picture")
		}
		decoderTicks(4)
		r.wire.keyframesOnly(t, 4) // The gap plus three idle retries.
		d.stall = false            // Even a delayed output cannot renew the budget on error.
		r.send(6, true)
		decoderTicks(2)
		r.wire.keyframesOnly(t, 4)
		d.fail = false
		r.send(7, true)
		r.send(8, false)
		decoderTicks(4)
		r.wire.keyframesOnly(t, 4)
		if d.feeds != 5 || d.pops != 4 {
			t.Fatal("old error count broke the fresh chain")
		}
	})
}

func TestSessionReceiverAVCOnlyRejectsTaggedRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, d := startReceiverRig(t, false)
		defer r.cancel()
		key, p := []byte{0, 0, 1, 0x65}, []byte{0, 0, 1, 0x41}
		r.receive(t, liveTestFragment(1, 0, 1, key))
		r.receive(t, liveTestFragment(3, 0, 1, p)) // Lost reference.
		// Neither a foreign codec nor a malformed tag may be scanned for AVC slices.
		r.receive(t, liveTestFragment(4, 0, 1, proto.PackVideo(proto.HEVC, false, key)))
		r.receive(t, liveTestFragment(5, 0, 1, p))
		r.receive(t, liveTestFragment(6, 0, 1, proto.PackVideo(3, true, key)))
		r.receive(t, liveTestFragment(7, 0, 1, p))
		d.check(t, key)
		r.receive(t, liveTestFragment(8, 0, 1, key))
		r.receive(t, liveTestFragment(9, 0, 1, p))
		d.check(t, key, key, p)
		r.wire.keyframesOnly(t, 1)
	})
}

func TestSessionReceiverWANQueueLoss(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, d := startReceiverRig(t, false)
		defer r.cancel()
		key, p := []byte{0, 0, 1, 0x65}, []byte{0, 0, 1, 0x41}
		resume := make(chan struct{})
		d.resume = resume
		r.receive(t, liveTestFragment(1, 0, 1, key)) // Worker is inside Feed.
		for i := 2; i <= 2+cap(r.units); i++ {
			r.receive(t, liveTestFragment(uint16(i), 0, 1, p))
		}
		close(resume)
		synctest.Wait()
		if r.link.queueDrops.Load() != 1 || r.link.lost.Load() != 0 {
			t.Fatal("expected one local eviction, not a lost fragment")
		}
		d.check(t, key)
		r.wire.keyframesOnly(t, 1)
		id := uint16(3 + cap(r.units))
		r.receive(t, liveTestFragment(id, 0, 1, key))
		r.receive(t, liveTestFragment(id+1, 0, 1, p))
		d.check(t, key, key, p)
		r.wire.keyframesOnly(t, 1)
	})
}

func TestSessionReceiverWANFragmentsAcrossWrap(t *testing.T) {
	for _, mode := range []string{"reordered", "lost"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, d := startReceiverRig(t, false)
				defer r.cancel()
				key := []byte{0, 0, 1, 0x65, 0xb8}
				ref := []byte{0, 0, 1, 0x65, 0xb8, 1, 2, 3}
				p := []byte{0, 0, 1, 0x41, 0xe0}
				r.receive(t, liveTestFragment(65534, 0, 1, key))
				r.receive(t, liveTestFragment(65535, 2, 3, ref[7:]),
					liveTestFragment(65535, 0, 3, ref[:5]),
					liveTestFragment(65535, 0, 3, ref[:5]),
					liveTestFragment(65535, 1, 2, ref[5:7]), // Wrong count.
					liveTestFragment(0, 0, 1, p))
				d.check(t, key)
				r.wire.keyframesOnly(t, 0)
				middle := liveTestFragment(65535, 1, 3, ref[5:7])
				if mode == "reordered" {
					r.receive(t, middle)
					d.check(t, key, ref, p)
					decoderTicks(3)
					r.wire.keyframesOnly(t, 0)
					return
				}
				r.receive(t, liveTestFragment(1, 0, 1, p))
				r.wire.keyframesOnly(t, 1)
				r.receive(t, middle) // Now a stale IDR, not a recovery.
				r.receive(t, liveTestFragment(2, 0, 1, p))
				d.check(t, key)
				r.receive(t, liveTestFragment(3, 0, 1, key))
				r.receive(t, liveTestFragment(4, 0, 1, p))
				d.check(t, key, key, p)
				decoderTicks(3)
				r.wire.keyframesOnly(t, 1)
			})
		})
	}
}
