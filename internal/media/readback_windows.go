package media

/*
#include "media.h"
int ogv_dec_feed_readback_pair(const unsigned char* au, int len, int deferCurrent);
*/
import "C"

import (
	"time"
	"unsafe"
)

// ReadbackTiming is local CPU wall time, not GPU execution time. A feed
// may drain multiple pictures or none. Only successful maps are timed.
type ReadbackTiming struct {
	Wait, Copy, Unmap time.Duration
	Maps, Busy        uint32
}

// FeedTimed runs the very same feed as Feed or FeedReadbackPair, with
// diagnostics scoped to this call. Only used by the loopback fixture.
func (d *Decoder) FeedTimed(au []byte, pair, head bool) (ReadbackResult, ReadbackTiming) {
	var request C.int
	if pair {
		request = 2
		if head {
			request = 1
		}
	}
	result, _, timing := feedReadback(au, request, nil, 0, 0, true)
	return result, timing
}

// FeedInto is an ordinary Feed with a single optional, tightly packed NV12
// destination. The caller grants exclusive use of dst for this call only.
// A true result transfers the first picture directly (do not Pop it). Always
// check recovery before using it, then drain any additional pictures normally.
// On false, discard dst regardless of its contents. Never resubmit the AU.
func (d *Decoder) FeedInto(au, dst []byte, w, h int, timed bool) (bool, ReadbackTiming) {
	_, direct, timing := feedReadback(au, 0, dst, w, h, timed)
	return direct, timing
}

// FinishReadbackInto finishes a previously admitted pair. The destination
// has FeedInto's lifetime, and only a proven replacement can be direct.
// A restored predecessor and all ambiguous outputs use the ordered queue.
func (d *Decoder) FinishReadbackInto(au, dst []byte, w, h int, timed bool) (ReadbackResult, bool, ReadbackTiming) {
	return feedReadback(au, 2, dst, w, h, timed)
}

func feedReadback(au []byte, request C.int, dst []byte, w, h int, timed bool) (ReadbackResult, bool, ReadbackTiming) {
	if len(au) == 0 {
		return ReadbackPlain, false, ReadbackTiming{}
	}
	if w <= 0 || h <= 0 || w > 8192 || h > 8192 || (w|h)&1 != 0 || len(dst) != w*h*3/2 {
		dst = nil
	}
	var measure C.int
	if timed {
		measure = 1
	}
	t := C.ogv_dec_feed_ex((*C.uchar)(unsafe.Pointer(&au[0])), C.int(len(au)), request, measure,
		(*C.uchar)(unsafe.Pointer(unsafe.SliceData(dst))), C.size_t(len(dst)), C.uint(w), C.uint(h))
	var timing ReadbackTiming
	if t.frequency > 0 && t.maps > 0 {
		scale := float64(time.Second) / float64(t.frequency)
		timing = ReadbackTiming{
			Wait:  time.Duration(float64(t.waitTicks) * scale),
			Copy:  time.Duration(float64(t.copyTicks) * scale),
			Unmap: time.Duration(float64(t.unmapTicks) * scale),
			Maps:  uint32(t.maps), Busy: uint32(t.busy),
		}
	}
	return ReadbackResult(t.result), t.direct != 0, timing
}

// ReadbackResult describes the fate of a deferred picture, not a count of
// frames to pop. Drain the normal decoder queue and check recovery as for Feed.
type ReadbackResult int

// Keep in sync with ReadbackStep::Result.
const (
	ReadbackPlain    ReadbackResult = iota // ordinary feed, no picture held
	ReadbackHeld                           // private GPU copy only; not in Pending or OutCount
	ReadbackReplaced                       // only the proven successor was queued
	ReadbackTail                           // older picture restored; successor still buffered
	ReadbackBoth                           // older picture restored before all other outputs
	ReadbackAborted                        // decoding failed or the output type changed
)

// FeedReadbackPair submits one AU on the decoder's locked worker. Set
// deferCurrent only for admitted D3D11 NV12 readback when two complete,
// consecutive AVC P or supported HEVC/AV1 inter pictures are ready. Modern
// candidates are rechecked natively, including the successor and timestamps.
// After Held or Plain, submit the second AU immediately with false. Ordinary
// Feed or another true cannot replace a held picture. On Aborted, recheck
// Path and recovery instead of retrying. Empty input is a no-op, not a flush.
func (d *Decoder) FeedReadbackPair(au []byte, deferCurrent bool) ReadbackResult {
	if len(au) == 0 {
		return ReadbackPlain
	}
	var deferFlag C.int
	if deferCurrent {
		deferFlag = 1
	}
	return ReadbackResult(C.ogv_dec_feed_readback_pair((*C.uchar)(unsafe.Pointer(&au[0])), C.int(len(au)), deferFlag))
}
