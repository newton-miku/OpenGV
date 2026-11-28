package nat

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

// TestGatherLiveSTUN checks the production gather path against a real public
// STUN server. It is opt-in because it needs outbound UDP and the deployed
// endpoint, so the default suite stays offline.
func TestGatherLiveSTUN(t *testing.T) {
	url := strings.TrimSpace(os.Getenv("OGV_STUN_LIVE"))
	if url == "" {
		t.Skip("set OGV_STUN_LIVE=host:port to probe a real STUN endpoint")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	conn, err := newPairedConnection(ProbeOptions{ICEServers: []webrtc.ICEServer{{URLs: []string{"stun:" + url}}}})
	if err != nil {
		t.Fatalf("gather connection: %v", err)
	}
	defer conn.Close()
	// ICE gathers only for media or data sections, so the probe needs a channel.
	if _, err := conn.CreateDataChannel("stun", nil); err != nil {
		t.Fatalf("data channel: %v", err)
	}
	offer, err := conn.CreateOffer(nil)
	if err != nil {
		t.Fatalf("create offer: %v", err)
	}
	if err := conn.SetLocalDescription(offer); err != nil {
		t.Fatalf("set local description: %v", err)
	}
	select {
	case <-webrtc.GatheringCompletePromise(conn):
	case <-ctx.Done():
		t.Fatal("gathering did not complete")
	}
	desc := conn.LocalDescription()
	if desc == nil {
		t.Fatal("no local description")
	}
	set := countLocalCandidates(desc.SDP)
	t.Logf("live stun=%s host=%d srflx=%d prflx=%d relay=%d ipv4=%d ipv6=%d", url, set.Host, set.ServerReflexive, set.PeerReflexive, set.Relay, set.IPv4, set.IPv6)
	if set.ServerReflexive == 0 {
		t.Fatalf("no server-reflexive candidate from %s", url)
	}
	if set.Relay != 0 {
		t.Fatalf("unexpected relay candidate without TURN: %d", set.Relay)
	}
}
