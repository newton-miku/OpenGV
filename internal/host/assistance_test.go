package host

import (
	"net"
	"net/netip"
	"testing"
	"time"

	"opengv/internal/proto"
)

func TestLANAssistancePeerScope(t *testing.T) {
	prefixes := []netip.Prefix{netip.MustParsePrefix("192.168.42.10/24"), netip.MustParsePrefix("10.4.5.6/24")}
	for _, tc := range []struct {
		name, local, peer string
		want              bool
	}{
		{"same subnet", "192.168.42.10", "192.168.42.11", true},
		{"IPv4 mapped", "::ffff:192.168.42.10", "::ffff:192.168.42.11", true},
		{"different private network", "192.168.42.10", "192.168.43.11", false},
		{"wrong local interface", "192.168.42.12", "192.168.42.11", false},
		{"public peer", "192.168.42.10", "198.51.100.10", false},
		{"IPv6", "fd00::1", "fd00::2", false},
		{"literal loopback", "127.0.0.1", "127.0.0.1", true},
		{"loopback private peer", "127.0.0.1", "192.168.42.11", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := lanAssistancePeer(netip.MustParseAddr(tc.local), netip.MustParseAddr(tc.peer), prefixes); got != tc.want {
				t.Errorf("admitted = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAssistanceConsentDisconnectAndDisable(t *testing.T) {
	h := &Host{localAssistance: true, confirmAll: true, password: "local fixture"}
	h.SetEnabled(true)
	request := func(watch bool) (net.Conn, *ConsentRequest, <-chan bool) {
		t.Helper()
		viewer, server := watchTestPipe(t)
		result := make(chan bool, 1)
		go func() {
			defer server.Close()
			result <- h.authenticateControl(server, watch, nil)
		}()
		readWatchTestAuth(t, viewer, proto.AuthRequired)
		if err := proto.WriteMsg(viewer, proto.CtrlAuthReq, proto.Blob([]byte(h.Password()))); err != nil {
			t.Fatal(err)
		}
		readWatchTestAuth(t, viewer, proto.AuthWait)
		r := h.PendingConsent()
		if r == nil || r.WatchOnly() != watch {
			t.Fatal("missing request or wrong playback scope")
		}
		return viewer, r, result
	}
	check := func(result <-chan bool, want bool) {
		t.Helper()
		select {
		case got := <-result:
			if got != want {
				t.Fatalf("admitted = %v, want %v", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("admission did not finish")
		}
	}

	viewer, stale, result := request(false)
	_ = viewer.Close()
	check(result, false)
	if h.PendingConsent() != nil || stale.Answer(true) {
		t.Fatal("stale consent survived the viewer disconnect")
	}

	viewer, next, result := request(true)
	if stale.Answer(true) || !next.Answer(true) || next.Answer(true) {
		t.Fatal("request authorization was not one-shot")
	}
	readWatchTestAuth(t, viewer, proto.AuthOK)
	check(result, true)

	viewer, next, result = request(false)
	h.SetEnabled(false)
	if h.PendingConsent() != nil || next.Answer(true) || h.auxiliaryAllowed() {
		t.Fatal("disabled receiver still granted permission")
	}
	readWatchTestAuth(t, viewer, proto.AuthRejected)
	check(result, false)
}

func TestMediaRegistrationUsesCurrentBinding(t *testing.T) {
	loopback := net.IPv4(127, 0, 0, 1)
	open := func() *net.UDPConn {
		t.Helper()
		c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: loopback})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	server, oldSender, currentSender := open(), open(), open()
	oldCode, err := proto.NewMediaBinding()
	if err != nil {
		t.Fatal(err)
	}
	currentCode, err := proto.NewMediaBinding()
	if err != nil {
		t.Fatal(err)
	}
	peer := &net.TCPAddr{IP: loopback}
	addr := server.LocalAddr().(*net.UDPAddr)
	for _, p := range [][]byte{
		{proto.PunchVideo}, oldCode.Punch(proto.PunchVideo), currentCode.Punch(proto.PunchAudio),
	} {
		if _, err := oldSender.WriteToUDP(p, addr); err != nil {
			t.Fatal(err)
		}
	}
	if got := readMediaRegistration(server, peer, currentCode, proto.PunchVideo, time.Now().Add(65*time.Millisecond), nil); got != nil {
		t.Fatal("a registration not bound to the current medium and connection was accepted")
	}
	if _, err := currentSender.WriteToUDP(currentCode.Punch(proto.PunchVideo), addr); err != nil {
		t.Fatal(err)
	}
	if got := readMediaRegistration(server, peer, currentCode, proto.PunchVideo, time.Now().Add(time.Second), nil); got == nil || got.Port != currentSender.LocalAddr().(*net.UDPAddr).Port {
		t.Fatalf("current registration = %v", got)
	}
}
