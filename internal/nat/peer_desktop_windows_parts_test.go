package nat

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"net"
	"strings"
	"testing"
	"time"

	"opengv/internal/proto"
)

func TestDesktopAppWindowControlDirections(t *testing.T) {
	key := proto.WindowStream{ID: 7, Stream: 3}
	request := proto.AppWindowRequest{WindowStream: key, Op: proto.WindowText, Text: strings.Repeat("a", proto.MaxAppWindowTextBytes)}
	raw := request.Marshal()
	blob := proto.Blob(raw)
	if len(raw) != proto.MaxAppWindowRequest || !validDesktopMessage(true, proto.CtrlAppWindowRequest, blob) ||
		validDesktopMessage(false, proto.CtrlAppWindowRequest, blob) {
		t.Fatal("maximum request must be accepted only from the controller")
	}
	for name, b := range map[string][]byte{
		"raw request":    raw,
		"bad length":     blob[:len(blob)-1],
		"too long":       proto.Blob(append(raw, 'x')),
		"invalid stream": proto.Blob(proto.AppWindowRequest{Op: proto.WindowPull}.Marshal()),
	} {
		if validDesktopMessage(true, proto.CtrlAppWindowRequest, b) {
			t.Errorf("accepted %s", name)
		}
	}

	// The legacy reply types remain LAN-only, even for tiny replies.
	list := []byte(`{"denied":true}`)
	frame := proto.AppWindowFrame{WindowStream: key, Status: proto.WindowGone}.Marshal()
	for typ, data := range map[uint32][]byte{proto.CtrlAppWindowList: list, proto.CtrlAppWindowFrame: frame} {
		for _, controller := range []bool{true, false} {
			if validDesktopMessage(controller, typ, proto.Blob(data)) || validDesktopMessage(controller, typ, data) {
				t.Errorf("accepted unfragmented LAN reply %d from controller=%v", typ, controller)
			}
		}
		err := proto.WriteAppWindowParts(typ, data, func(part []byte) error {
			if !validDesktopMessage(false, proto.CtrlAppWindowPart, part) || validDesktopMessage(true, proto.CtrlAppWindowPart, part) {
				t.Errorf("part for %d must travel only from host to controller", typ)
			}
			for _, bad := range [][]byte{proto.Blob(part), part[:len(part)-1], make([]byte, 8193)} {
				if validDesktopMessage(false, proto.CtrlAppWindowPart, bad) {
					t.Errorf("accepted malformed part for %d (%d bytes)", typ, len(bad))
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// Local signaling and real UDP/ICE, DTLS and SCTP. No discovery servers,
// desktop capture, OS input or accounts are involved.
func appWindowLoopback(t *testing.T, ctx context.Context) (*SwitchLink, *SwitchLink) {
	t.Helper()
	key, err := GenerateProbeKey()
	if err != nil {
		t.Fatal(err)
	}
	open := func(controller bool) *DesktopPeer {
		t.Helper()
		p, err := NewDesktopPeer(key, controller, ProbeOptions{LoopbackOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		return p
	}
	ctl, host := open(true), open(false)
	offer, err := ctl.Offer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := host.Answer(ctx, offer)
	if err != nil {
		t.Fatal(err)
	}
	if err := ctl.ApplyAnswer(answer); err != nil {
		t.Fatal(err)
	}
	req := proto.Blob(proto.AppWindowRequest{Op: proto.WindowList}.Marshal())
	if err := ctl.WriteControl(ctx, proto.CtrlAppWindowRequest, req); err != ErrDesktopNotAdmitted {
		t.Fatalf("request before admission: %v", err)
	}
	granted := make(chan error, 1)
	go func() { granted <- host.Grant(ctx, func(context.Context) error { return nil }) }()
	if err := ctl.WaitGrant(ctx); err != nil {
		t.Fatal("controller admission:", err)
	}
	if err := <-granted; err != nil {
		t.Fatal("host admission:", err)
	}
	for _, p := range []*DesktopPeer{ctl, host} {
		pair, err := p.pc.SCTP().Transport().ICETransport().GetSelectedCandidatePair()
		if err != nil || !desktopDirectPair(pair) || !net.ParseIP(pair.Local.Address).IsLoopback() || !net.ParseIP(pair.Remote.Address).IsLoopback() {
			t.Fatalf("expected a selected UDP loopback pair: %v", err)
		}
		if !p.control.Ordered() || p.control.MaxRetransmits() != nil || p.control.MaxPacketLifeTime() != nil {
			t.Fatal("AppWindow parts require reliable, ordered control")
		}
	}
	viewer, sender := NewSwitchLink(ctl, true), NewSwitchLink(host, false)
	t.Cleanup(viewer.Close)
	t.Cleanup(sender.Close)
	return viewer, sender
}

func TestDesktopAppWindowPartsICELoopback(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ctl, host := appWindowLoopback(t, ctx)
	read := func(peer *SwitchLink, want uint32) []byte {
		t.Helper()
		m, err := peer.ReadControl(ctx)
		if err != nil || m.Type != want {
			t.Fatalf("read type %d: got %d, err=%v", want, m.Type, err)
		}
		return m.Payload
	}
	var a proto.AppWindowAssembler
	exchange := func(q proto.AppWindowRequest, typ uint32, body []byte) []byte {
		t.Helper()
		req := proto.Blob(q.Marshal())
		if err := host.WriteControl(ctx, proto.CtrlAppWindowRequest, req); err != errDesktopMessage {
			t.Fatalf("reverse request: %v", err)
		}
		if err := ctl.WriteControl(ctx, proto.CtrlAppWindowRequest, req); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(read(host, proto.CtrlAppWindowRequest), req) {
			t.Fatal("lost the request blob prefix or body")
		}

		const payload = 8192 - 12
		parts := 0
		err := proto.WriteAppWindowParts(typ, body, func(part []byte) error {
			if parts == 0 {
				if err := ctl.WriteControl(ctx, proto.CtrlAppWindowPart, part); err != errDesktopMessage {
					t.Fatalf("reverse part: %v", err)
				}
			}
			if err := host.WriteControl(ctx, proto.CtrlAppWindowPart, part); err != nil {
				return err
			}
			parts++
			if parts == 1 && len(body) > payload {
				if err := ctl.WriteControl(ctx, proto.CtrlPing, nil); err != nil {
					return err
				}
				if len(read(host, proto.CtrlPing)) != 0 {
					t.Fatal("unexpected ping payload")
				}
				return host.WriteControl(ctx, proto.CtrlPong, nil)
			}
			return nil
		})
		if err != nil || parts != (len(body)+payload-1)/payload {
			t.Fatalf("sent %d parts for %d bytes: %v", parts, len(body), err)
		}
		var data []byte
		for i := range parts {
			part := read(ctl, proto.CtrlAppWindowPart)
			at := i * payload
			end := min(at+payload, len(body))
			if len(part) != 12+end-at || len(part)+5 > desktopMaxControl || !bytes.Equal(part[12:], body[at:end]) {
				t.Fatalf("part %d: got %d bytes, want 12 + %d", i, len(part), end-at)
			}
			gotType, got, err := a.Push(part)
			if err != nil {
				t.Fatalf("part %d: %v", i, err)
			}
			if i == parts-1 {
				if gotType != typ || !bytes.Equal(got, body) {
					t.Fatalf("reassembled type %d, %d bytes; want %d, %d bytes", gotType, len(got), typ, len(body))
				}
				data = got
			} else if gotType != 0 || got != nil {
				t.Fatalf("part %d published an incomplete reply", i)
			}
			if i == 0 && parts > 1 && len(read(ctl, proto.CtrlPong)) != 0 {
				t.Fatal("unexpected pong payload")
			}
		}
		t.Logf("loopback type %d: %d bytes in %d parts, final payload %d bytes", typ, len(body), parts, len(body)-(parts-1)*payload)
		return data
	}

	list := []byte(`{"native":true,"windows":[{"id":7,"title":"fixture","width":320,"height":240}]}`)
	catalog, err := proto.ParseAppWindowList(exchange(proto.AppWindowRequest{Op: proto.WindowList}, proto.CtrlAppWindowList, list))
	if err != nil || !catalog.Native || len(catalog.Windows) != 1 || catalog.Windows[0].ID != 7 {
		t.Fatalf("catalog: %+v, %v", catalog, err)
	}
	img := image.NewGray(image.Rect(0, 0, 320, 240))
	for i := range img.Pix {
		img.Pix[i] = byte(i*37 + i/img.Stride)
	}
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, img, nil); err != nil || jpg.Len() <= 2*8180 {
		t.Fatalf("expected a multi-part JPEG: %d bytes, %v", jpg.Len(), err)
	}
	key := proto.WindowStream{ID: catalog.Windows[0].ID, Stream: 3}
	q := proto.AppWindowRequest{WindowStream: key, Op: proto.WindowPullNative, Width: 320, Height: 240}
	f := proto.AppWindowFrame{WindowStream: key, Status: proto.WindowImage, JPEG: jpg.Bytes(),
		Native: &proto.NativeWindowInfo{Width: 320, Height: 240, DPI: 96, Title: "fixture"}}
	got, err := proto.ParseAppWindowFrame(exchange(q, proto.CtrlAppWindowFrame, f.Marshal()))
	if err != nil || got.WindowStream != key || got.Status != f.Status || got.Native == nil || got.Native.Title != f.Native.Title || !bytes.Equal(got.JPEG, jpg.Bytes()) {
		t.Fatalf("native frame did not survive ICE: %v", err)
	}
}

// A single maximum-sized reply exceeds a control queue. Drain concurrently,
// exactly as the desktop reader does, across multiple back-to-back streams.
func TestDesktopAppWindowBurstICELoopback(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	ctl, host := appWindowLoopback(t, ctx)
	sent := make(chan error, 1)
	go func() {
		for i := range proto.MaxAppWindows {
			b := bytes.Repeat([]byte{byte(i + 1)}, proto.MaxAppWindowFrame)
			parts := 0
			err := proto.WriteAppWindowParts(proto.CtrlAppWindowFrame, b, func(part []byte) error {
				if err := host.WriteControl(ctx, proto.CtrlAppWindowPart, part); err != nil {
					return err
				}
				parts++
				if parts == 64 {
					return host.WriteControl(ctx, proto.CtrlPong, nil)
				}
				return nil
			})
			if err != nil {
				sent <- err
				return
			}
		}
		sent <- nil
	}()
	var a proto.AppWindowAssembler
	for i := range proto.MaxAppWindows {
		for j := range 98 { // 97 parts and one interleaved pong
			m, err := ctl.ReadControl(ctx)
			if err != nil {
				t.Fatalf("reply %d, message %d: %v", i, j, err)
			}
			if j == 64 && m.Type == proto.CtrlPong {
				continue
			}
			typ, data, err := a.Push(m.Payload)
			if m.Type != proto.CtrlAppWindowPart || err != nil || (j != 97 && data != nil) {
				t.Fatalf("reply %d, unexpected message %d: %d, %v", i, j, m.Type, err)
			}
			if j == 97 && (typ != proto.CtrlAppWindowFrame || !bytes.Equal(data, bytes.Repeat([]byte{byte(i + 1)}, proto.MaxAppWindowFrame))) {
				t.Fatalf("mixed or incomplete stream %d", i)
			}
		}
	}
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
}
