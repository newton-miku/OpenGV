package main

import (
	"context"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"opengv/internal/desktopui"
	"opengv/internal/ident"
	"opengv/internal/mediapref"
	"opengv/internal/proto"
)

// Accepted local connection fixture: real default preference, one generated
// NV12 image, synthetic monitor mode facts, existing framed sender and reader.
// Does not inspect the desktop, run an account service or create a real session.
func TestEasyDefaultQualityWireAndClamp(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	p := qualityPrefPresenter()
	p.readWindowHz = func() uint32 { return 60 }
	const width, height = 1920, 1080
	p.model.quality.negWidth, p.model.quality.negHeight = width, height
	p.model.conn = desktopui.SessionConnection{Transport: "LAN P2P", IPVersion: "IPv4"}
	p.prepareSessionQuality(false, mediapref.SessionStreamQuality)
	p.probeQualityWindow()
	requireQuietQuality(t, p)
	p.frame(width, height, make([]byte, width*height*3/2), nil)
	p.probeQualityWindow()
	requireQuietQuality(t, p)
	client, peer := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	l := &liveLink{ctrl: client, presenter: p}
	var wg sync.WaitGroup
	wg.Go(func() { _ = l.sendQualityRequests(ctx) })
	wg.Go(func() { _ = l.readControl() })
	defer func() { cancel(); _ = peer.Close(); _ = client.Close(); wg.Wait() }()
	if err := peer.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	info := prefPeerInfo(t, ident.PeerInfo{QualityControlV1: true, QualitySettingsV1: true, Encoder: "H.264 · NVENC", DisplayRefreshHz: 144, ActiveVideoFPS: 30, ActiveVideoKbps: 8000})
	if err := proto.WriteMsg(peer, proto.CtrlPeerInfo, proto.Blob(info)); err != nil {
		t.Fatal(err)
	}
	// A second control packet is a reader fence: an unbuffered write only
	// completes once the previous message was processed on the same reader.
	if err := proto.WriteMsg(peer, proto.CtrlPeerInfo, proto.Blob(info)); err != nil {
		t.Fatal(err)
	}
	p.probeQualityWindow()
	typ, err := proto.ReadType(peer)
	if err != nil || typ != proto.CtrlQualitySettings {
		t.Fatalf("automatic wire type=%d err=%v", typ, err)
	}
	raw, err := proto.ReadN(peer, proto.QualitySettingsSize)
	if err != nil {
		t.Fatal(err)
	}
	req, err := proto.ParseQualitySettings(raw)
	if err != nil || req.ID == 0 || req.FPS != 60 || req.Kbps != 12000 {
		t.Fatalf("automatic choice=%+v err=%v", req, err)
	}
	ack := proto.QualitySettings{ID: req.ID, Kbps: 7500, FPS: 60, Color: proto.QualityColorStandard}
	if err = proto.WriteMsg(peer, proto.CtrlQualityApplied, ack.Marshal()); err != nil {
		t.Fatal(err)
	}
	_ = peer.Close()
	cancel()
	wg.Wait()
	var shown desktopui.Session
	p.model.projectQuality(&shown, false)
	if !shown.QualityAutomatic || shown.QualityBusy || shown.QualityDesiredKbps != 12000 || shown.QualityAppliedKbps != 7500 || shown.QualityAppliedFPS != 60 || shown.RelayMaxKbps != 0 {
		t.Fatalf("auto=%t busy=%t desired=%d applied=%d/%d cap=%d", shown.QualityAutomatic, shown.QualityBusy, shown.QualityDesiredKbps, shown.QualityAppliedKbps, shown.QualityAppliedFPS, shown.RelayMaxKbps)
	}
	store, err := mediapref.LocalStreamQualityStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(store.Path); !os.IsNotExist(err) {
		t.Fatalf("transient automatic choice wrote to profile: %v", err)
	}
	t.Logf("AUTO_QUALITY_WIRE: 1080p LAN, fixture modes 60/144 Hz: requested %d kbit/s @%d, matched host ACK %d @%d; no preference on disk", req.Kbps, req.FPS, shown.QualityAppliedKbps, shown.QualityAppliedFPS)
}
