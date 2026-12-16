package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"opengv/internal/account"
	"opengv/internal/frameclock"
	"opengv/internal/mediapref"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

// playAccountView starts only from connectAccountView's admitted callback.
// Only the video reader is attached. There is no desktop or LAN control stream,
// audio renderer, input queue, quality worker, or upstream keyframe request.
func playAccountView(parent context.Context, g account.ViewGrant, peer *nat.ViewPeer, info nat.ViewStreamInfo, p *livePresenter) error {
	if err := parent.Err(); err != nil {
		return context.Cause(parent)
	}
	if !matchesViewGrant(g.ViewInvitation, g) || peer == nil || p == nil {
		return errViewRevoked
	}
	if _, ok := sessionNV12Size(info.Width, info.Height); !ok || info.FPS < 1 || info.FPS > 240 {
		return errors.New("观看视频格式无效")
	}
	route, err := peer.Route()
	if err != nil {
		return fmt.Errorf("读取观看链路：%w", err)
	}
	conn := accountDesktopConnection(route)
	conn.Codec, conn.DeviceID = "H.264", g.Receiver.ID
	conn.OS, conn.Version = livePeerText(info.OS, 128), livePeerText(info.Version, 48)
	display := livePeerText(info.DisplayName, 96)
	if display == "" {
		display = "共享显示屏"
	}
	l := &liveLink{frameClock: frameclock.New(), presenter: p, watchOnly: true, videoOnly: true, viewPath: peer, started: time.Now(), displayCount: 1}
	p.update(func(m *liveSessionModel) {
		m.peerName, m.displayName, m.displays = livePeerText(g.Receiver.Name, 96), display, []string{display}
		m.conn, m.status = conn, "已同意仅观看，等待首帧…"
	})
	ctx, cancel := context.WithCancel(parent)
	units := make(chan sessionAccessUnit, 8)
	first := make(chan struct{})
	failed := make(chan error, 3)
	var workers sync.WaitGroup
	start := func(fn func() error) {
		workers.Go(func() {
			if err := fn(); err != nil {
				failed <- err
			}
		})
	}
	defer func() { cancel(); workers.Wait() }()
	start(func() error { return l.readVideo(ctx, peer.ReadVideoFragment, units) })
	start(func() error {
		return l.decodeVideo(ctx, proto.ServerInfo{Width: uint32(info.Width), Height: uint32(info.Height), FPS: uint32(info.FPS)}, units, first, mediapref.PreferHardwareDecode())
	})
	start(func() error { return l.sample(ctx, units) })
	timer := time.NewTimer(18 * time.Second)
	defer timer.Stop()
	var shown <-chan struct{} = first
	var timeout <-chan time.Time = timer.C
	for {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-peer.Done():
			return nat.ErrViewClosed
		case err := <-failed:
			return err
		case <-shown:
			timer.Stop()
			shown, timeout = nil, nil
		case <-timeout:
			return errors.New("等待共享画面超时")
		}
	}
}
