package host

import (
	"bytes"
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"opengv/internal/codec"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

func TestClipboardOnlyChangesSinceConnection(t *testing.T) {
	for _, first := range []clipSequence{0, 43} {
		s := first
		for _, test := range []struct {
			sequence uint32
			changed  bool
		}{
			{0, false}, {43, false}, {43, false},
			{44, true}, {0, false}, {44, false},
			{^uint32(0), true}, {0, false}, {0, false}, {1, false}, {1, false}, {2, true},
		} {
			if s.changed(test.sequence) != test.changed {
				t.Fatalf("initial=%d sequence=%d: want changed=%v", first, test.sequence, test.changed)
			}
		}
	}
	// Keep these under the existing exact-name Windows CI filter.
	t.Run("admission", checkClipboardAdmission)
	t.Run("first input and reconnect", checkClipboardFirstInput)
	t.Run("retry and echo", checkClipboardRetryAndEcho)
	t.Run("copy on close", checkClipboardCopyOnClose)
	t.Run("formats", checkClipboardFormats)
	t.Run("unstable read", checkClipboardUnstableRead)
	t.Run("delayed owner", checkClipboardDelayedRead)
	t.Run("late change", checkClipboardBeforePublish)
	t.Run("account desktop", checkClipboardDesktop)
	t.Run("TCP text only", func(t *testing.T) {
		f := &fakeHostClipboard{seq: 43}
		s := f.connect(t)
		s.clipboardTextOnly = true
		f.seq++
		f.data = clipData{pix: []byte{2, 3, 4, 255}, w: 1, h: 1}
		f.tick(t, s)
		f.tick(t, s)
		if f.reads != 0 {
			t.Fatal("read an image the peer cannot consume")
		}
		f.seq++
		f.data.text = "text with an image"
		f.tick(t, s, clipData{text: f.data.text})
		if f.reads != 1 {
			t.Fatal("text or image read count", f.reads)
		}
	})
}

// No global hooks, OS clipboard, sockets or timers. Each tick writes the
// production TCP framing into wire; failed setters report no sequence.
type fakeHostClipboard struct {
	net.Conn
	wire                   bytes.Buffer
	seq                    uint32
	data                   clipData
	busy                   bool
	queries, reads, writes int
	duringRead             func()
	afterWrite             func()
}

func (f *fakeHostClipboard) Write(b []byte) (int, error)      { return f.wire.Write(b) }
func (f *fakeHostClipboard) SetWriteDeadline(time.Time) error { return nil }

func (f *fakeHostClipboard) ops() *clipboardOps {
	read := func() clipData {
		f.reads++
		if f.busy {
			return clipData{}
		}
		v := f.data
		if fn := f.duringRead; fn != nil {
			f.duringRead = nil
			fn()
		}
		return v
	}
	write := func(v clipData) uint32 {
		f.writes++
		if f.busy {
			return 0
		}
		f.seq++
		f.data = v
		written := f.seq
		if f.afterWrite != nil {
			f.afterWrite()
		}
		return written
	}
	return &clipboardOps{
		sequence: func() uint32 { f.queries++; return f.seq },
		has: func(format uintptr) bool {
			return format == clipUnicodeText && f.data.text != "" || format == clipDIB && f.data.pix != nil
		},
		text: func() (string, error) {
			v := read()
			if f.busy {
				return "", io.ErrNoProgress
			}
			return v.text, nil
		},
		image: func() ([]byte, int, int, error) {
			v := read()
			if f.busy {
				return nil, 0, 0, io.ErrNoProgress
			}
			return v.pix, v.w, v.h, nil
		},
		setText:  func(text string) uint32 { return write(clipData{text: text}) },
		setImage: func(pix []byte, w, h int) uint32 { return write(clipData{pix: pix, w: w, h: h}) },
	}
}

func (f *fakeHostClipboard) connect(t *testing.T) *session {
	t.Helper()
	s := &session{c: f}
	if !s.initClipboard(f.ops()) {
		t.Fatal("full control session refused clipboard")
	}
	return s
}

// An omitted expectation means that not even a message header may escape.
func (f *fakeHostClipboard) tick(t *testing.T, s *session, want ...clipData) {
	t.Helper()
	if err := s.clipTick(); err != nil {
		t.Fatal(err)
	}
	if len(want) != 0 {
		typ, err := proto.ReadType(&f.wire)
		if err != nil {
			t.Fatalf("missing clipboard message: %v", err)
		}
		body, err := proto.ReadBlob(&f.wire, 8<<20)
		if err != nil {
			t.Fatal(err)
		}
		v := want[0]
		if v.pix != nil {
			pix, w, h, err := codec.DecodePNG(body)
			if typ != proto.CtrlClipImage || err != nil || w != v.w || h != v.h || !bytes.Equal(pix, v.pix) {
				t.Fatalf("wrong bitmap: type=%d size=%dx%d err=%v", typ, w, h, err)
			}
		} else if typ != proto.CtrlClipText || string(body) != v.text {
			t.Fatalf("wrong text: type=%d bytes=%d", typ, len(body))
		}
	}
	if f.wire.Len() != 0 {
		t.Fatalf("%d unexpected clipboard bytes", f.wire.Len())
	}
}

func checkClipboardDelayedRead(t *testing.T) {
	for _, mode := range []string{"text", "image", "stop"} {
		t.Run(mode, func(t *testing.T) {
			f := &fakeHostClipboard{seq: 71}
			s := f.connect(t)
			f.seq++
			f.data.text = "uncommitted"
			if mode == "image" {
				f.data = clipData{pix: []byte{3, 2, 1, 255}, w: 1, h: 1}
			}
			reading, release := make(chan struct{}), make(chan struct{})
			f.duringRead = func() { close(reading); <-release }
			done := make(chan error, 1)
			go func() { done <- s.clipTick() }()
			<-reading
			if mode == "stop" {
				s.stop.Store(true)
			} else {
				wrote := make(chan struct{})
				go func() { s.applyClipboard(clipData{text: "incoming"}); close(wrote) }()
				select {
				case <-wrote:
				case <-time.After(2 * time.Second):
					close(release)
					<-done
					<-wrote
					t.Fatal("control reader waited for delayed rendering")
				}
			}
			close(release)
			if err := <-done; err != nil || f.wire.Len() != 0 {
				t.Fatalf("stale sample published: err=%v bytes=%d", err, f.wire.Len())
			}
			f.tick(t, s)
			if mode != "stop" && (f.writes != 1 || f.data.text != "incoming") {
				t.Fatal("incoming copy lost")
			}
		})
	}
}

func checkClipboardAdmission(t *testing.T) {
	done := make(chan struct{})
	close(done)
	for name, s := range map[string]*session{
		"watch":         {watchOnly: true},
		"limited":       {limitedAssist: true},
		"web":           {h: &Host{webInvite: true}},
		"input stopped": {inputStopped: true},
		"revoked":       {inputLocalDone: done},
		"peer closed":   {inputPeerDone: done},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeHostClipboard{seq: 43}
			if s.initClipboard(f.ops()) {
				t.Fatal("started a restricted clipboard")
			}
			s.applyClipboard(clipData{text: "remote"})
			f.tick(t, s)
			if f.queries+f.reads+f.writes != 0 {
				t.Fatal("accessed clipboard without permission")
			}
		})
	}
}

