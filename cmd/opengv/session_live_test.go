package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"opengv/internal/desktopcore"
	"opengv/internal/desktopui"
	"opengv/internal/host"
	"opengv/internal/ident"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

func TestLiveSessionNoActiveDisplay(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	if err := peer.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := negotiateSession(client, "", nil, false, nil); done <- err }()
	if err := expectFixtureWord(peer, proto.CtrlHello, proto.ProtoVersion); err != nil {
		t.Fatal(err)
	}
	if err := proto.WriteMsg(peer, proto.CtrlAuthResult, proto.U32(proto.AuthOK)); err != nil {
		t.Fatal(err)
	}
	if err := expectSessionMessage(peer, proto.CtrlClientInfo); err != nil {
		t.Fatal(err)
	}
	if _, err := proto.ReadBlob(peer, 8192); err != nil {
		t.Fatal(err)
	}
	if err := proto.WriteMsg(peer, proto.CtrlDisplayList, proto.DisplayList(nil)); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, host.ErrNoActiveDisplay) {
			t.Fatalf("zero outputs: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("waited for a display selection on an empty list")
	}
}

func TestLiveSessionConnectionRoutes(t *testing.T) {
	for _, tt := range []struct {
		ip, transport, version string
	}{
		{"127.0.0.1", "LAN P2P", "IPv4"},
		{"192.168.1.20", "LAN P2P", "IPv4"},
		{"fe80::1", "LAN P2P", "IPv6"},
		{"203.0.113.3", "UDP 直连", "IPv4"},
	} {
		t.Run(tt.ip, func(t *testing.T) {
			got := directSessionConnection(&net.TCPAddr{IP: net.ParseIP(tt.ip), Port: 47000})
			want := desktopui.SessionConnection{Encryption: "无", Transport: tt.transport, IPVersion: tt.version}
			if got != want {
				t.Fatalf("LAN connection = %+v; want %+v", got, want)
			}
		})
	}
	for _, tt := range []struct {
		name, route, a, b, family          string
		transport, pair, version, evidence string
	}{
		{"IPv4 host", "direct", "host", "host", "IPv4", "ICE 直连", "host / host", "IPv4", "IPv4 主机候选直连"},
		{"IPv4 server reflexive", "direct", "host", "srflx", "IPv4", "UDP P2P", "host / srflx", "IPv4", "IPv4 反射候选直连"},
		{"IPv4 peer reflexive", "direct", "prflx", "host", "IPv4", "UDP P2P", "prflx / host", "IPv4", "IPv4 反射候选直连"},
		{"IPv6 reflexive", "direct", "srflx", "prflx", "IPv6", "UDP P2P", "srflx / prflx", "IPv6", "IPv6 直连"},
		{"IPv6 host", "direct", "host", "host", "IPv6", "ICE 直连", "host / host", "IPv6", "IPv6 直连"},
		{"TURN", "relay", "relay", "host", "mixed", "UDP relay", "relay / host", "IPv4 / IPv6", "TURN 中继"},
		{"unknown family", "direct", "host", "host", "unknown", "ICE 直连", "host / host", "", "非中继直连"},
		{"mixed family", "direct", "host", "srflx", "mixed", "UDP P2P", "host / srflx", "IPv4 / IPv6", "非中继直连"},
		{"missing pair", "direct", "srflx", "", "IPv4", desktopui.SessionTransportUnavailable, "", "", ""},
		{"unknown candidate", "direct", "host", "unknown", "IPv4", desktopui.SessionTransportUnavailable, "", "", ""},
		{"contradictory direct", "direct", "relay", "srflx", "IPv4", desktopui.SessionTransportUnavailable, "", "", ""},
		{"contradictory relay", "relay", "host", "srflx", "IPv4", desktopui.SessionTransportUnavailable, "", "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := accountDesktopConnection(nat.ProbeResult{Route: tt.route, LocalCandidate: tt.a, RemoteCandidate: tt.b, AddressFamily: tt.family})
			want := desktopui.SessionConnection{Encryption: "DTLS", Encrypted: true, Transport: tt.transport, ICEPair: tt.pair, IPVersion: tt.version, PathEvidence: tt.evidence}
			if got != want {
				t.Fatalf("account connection = %+v; want %+v", got, want)
			}
		})
	}
}

