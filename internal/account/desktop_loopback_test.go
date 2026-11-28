package account

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"
	"time"

	"opengv/internal/nat"
	"opengv/internal/proto"
)

// All network endpoints are local. The media and input messages are fixtures;
// the test never reads the desktop or sends input to the operating system.
func TestAccountDesktopSignalingLoopback(t *testing.T) {
	_, api, _ := setupViewDirectory(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	a := testLogin(t, api, "alice", NewSecret(), "Pilot")
	b := testLogin(t, api, "alice", NewSecret(), "Desk")
	vk, rk := newTestViewKey(t), newTestViewKey(t)
	expectViewError(t, nil, api.SetDesktopReceiver(ctx, b.Token, DesktopTrusted))
	invite, err := api.CreateDesktopInvitation(ctx, a.Token, b.Snapshot.DeviceID, vk)
	expectViewError(t, nil, err)
	accepted, err := api.DecideDesktopInvitation(ctx, b.Token, invite.ID, true, rk)
	expectViewError(t, nil, err)
	remote, err := api.DesktopInvitation(ctx, a.Token, invite.ID)
	expectViewError(t, nil, err)
	keyA, err := vk.DeriveDesktop(remote)
	expectViewError(t, nil, err)
	keyB, err := rk.DeriveDesktop(accepted)
	expectViewError(t, nil, err)
	viewKey, err := vk.Derive(remote.ViewInvitation)
	expectViewError(t, nil, err)
	if keyA != keyB || keyA == viewKey || keyA == ([32]byte{}) {
		t.Fatal("desktop key did not bind the pair and scope")
	}
	ask := remote
	ask.Mode = DesktopAsk
	askKey, err := vk.DeriveDesktop(ask)
	expectViewError(t, nil, err)
	if keyA == askKey {
		t.Fatal("changing the local mode did not change the derived key")
	}

	options := nat.ProbeOptions{LoopbackOnly: true}
	control, err := nat.NewDesktopPeer(nat.ProbeKey(keyA), true, options)
	expectViewError(t, nil, err)
	defer control.Close()
	desk, err := nat.NewDesktopPeer(nat.ProbeKey(keyB), false, options)
	expectViewError(t, nil, err)
	defer desk.Close()
	offer, err := control.Offer(ctx)
	expectViewError(t, nil, err)
	expectViewError(t, nil, api.PublishDesktopSignal(ctx, a.Token, invite.ID, ViewOffer, offer))
	offer, err = api.DesktopSignal(ctx, b.Token, invite.ID, ViewOffer)
	expectViewError(t, nil, err)
	answer, err := desk.Answer(ctx, offer)
	expectViewError(t, nil, err)
	expectViewError(t, nil, api.PublishDesktopSignal(ctx, b.Token, invite.ID, ViewAnswer, answer))
	answer, err = api.DesktopSignal(ctx, a.Token, invite.ID, ViewAnswer)
	expectViewError(t, nil, err)
	expectViewError(t, nil, control.ApplyAnswer(answer))

	frame := append([]byte{0, 0, 0, 1, 0x65}, bytes.Repeat([]byte{0x84, 0x92, 0xf3}, 850)...)
	input := (proto.InputEvent{Type: proto.InKey, P1: 0x41, P2: 1}).Marshal()
	audio := make([]byte, 6+16)
	binary.LittleEndian.PutUint16(audio[0:], proto.AudioMagic)
	binary.LittleEndian.PutUint16(audio[2:], 4)
	binary.LittleEndian.PutUint16(audio[4:], uint16(len(audio)-6))

	ready, allow := make(chan struct{}), make(chan struct{})
	granted, waiting := make(chan error, 1), make(chan error, 1)
	go func() {
		granted <- desk.Grant(ctx, func(ctx context.Context) error {
			close(ready) // The ICE/DTLS link already proved the answer was applied.
			select {
			case <-allow:
			case <-ctx.Done():
				return ctx.Err()
			}
			_, err := api.AdmitDesktopInvitation(ctx, b.Token, invite.ID)
			return err
		})
	}()
	go func() { waiting <- control.WaitGrant(ctx) }()
	wait := func(ch <-chan error) {
		t.Helper()
		select {
		case err := <-ch:
			expectViewError(t, nil, err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	select {
	case <-ready:
	case err := <-granted:
		t.Fatalf("grant failed before admission: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	before, err := api.DesktopInvitation(ctx, a.Token, invite.ID)
	expectViewError(t, nil, err)
	if before.Admitted {
		t.Fatal("connected DTLS link enabled desktop access")
	}
	expectViewError(t, nat.ErrDesktopNotAdmitted, control.WriteControl(ctx, proto.CtrlInputEvent, input))
	expectViewError(t, nat.ErrDesktopNotAdmitted, desk.WriteVideoFrame(ctx, 9, frame))
	expectViewError(t, nat.ErrDesktopNotAdmitted, desk.WriteAudioPacket(ctx, audio))
	_, err = desk.ReadControl(ctx)
	expectViewError(t, nat.ErrDesktopNotAdmitted, err)
	_, err = control.ReadVideoFragment(ctx)
	expectViewError(t, nat.ErrDesktopNotAdmitted, err)
	close(allow)
	wait(granted)
	wait(waiting)
	after, err := api.DesktopInvitation(ctx, a.Token, invite.ID)
	expectViewError(t, nil, err)
	if !after.Admitted {
		t.Fatal("authorized data channel had no matching receiver grant")
	}
	for _, p := range []*nat.DesktopPeer{control, desk} {
		got, err := p.Route()
		if err != nil || got.Route != "direct" || got.LocalCandidate != "host" || got.RemoteCandidate != "host" {
			t.Fatalf("expected a selected direct loopback route, got %+v: %v", got, err)
		}
	}
	// Clipboard text is part of the desktop scope: the controller must be able to
	// push it and the receiver must read it back unchanged.
	clipPayload := proto.Blob([]byte("fixture"))
	if err := control.WriteControl(ctx, proto.CtrlClipText, clipPayload); err != nil {
		t.Fatalf("desktop clipboard scope was refused: %v", err)
	}
	clip, err := desk.ReadControl(ctx)
	expectViewError(t, nil, err)
	if clip.Type != proto.CtrlClipText || !bytes.Equal(clip.Payload, clipPayload) {
		t.Fatal("desktop clipboard message changed on the wire")
	}
	expectViewError(t, nil, control.WriteControl(ctx, proto.CtrlInputEvent, input))
	msg, err := desk.ReadControl(ctx)
	expectViewError(t, nil, err)
	if msg.Type != proto.CtrlInputEvent || !bytes.Equal(msg.Payload, input) {
		t.Fatal("desktop control message changed on the wire")
	}
	expectViewError(t, nil, desk.WriteControl(ctx, proto.CtrlPong, nil))
	msg, err = control.ReadControl(ctx)
	expectViewError(t, nil, err)
	if msg.Type != proto.CtrlPong || len(msg.Payload) != 0 {
		t.Fatal("desktop response changed on the wire")
	}
	expectViewError(t, nil, desk.WriteAudioPacket(ctx, audio))
	gotAudio, err := control.ReadAudioPacket(ctx)
	expectViewError(t, nil, err)
	if !bytes.Equal(gotAudio, audio) {
		t.Fatal("desktop audio packet changed on the wire")
	}
	expectViewError(t, nil, desk.WriteVideoFrame(ctx, 9, frame))
	var fragments [3][]byte
	for range fragments {
		packet, err := control.ReadVideoFragment(ctx)
		expectViewError(t, nil, err)
		h, ok := proto.ParseVideoFrag(packet)
		if !ok || h.FrameID != 9 || h.FragCount != uint16(len(fragments)) || int(h.FragIdx) >= len(fragments) || fragments[h.FragIdx] != nil {
			t.Fatalf("invalid desktop fragment: %+v", h)
		}
		fragments[h.FragIdx] = packet[10:]
	}
	if !bytes.Equal(bytes.Join(fragments[:], nil), frame) {
		t.Fatal("desktop video frame changed on the wire")
	}
}