func checkClipboardFirstInput(t *testing.T) {
	f := &fakeHostClipboard{seq: 43, data: clipData{text: "before connection"}}
	s := f.connect(t)
	if f.queries != 1 || f.reads != 0 {
		t.Fatal("admission must take only a synchronous sequence snapshot")
	}
	// The fake keyboard completes the copy before the first poll can run.
	s.heldKey = make(map[heldKeyID]heldKey)
	s.inputOps = &sessionInputOps{key: func(key, scan int, down, extended bool) {
		if key == 'C' && down {
			f.seq++
			f.data = clipData{text: "first copy"}
		}
	}}
	s.applyInput(proto.InputEvent{Type: proto.InKey, P1: 'C', P3: 1})
	f.tick(t, s, clipData{text: "first copy"})
	f.tick(t, s)
	s.stop.Store(true)
	f.seq++
	f.data = clipData{text: "between connections"}
	f.tick(t, s)
	s = f.connect(t)
	f.tick(t, s)
	if f.reads != 1 {
		t.Fatal("re-read a baseline or a stopped clipboard")
	}
}

func checkClipboardRetryAndEcho(t *testing.T) {
	for name, v := range map[string]clipData{
		"text":  {text: "同一段文字"},
		"image": {pix: []byte{7, 13, 42, 255}, w: 1, h: 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeHostClipboard{data: v}
			s := f.connect(t)
			f.tick(t, s) // zero is not a baseline
			f.seq = 43
			f.tick(t, s)
			f.tick(t, s)
			if f.reads != 0 {
				t.Fatal("fetched pre-session data")
			}
			f.seq, f.busy = 44, true
			f.tick(t, s)
			f.tick(t, s)
			s.applyClipboard(v) // a failed setter must not consume 44
			f.busy = false
			f.tick(t, s, v)
			f.tick(t, s)
			if f.reads != 3 {
				t.Fatalf("reads = %d; want two retries and one success", f.reads)
			}
			s.applyClipboard(v)
			f.tick(t, s)
			if f.writes != 2 || f.reads != 3 {
				t.Fatal("failed to suppress the remote write by sequence")
			}
			f.seq++ // explicit local re-copy of the same bytes is a new event
			f.tick(t, s, v)
			f.seq = ^uint32(0)
			s.applyClipboard(v) // setter cannot report a usable sequence
			f.tick(t, s)
			f.seq = 1
			f.tick(t, s)
			f.seq++
			f.tick(t, s, v)
		})
	}
}