func TestAccountDesktopRouteRefresh(t *testing.T) {
	for _, policy := range []string{"", "仅直连（禁用 TURN）"} {
		facts := desktopui.SessionConnection{DeviceID: "123456789", Version: "test-version", OS: "Windows", Codec: "H.264", Encryption: "DTLS", Encrypted: true, ICEPolicy: policy}
		conn := facts
		for _, tt := range []struct {
			name                              string
			route                             nat.ProbeResult
			transport, pair, family, evidence string
		}{
			{"initial host pair", nat.ProbeResult{Route: "direct", LocalCandidate: "host", RemoteCandidate: "host", AddressFamily: "IPv4"}, "ICE 直连", "host / host", "IPv4", "IPv4 主机候选直连"},
			{"unavailable", nat.ProbeResult{}, desktopui.SessionTransportUnavailable, "", "", ""},
			{"recovered reflexive", nat.ProbeResult{Route: "direct", LocalCandidate: "srflx", RemoteCandidate: "srflx", AddressFamily: "IPv4"}, "UDP P2P", "srflx / srflx", "IPv4", "IPv4 反射候选直连"},
			{"unavailable after recovery", nat.ProbeResult{}, desktopui.SessionTransportUnavailable, "", "", ""},
		} {
			setAccountDesktopRoute(&conn, tt.route)
			want := facts
			want.Transport, want.ICEPair, want.IPVersion, want.PathEvidence = tt.transport, tt.pair, tt.family, tt.evidence
			if conn != want {
				t.Fatalf("%s (policy %q): connection = %+v; want %+v", tt.name, policy, conn, want)
			}
		}
	}
}

func TestLivePeerInfoPreservesLocalConnectionFacts(t *testing.T) {
	body, err := json.Marshal(ident.PeerInfo{
		DeviceID: "987654321", DeviceName: "Reported peer", Version: "test-version", OS: "test-OS",
		Encoder: "H.264 · MF", Encryption: "forged metadata", Transport: "forged metadata", DisplaySwitchV1: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name             string
		peer             nat.DesktopLink
		conn             desktopui.SessionConnection
		wantID, wantName string
	}{
		{"legacy", nil, directSessionConnection(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}), "987654321", "Reported peer"},
		{"account", &nat.DesktopPeer{}, desktopui.SessionConnection{DeviceID: "123456789", Encryption: "DTLS", Encrypted: true, Transport: "UDP relay", IPVersion: "IPv4", ICEPair: "relay / relay"}, "123456789", "Account peer"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := &livePresenter{model: liveSessionModel{peerName: "Account peer", conn: tt.conn}, schedule: func(func()) {}}
			l := &liveLink{desktop: tt.peer, presenter: p}
			l.applyPeerInfo(body)
			want := tt.conn
			want.DeviceID, want.Version, want.OS, want.Codec = tt.wantID, "test-version", "test-OS", "H.264 · MF"
			if p.model.conn != want || p.model.peerName != tt.wantName || !p.model.displaySwitchV1 {
				t.Fatalf("reported metadata changed local facts: connection %+v, name %q; want %+v, %q", p.model.conn, p.model.peerName, want, tt.wantName)
			}
		})
	}
}

func TestLiveSessionNegotiatesAfterConsent(t *testing.T) {
	client, host := net.Pipe()
	defer client.Close()
	defer host.Close()
	if err := host.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	const password = " 访问口令 & "
	identity := []byte("test-device")
	server := proto.ServerInfo{VideoPort: 47131, AudioPort: 47132, Width: 1920, Height: 1080, FPS: 120, BitrateKbps: 14000}
	display := proto.DisplayDesc{Name: "Test monitor", Width: 1920, Height: 1080}
	done := make(chan error, 1)
	go func() {
		done <- serveConsentFixture(host, password, identity, false, proto.MediaBinding{}, display, server, proto.DisplayDesc{Name: "Second monitor", Width: 1280, Height: 720})
	}()
	waits := 0
	got, err := negotiateSession(client, password, identity, false, func() { waits++ })
	if hostErr := <-done; hostErr != nil {
		t.Fatal(hostErr)
	}
	if err != nil || waits != 1 || got.peerName != "Test peer" || got.server != server || len(got.displays) != 2 || got.displays[0] != display || got.displays[1].Name != "Second monitor" || got.displayIndex != 0 {
		t.Fatalf("negotiated = %+v, waits = %d, err = %v", got, waits, err)
	}
}

