//go:build windows && mygo_retained

package main

import (
	"encoding/json"
	"io"
	"net/netip"
	"os"
	"sync/atomic"
	"time"
)

// Only the fixture's stdout pipe gets these numbers. This is not the
// control client's session-state protocol or a message to the LAN peer.
type watchReading struct {
	HWND                                                      uintptr
	Hidden                                                    uint32
	ElapsedMS                                                 int64
	Received, Decoded, Submitted, Coalesced, Drawn, Presented uint64
	LastShared, LastPresented                                 uint64
}

type watchTrace struct {
	out           *json.Encoder
	received      uint64 // heartbeat only, accumulated from the HUD intervals
	hwnd          atomic.Uintptr
	hidden        atomic.Bool
	decoded       atomic.Uint64
	lastShared    atomic.Uint64
	lastPresented atomic.Uint64
}

// Called only after dialWatch negotiated watch-only media. Link.Addr is
// the normalized literal actually dialed; watchAddr never allows DNS.
func newWatchTrace(endpoint string, out io.Writer) *watchTrace {
	if os.Getenv("OGV_LOOPBACK_METRICS") != "1" {
		return nil
	}
	ap, err := netip.ParseAddrPort(endpoint)
	ip := ap.Addr()
	if err != nil || ap.Port() == 0 || ip.Zone() != "" || ip.Is4In6() || !ip.IsLoopback() {
		return nil
	}
	return &watchTrace{out: json.NewEncoder(out)}
}

// Stamp both validated output paths before parking, never Feed or Publish.
func (d *watchTrace) decodedFrame(frame *watchFrame) {
	frame.serial = d.decoded.Add(1)
	if frame.handle != 0 {
		d.lastShared.Store(frame.serial)
	}
}

// Pool captures this callback per image. A late Present of an older image
// cannot be mistaken for the last picture decoded while minimized.
func (d *watchTrace) onPresented(serial uint64) func() {
	return func() { d.lastPresented.Store(serial) }
}

func (d *watchTrace) sample(f *feed, elapsed time.Duration, completed uint64) {
	d.received += completed
	hwnd := d.hwnd.Load()
	if hwnd == 0 {
		return // the UI has not handled the first publication yet
	}
	// The worker acknowledges the transition after setHidden (including
	// any restore publication). Read that acknowledgement before counters.
	var hidden uint32
	if d.hidden.Load() {
		hidden = 1
	}
	_ = d.out.Encode(watchReading{
		HWND: hwnd, Hidden: hidden, ElapsedMS: elapsed.Milliseconds(), Received: d.received,
		Decoded: d.decoded.Load(), Submitted: f.decoded.Load(), Coalesced: f.video.Dropped(),
		Drawn: f.drawn.Load(), Presented: f.presented.Load(),
		LastShared: d.lastShared.Load(), LastPresented: d.lastPresented.Load(),
	})
}