func checkClipboardCopyOnClose(t *testing.T) {
	for name, v := range map[string]clipData{
		"text":  {text: "same bytes"},
		"image": {pix: []byte{1, 2, 3, 255}, w: 1, h: 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeHostClipboard{seq: 43}
			s := f.connect(t)
			f.afterWrite = func() { f.seq++ } // local re-copy before the setter returns
			s.applyClipboard(v)
			f.tick(t, s, v)
			f.tick(t, s)
			f.seq = 0
			f.tick(t, s)
			f.tick(t, s)
			f.seq = 99
			f.tick(t, s) // first known sequence is only a baseline
			if f.reads != 1 {
				t.Fatal("read a baseline or lost the immediate local copy")
			}
			f.seq++
			f.tick(t, s, v)
		})
	}
}

func checkClipboardFormats(t *testing.T) {
	f := &fakeHostClipboard{seq: 43}
	s := f.connect(t)
	f.seq++
	f.tick(t, s) // no format visible yet
	f.data = clipData{text: "preferred", pix: []byte{3, 2, 1, 255}, w: 1, h: 1}
	f.busy = true
	f.tick(t, s)
	f.busy = false
	f.tick(t, s, clipData{text: "preferred"})
	if f.reads != 2 {
		t.Fatal("attempted image fallback while text was busy or available")
	}
	f.seq++
	f.data.text = strings.Repeat("x", (1<<20)+1)
	f.tick(t, s, clipData{pix: f.data.pix, w: 1, h: 1})
	f.seq++
	f.data = clipData{pix: []byte{1}, w: 10000, h: 10000}
	f.tick(t, s)
	reads := f.reads
	f.tick(t, s)
	if f.reads != reads {
		t.Fatal("repeated an over-budget bitmap read")
	}
	f.seq++
	f.data = clipData{pix: []byte{1}, w: 1, h: 1}
	f.tick(t, s)
	f.tick(t, s)
	if f.reads != reads+1 {
		t.Fatal("repeated a permanently incomplete bitmap")
	}
	f.seq++
	f.data = clipData{text: "present but empty"}
	s.clipboard.ops.text = func() (string, error) { f.reads++; return "", nil }
	f.tick(t, s)
	f.tick(t, s)
	if f.reads != reads+2 {
		t.Fatal("repeated a stable empty text read")
	}
}