func serveConsentFixture(c net.Conn, password string, identity []byte, watchOnly bool, binding proto.MediaBinding, display proto.DisplayDesc, server proto.ServerInfo, extraDisplays ...proto.DisplayDesc) error {
	hello := uint32(proto.CtrlHello)
	if watchOnly {
		hello = proto.CtrlWatchHello
	}
	if err := expectFixtureWord(c, hello, proto.ProtoVersion); err != nil {
		return err
	}
	if watchOnly {
		if err := proto.WriteMsg(c, proto.CtrlWatchReady, nil); err != nil {
			return err
		}
	}
	if err := proto.WriteMsg(c, proto.CtrlAuthResult, proto.U32(proto.AuthRequired)); err != nil {
		return err
	}
	if err := expectSessionMessage(c, proto.CtrlAuthReq); err != nil {
		return err
	}
	if b, err := proto.ReadBlob(c, maxSessionPassword); err != nil || string(b) != password {
		return fmt.Errorf("fixture did not receive the expected password bytes: %v", err)
	}
	for _, code := range []uint32{proto.AuthWait, proto.AuthWait, proto.AuthOK} {
		if err := proto.WriteMsg(c, proto.CtrlAuthResult, proto.U32(code)); err != nil {
			return err
		}
	}
	if err := expectSessionMessage(c, proto.CtrlClientInfo); err != nil {
		return err
	}
	clientInfo, err := proto.ReadBlob(c, 8192)
	if err != nil || len(clientInfo) == 0 || (identity != nil && !bytes.Equal(clientInfo, identity)) {
		return fmt.Errorf("fixture did not receive device metadata: %v", err)
	}
	if binding != (proto.MediaBinding{}) {
		var client ident.PeerInfo
		if err := json.Unmarshal(clientInfo, &client); err != nil || !client.MediaBindingV1 {
			return fmt.Errorf("fixture client did not advertise media binding: %v", err)
		}
	}
	if err := proto.WriteMsg(c, proto.CtrlHostInfo, proto.Blob([]byte("Test peer"))); err != nil {
		return err
	}
	if err := proto.WriteMsg(c, proto.CtrlDisplayList, proto.DisplayList(append([]proto.DisplayDesc{display}, extraDisplays...))); err != nil {
		return err
	}
	if err := expectFixtureWord(c, proto.CtrlSelectDisplay, 0); err != nil {
		return err
	}
	if err := proto.WriteMsg(c, proto.CtrlServerInfo, server.Marshal()); err != nil {
		return err
	}
	if binding != (proto.MediaBinding{}) {
		if err := proto.WriteMsg(c, proto.CtrlMediaBinding, binding[:]); err != nil {
			return err
		}
	}
	return proto.WriteMsg(c, proto.CtrlVideoCodecData, proto.Blob(nil))
}

func expectFixtureWord(c net.Conn, kind, word uint32) error {
	if err := expectSessionMessage(c, kind); err != nil {
		return err
	}
	b, err := proto.ReadN(c, 4)
	if err != nil {
		return err
	}
	if got := binary.LittleEndian.Uint32(b); got != word {
		return fmt.Errorf("message %d: got %d, want %d", kind, got, word)
	}
	return nil
}

func TestLiveSessionStopsWaitingOnLocalClose(t *testing.T) {
	client, host := net.Pipe()
	defer client.Close()
	defer host.Close()
	if err := host.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := negotiateSession(client, "", nil, false, func() { _ = client.Close() })
		done <- err
	}()
	if err := expectFixtureWord(host, proto.CtrlHello, proto.ProtoVersion); err != nil {
		t.Fatal(err)
	}
	if err := proto.WriteMsg(host, proto.CtrlAuthResult, proto.U32(proto.AuthWait)); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("closed consent connection reported success")
		}
	case <-time.After(time.Second):
		t.Fatal("negotiation stayed blocked after close")
	}
}

