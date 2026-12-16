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
	Wait, Copy time.Duration
	Maps, Busy uint32
}

// FeedTimed runs the very same feed as Feed or FeedReadbackPair, with
// diagnostics scoped to this call. Only used by the loopback fixture.
func (d *Decoder) FeedTimed(au []byte, pair, head bool) (ReadbackResult, ReadbackTiming) {
	if len(au) == 0 {
		return ReadbackPlain, ReadbackTiming{}
	}
	var request C.int
	if pair {
		request = 2
		if head {
			request = 1
		}
	}
	t := C.ogv_dec_feed_timed((*C.uchar)(unsafe.Pointer(&au[0])), C.int(len(au)), request)
	var timing ReadbackTiming
	if t.frequency > 0 && t.maps > 0 {
		scale := float64(time.Second) / float64(t.frequency)
		timing = ReadbackTiming{Wait: time.Duration(float64(t.waitTicks) * scale), Copy: time.Duration(float64(t.copyTicks) * scale), Maps: uint32(t.maps), Busy: uint32(t.busy)}
	}
	return ReadbackResult(t.result), timing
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
// deferCurrent only for forced D3D11 NV12 readback when two complete,
// consecutive AVC P pictures have already been verified and are ready.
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
