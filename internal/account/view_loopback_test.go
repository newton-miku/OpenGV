package account

import (
	"bytes"
	"context"
	"encoding/base64"
	"testing"
	"time"

	"opengv/internal/nat"
	"opengv/internal/proto"
)

func TestViewKeyBindsPairAndInvitation(t *testing.T) {
	viewer, receiver, stranger := newTestViewKey(t), newTestViewKey(t), newTestViewKey(t)
	inv := ViewInvitation{
		ID: NewSecret(), Viewer: ViewDevice{"111111111", "Viewer"}, Receiver: ViewDevice{"222222222", "Receiver"},
		State: ViewAccepted, ExpiresAt: time.Now().Add(time.Minute), ViewerKey: viewer.Public(), ReceiverKey: receiver.Public(),
	}
	a, err := viewer.Derive(inv)
	expectViewError(t, nil, err)
	b, err := receiver.Derive(inv)
	expectViewError(t, nil, err)
	if a != b || a == ([32]byte{}) {
		t.Fatal("participants did not derive the same nonzero key")
	}
	_, err = stranger.Derive(inv)
	expectViewError(t, ErrViewConflict, err)

	second := inv
	second.ID = NewSecret()
	c, err := viewer.Derive(second)
	expectViewError(t, nil, err)
	if c == a {
		t.Fatal("key derivation did not bind the invitation ID")
	}
	second = inv
	second.Viewer, second.Receiver = inv.Receiver, inv.Viewer
	c, err = viewer.Derive(second)
	expectViewError(t, nil, err)
	if c == a {
		t.Fatal("key derivation did not bind the device roles")
	}
	var lowOrder [32]byte
	lowOrder[0] = 1
	second = inv
	second.ReceiverKey = base64.RawURLEncoding.EncodeToString(lowOrder[:])
	_, err = viewer.Derive(second)
	expectViewError(t, ErrViewConflict, err)
}

// Both account requests and media use loopback only. The Annex B payload is
// synthetic; no decoder, desktop capture, or input injection is involved.
func TestAccountViewSignalingLoopback(t *testing.T) {
	_, api, _ := setupViewDirectory(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	a := testLogin(t, api, "alice", NewSecret(), "Viewer")
	b := testLogin(t, api, "alice", NewSecret(), "Receiver")
	vk, rk := newTestViewKey(t), newTestViewKey(t)
	expectViewError(t, nil, api.SetViewReceiver(ctx, b.Token, true))
	inv, err := api.CreateViewInvitation(ctx, a.Token, b.Snapshot.DeviceID, vk)
	expectViewError(t, nil, err)
	_, err = vk.Derive(inv)
	expectViewError(t, ErrViewConflict, err)
	local, err := api.DecideViewInvitation(ctx, b.Token, inv.ID, true, rk)
	expectViewError(t, nil, err)
	remote, err := api.ViewInvitation(ctx, a.Token, inv.ID)
	expectViewError(t, nil, err)
	viewerKey, err := vk.Derive(remote)
	expectViewError(t, nil, err)
	receiverKey, err := rk.Derive(local)
	expectViewError(t, nil, err)

	options := nat.ProbeOptions{LoopbackOnly: true}
	viewer, err := nat.NewViewPeer(nat.ProbeKey(viewerKey), true, options)
	expectViewError(t, nil, err)
	defer viewer.Close()
	receiver, err := nat.NewViewPeer(nat.ProbeKey(receiverKey), false, options)
	expectViewError(t, nil, err)
	defer receiver.Close()
	offer, err := viewer.Offer(ctx)
	expectViewError(t, nil, err)
	expectViewError(t, nil, api.PublishViewSignal(ctx, a.Token, inv.ID, ViewOffer, offer))
	sealedOffer, err := api.ViewSignal(ctx, b.Token, inv.ID, ViewOffer)
	expectViewError(t, nil, err)
	answer, err := receiver.Answer(ctx, sealedOffer)
	expectViewError(t, nil, err)
	expectViewError(t, nil, api.PublishViewSignal(ctx, b.Token, inv.ID, ViewAnswer, answer))
	sealedAnswer, err := api.ViewSignal(ctx, a.Token, inv.ID, ViewAnswer)
	expectViewError(t, nil, err)
	expectViewError(t, nil, viewer.ApplyAnswer(sealedAnswer))

	frame := append([]byte{0, 0, 0, 1, 0x65}, bytes.Repeat([]byte{0x84, 0x92, 0xf3}, 850)...)
	expectViewError(t, nat.ErrViewNotApproved, receiver.WriteVideoFrame(ctx, frame))
	_, err = viewer.ReadVideoFragment(ctx)
	expectViewError(t, nat.ErrViewNotApproved, err)

	info := nat.ViewStreamInfo{Width: 640, Height: 480, FPS: 30, DeviceName: local.Receiver.Name, DeviceID: b.Snapshot.DeviceID}
	grant := make(chan error, 1)
	go func() { grant <- receiver.DecideSharing(ctx, true, info) }()
	got, err := viewer.WaitForSharing(ctx)
	expectViewError(t, nil, err)
	if got != info {
		t.Fatalf("view approval changed stream metadata: %+v", got)
	}
	select {
	case err := <-grant:
		expectViewError(t, nil, err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// The receiver records the view-only grant after both DTLS endpoints have
	// completed consent, before a single frame goes through the media bridge.
	g, err := api.ConfirmViewSharing(ctx, b.Token, inv.ID)
	expectViewError(t, nil, err)
	seen, err := api.ViewSharing(ctx, a.Token, inv.ID)
	expectViewError(t, nil, err)
	if seen != g || g.ViewerKey != remote.ViewerKey || g.ReceiverKey != local.ReceiverKey {
		t.Fatal("viewing grant did not bind the authenticated media pair")
	}
	for _, peer := range []*nat.ViewPeer{viewer, receiver} {
		route, err := peer.Route()
		if err != nil || route.Route != "direct" || route.LocalCandidate != "host" || route.RemoteCandidate != "host" {
			t.Fatalf("expected a selected direct loopback route, got %+v: %v", route, err)
		}
	}
	expectViewError(t, nil, receiver.WriteVideoFrame(ctx, frame))
	var fragments [3][]byte
	for range fragments {
		packet, err := viewer.ReadVideoFragment(ctx)
		expectViewError(t, nil, err)
		h, ok := proto.ParseVideoFrag(packet)
		if !ok || h.FragCount != uint16(len(fragments)) || int(h.FragIdx) >= len(fragments) || fragments[h.FragIdx] != nil {
			t.Fatalf("unexpected or duplicate test frame fragment: %+v", h)
		}
		fragments[h.FragIdx] = packet[len(packet)-int(h.PayloadLen):]
	}
	if !bytes.Equal(bytes.Join(fragments[:], nil), frame) {
		t.Fatal("synthetic access unit did not round trip intact")
	}
}