func TestLiveSessionHandlesDeclinedConsent(t *testing.T) {
	client, host := net.Pipe()
	defer client.Close()
	defer host.Close()
	if err := host.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := negotiateSession(client, "", nil, false, nil)
		done <- err
	}()
	if err := expectFixtureWord(host, proto.CtrlHello, proto.ProtoVersion); err != nil {
		t.Fatal(err)
	}
	for _, code := range []uint32{proto.AuthWait, proto.AuthRejected} {
		if err := proto.WriteMsg(host, proto.CtrlAuthResult, proto.U32(code)); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "未同意") {
			t.Fatalf("declined consent = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("negotiation did not handle host's consent decision")
	}
}

func liveTestFragment(id, index, count uint16, payload []byte) []byte {
	h := proto.VideoFragHdr{FrameID: id, FragIdx: index, FragCount: count, PayloadLen: uint16(len(payload))}
	return append(h.Marshal(), payload...)
}

// Adapt the shared assembler to the private units used by the session and view tests.
type sessionAssembler struct{ desktopcore.Assembler }

func (a *sessionAssembler) push(packet []byte) (sessionAccessUnit, uint64, bool) {
	u, evicted, valid := a.Push(packet)
	return sessionAccessUnit{id: u.ID, data: u.Data}, evicted, valid
}

func TestLiveSessionAssemblerWindowAndWrap(t *testing.T) {
	var a sessionAssembler
	push := func(id, index, count uint16, payload string, want string, wantEvicted uint64, wantValid bool) {
		t.Helper()
		u, evicted, valid := a.push(liveTestFragment(id, index, count, []byte(payload)))
		if string(u.data) != want || evicted != wantEvicted || valid != wantValid || (want != "" && u.id != id) {
			t.Fatalf("push %d:%d/%d -> unit %+v, evicted %d, valid %v", id, index, count, u, evicted, valid)
		}
	}
	push(65535, 1, 2, "right", "", 0, true)
	push(65535, 1, 2, "repeat", "", 0, true)
	push(65535, 0, 3, "different count", "", 0, false)
	push(0, 0, 2, "head", "", 0, true)
	push(65535, 0, 2, "left", "leftright", 0, true)
	push(65535, 0, 2, "left", "", 0, true)
	push(9, 0, 1, "new", "new", 1, true)
	push(0, 1, 2, "expired", "", 0, true)
	push(10, 0, sessionMaxFragments+1, "limit", "", 0, false)
}

func TestLiveSessionReceiveCounters(t *testing.T) {
	var l liveLink
	queue := make(chan sessionAccessUnit, 3)
	first := liveTestFragment(0, 0, 1, []byte{1})
	key := proto.PackVideo(proto.AV1, true, []byte{2})
	packets := [][]byte{
		{0xff}, // Malformed: not counted as received video bytes.
		liveTestFragment(65535, 0, 2, []byte{0}),
		first, first, // Duplicate counts toward bandwidth, not completions.
		liveTestFragment(1, 0, 1, []byte{1}),
		liveTestFragment(8, 0, 1, key), // Evict one partial and flush two queued units.
	}
	var wantBytes uint64
	for _, p := range packets[1:] {
		wantBytes += uint64(len(p))
	}
	err := l.readVideo(context.Background(), func(context.Context) ([]byte, error) {
		if len(packets) == 0 {
			return nil, io.EOF
		}
		p := packets[0]
		packets = packets[1:]
		return p, nil
	}, queue)
	if !errors.Is(err, io.EOF) || len(queue) != 1 {
		t.Fatalf("readVideo: err=%v queued=%d", err, len(queue))
	}
	if u := <-queue; u.id != 8 || !bytes.Equal(u.data, key) {
		t.Fatalf("unexpected session unit: %+v", u)
	}
	if l.bytes.Load() != wantBytes || l.completed.Load() != 3 || l.lost.Load() != 1 || l.queueDrops.Load() != 2 {
		t.Fatalf("bytes=%d (want %d) completed=%d lost=%d dropped=%d", l.bytes.Load(), wantBytes, l.completed.Load(), l.lost.Load(), l.queueDrops.Load())
	}
}

