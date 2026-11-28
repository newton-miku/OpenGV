package nat

import (
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/stun/v4"
	"github.com/pion/webrtc/v4"
)

// No server answers until all five listeners have seen a Binding request.
// The primary stays silent. Only gather is exercised, never remote connectivity.
func TestDesktopParallelSTUN(t *testing.T) {
	const nodes = 5
	type request struct {
		index int
		from  *net.UDPAddr
		id    [stun.TransactionIDSize]byte
	}
	arrivals := make(chan request, nodes)
	var sockets []*net.UDPConn
	var urls []string
	var readers sync.WaitGroup
	t.Cleanup(func() {
		for _, s := range sockets {
			_ = s.Close()
		}
		readers.Wait()
	})
	for i := range nodes {
		s, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		sockets = append(sockets, s)
		urls = append(urls, "stun:"+s.LocalAddr().String())
		readers.Add(1)
		go func() {
			defer readers.Done()
			var buf [1500]byte
			for {
				n, from, err := s.ReadFromUDP(buf[:])
				if err != nil {
					return
				}
				msg := stun.Message{Raw: buf[:n]}
				if msg.Decode() == nil && msg.Type == stun.BindingRequest {
					arrivals <- request{i, from, msg.TransactionID}
					return
				}
			}
		}()
	}
	pc, err := newPairedConnection(ProbeOptions{LoopbackOnly: true, ICEServers: []webrtc.ICEServer{{URLs: urls}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	if _, err = pc.CreateDataChannel("stun-gather-test", nil); err != nil {
		t.Fatal(err)
	}
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	if err = pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	var batch []request
	for len(batch) < nodes {
		select {
		case req := <-arrivals:
			batch = append(batch, req)
		case <-ctx.Done():
			t.Fatalf("only %d/%d distinct endpoints saw a request before any response", len(batch), nodes)
		}
	}
	var mapped []string
	for _, req := range batch {
		if req.index == 0 {
			continue // Never reply from the primary.
		}
		ip := net.IPv4(192, 0, 2, byte(40+req.index)) // Test-only mapped addresses.
		response, err := stun.Build(stun.BindingSuccess, stun.NewTransactionIDSetter(req.id), stun.XORMappedAddress{IP: ip, Port: req.from.Port})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = sockets[req.index].WriteToUDP(response.Raw, req.from); err != nil {
			t.Fatal(err)
		}
		mapped = append(mapped, ip.String())
	}
	select {
	case <-gathered:
	case <-ctx.Done():
		t.Fatal("gather did not settle after a silent primary", ctx.Err())
	}
	desc := pc.LocalDescription()
	if desc == nil {
		t.Fatal("missing gathered local description")
	}
	for _, ip := range mapped {
		found := false
		for _, line := range strings.Split(desc.SDP, "\n") {
			if strings.HasPrefix(line, "a=candidate:") && strings.Contains(line, " "+ip+" ") && strings.Contains(line, " typ srflx") {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing reflexive candidate from supplemental server %s", ip)
		}
	}
	if strings.Contains(desc.SDP, " typ relay") {
		t.Fatal("unexpected relay candidate in STUN-only gather")
	}
	t.Log("5 different listeners received requests before any reply; silent primary, 4 supplemental srflx addresses, no relay")
}