func checkClipboardUnstableRead(t *testing.T) {
	for name, v := range map[string]clipData{
		"text":  {text: "old"},
		"image": {pix: []byte{22, 33, 44, 255}, w: 1, h: 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeHostClipboard{seq: 43, data: v}
			s := f.connect(t)
			f.seq = 44
			f.duringRead = func() { f.seq = 0 }
			f.tick(t, s)
			f.seq = 44
			f.tick(t, s, v) // the uncertain sample did not consume 44
			f.seq++
			f.duringRead = func() {
				f.seq++
				f.data = clipData{text: "newer"}
			}
			f.tick(t, s)
			f.tick(t, s, clipData{text: "newer"})
			f.tick(t, s)
		})
	}
}

func checkClipboardBeforePublish(t *testing.T) {
	f := &fakeHostClipboard{seq: 43, data: clipData{pix: []byte{1, 2, 3, 255}, w: 1, h: 1}}
	s := f.connect(t)
	f.seq++
	// Force a peer write between sampling and publication. The reader owns
	// the clipboard mutex while it signals us; it must release that mutex
	// before waiting for the wire, or the control reader cannot make progress.
	sampled := make(chan struct{})
	done := make(chan error, 1)
	f.duringRead = func() { close(sampled) }
	s.wmu.Lock()
	go func() { done <- s.clipTick() }()
	select {
	case <-sampled:
		s.applyClipboard(clipData{text: "peer"})
		s.wmu.Unlock()
	case err := <-done:
		s.wmu.Unlock()
		t.Fatalf("poll ended before the bitmap read: %v", err)
	}
	if err := <-done; err != nil || f.wire.Len() != 0 {
		t.Fatalf("stale bitmap escaped: bytes=%d err=%v", f.wire.Len(), err)
	}
	f.tick(t, s)
	f.seq++
	f.duringRead = func() { s.stop.Store(true) }
	f.tick(t, s)
	s.applyClipboard(clipData{text: "too late"})
	if f.writes != 1 {
		t.Fatal("wrote to stopped clipboard")
	}
}

type clipboardDesktopPeer struct {
	nat.DesktopLink
	wire     *bytes.Buffer
	incoming []byte
}

func (p *clipboardDesktopPeer) WriteControl(_ context.Context, typ uint32, body []byte) error {
	// Record the typed message in the same memory-only log as the TCP fake.
	return proto.WriteMsg(p.wire, typ, body)
}

func (p *clipboardDesktopPeer) ReadControl(context.Context) (nat.DesktopMessage, error) {
	if p.incoming == nil {
		return nat.DesktopMessage{}, io.EOF
	}
	b := p.incoming
	p.incoming = nil
	return nat.DesktopMessage{Type: proto.CtrlClipText, Payload: b}, nil
}

func checkClipboardDesktop(t *testing.T) {
	f := &fakeHostClipboard{seq: 43}
	peer := &clipboardDesktopPeer{wire: &f.wire, incoming: proto.Blob([]byte("peer"))}
	s := &session{desktop: &desktopMediaLink{ctx: t.Context(), peer: peer}}
	if !s.initClipboard(f.ops()) {
		t.Fatal("desktop clipboard unavailable")
	}
	if err := s.desktopControlLoop(t.Context()); err != io.EOF || f.data.text != "peer" {
		t.Fatalf("handling peer text: %v", err)
	}
	for _, text := range []string{"invalid\xfftext", "null\x00text", strings.Repeat("x", proto.DesktopClipboardBytes+1)} {
		s.applyClipboard(clipData{text: text})
	}
	if f.data.text != "peer" || f.writes != 1 {
		t.Fatal("applied a damaged or oversized text")
	}
	f.tick(t, s)
	f.seq++
	f.data = clipData{pix: []byte{10, 20, 30, 255}, w: 1, h: 1}
	f.tick(t, s)
	if f.reads != 0 {
		t.Fatal("public desktop read a bitmap or re-read the peer's text")
	}
	f.seq++
	f.data.text = "local"
	f.tick(t, s, clipData{text: "local"})
	for _, n := range []int{8192, 8193, 61432, 61433, clipMaxText, 5} {
		f.seq++
		f.data.text = "文" + strings.Repeat("x", n-len("文"))
		if n <= 8192 {
			f.tick(t, s, clipData{text: f.data.text})
		} else {
			f.tick(t, s)
		}
		f.tick(t, s)
	}
	if f.reads != 7 {
		t.Fatalf("expected one read per new text, got %d", f.reads)
	}
}