func TestLiveSessionVideoOrderRecoversAtKeyframe(t *testing.T) {
	var o desktopcore.Order
	for _, x := range []struct {
		id                   uint16
		key, decode, request bool
	}{{65534, false, false, true}, {65535, true, true, false}, {0, false, true, false},
		{2, false, false, true}, {1, true, false, false}, {3, true, true, false}, {4, false, true, false}} {
		if decode, request := o.Accept(x.id, x.key); decode != x.decode || request != x.request {
			t.Fatalf("frame %d: decode=%v request=%v", x.id, decode, request)
		}
	}
	if !sessionHasIDR([]byte{0, 0, 0, 1, 0x67, 4, 0, 0, 1, 0x65}) || sessionHasIDR([]byte{0, 0, 1, 0x41}) {
		t.Fatal("incorrect Annex B IDR classification")
	}
}

func TestLiveSessionPresenterCoalescesAndOwnsPixels(t *testing.T) {
	var callbacks []func()
	var displayed []byte
	var model liveSessionModel
	p := &livePresenter{
		schedule: func(fn func()) { callbacks = append(callbacks, fn) },
		apply: func(m liveSessionModel, f liveFrame) []byte {
			model = m
			if f.pix == nil {
				return nil
			}
			old := displayed
			displayed = f.pix
			return old
		},
	}
	p.frame(2, 2, []byte{1, 1, 1, 1, 128, 128}, nil)
	in := []byte{2, 2, 2, 2, 128, 128}
	p.frame(2, 2, in, nil)
	p.update(func(m *liveSessionModel) { m.status = "live" })
	in[0] = 99
	if len(callbacks) != 1 {
		t.Fatalf("queued UI callbacks: %d", len(callbacks))
	}
	if submitted, replaced := p.frameCounts(); submitted != 0 || replaced != 1 {
		t.Fatalf("before flush: submitted=%d replaced=%d", submitted, replaced)
	}
	callbacks[0]()
	if submitted, replaced := p.frameCounts(); submitted != 1 || replaced != 1 {
		t.Fatalf("after flush: submitted=%d replaced=%d", submitted, replaced)
	}
	if len(displayed) != 6 || displayed[0] != 2 || model.stats.Resolution != "2 × 2" || model.status != "live" {
		t.Fatalf("displayed %v, model %+v", displayed, model)
	}
	p.frame(2, 2, []byte{3, 3, 3, 3, 128, 128}, nil)
	if displayed[0] != 2 || len(callbacks) != 2 {
		t.Fatal("decoder overwrote the currently displayed frame")
	}
	p.close()
	callbacks[1]()
	p.frame(2, 2, in, nil)
	if displayed[0] != 2 || len(callbacks) != 2 {
		t.Fatal("late frame reached a closed window")
	}
	if submitted, replaced := p.frameCounts(); submitted != 1 || replaced != 1 {
		t.Fatalf("after close: submitted=%d replaced=%d", submitted, replaced)
	}
}

func TestReadLiveSessionPasswordPreservesBytes(t *testing.T) {
	good := strings.Repeat("a", maxSessionPassword-3) + "测"
	if got, err := readSessionPassword(strings.NewReader(good)); err != nil || got != good {
		t.Fatalf("password bytes changed: len=%d, err=%v", len(got), err)
	}
	if _, err := readSessionPassword(strings.NewReader(good + "!")); err == nil {
		t.Fatal("accepted an overlong password")
	}
	if _, err := readSessionPassword(failedPasswordReader{}); !errors.Is(err, errPasswordReadFixture) {
		t.Fatalf("did not preserve pipe error: %v", err)
	}
}

var errPasswordReadFixture = errors.New("fixture read error")

type failedPasswordReader struct{}

func (failedPasswordReader) Read([]byte) (int, error) { return 0, errPasswordReadFixture }
