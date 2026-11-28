package main

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"sync"
	"time"
	"unsafe"

	"opengv/internal/account"
	"opengv/internal/host"
	"opengv/internal/ident"
	"opengv/internal/media"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

const accountViewFPS = 30
const accountViewKbps = 8000
const accountViewKeyInterval = 2 * time.Second

var errViewScreenChanged = errors.New("显示屏配置已变化，请重新发起观看")

// The source has no address, input, sound or auxiliary-service handles. prepare and
// share run on the admitted receiver worker, never in discovery or detail rendering.
type viewSample func(key bool, kbps int) ([]byte, error)
type viewFrameSender interface {
	CheckVideoSender() error
	WriteVideoFrame(context.Context, []byte) error
	Route() (nat.ProbeResult, error)
}

// Only a live direct ICE path exempts this share from its broker budget.
// A missing cap is backwards compatible; a missing route is not proof of direct.
func viewTargetKbps(cap uint32, route func() (nat.ProbeResult, error)) int {
	if cap == 0 || cap >= accountViewKbps {
		return accountViewKbps
	}
	if pair, err := route(); err == nil && pair.ConfirmedDirect() {
		return accountViewKbps
	}
	return int(cap)
}

type viewScreenSource struct {
	reserve    func() (func(), error)
	displays   func() []media.Display
	withFrames func(context.Context, media.Display, func(viewSample) error) error
	mu         sync.Mutex
	active     *viewScreenReservation
}
type viewScreenReservation struct {
	invite   account.ViewInvitation
	displays []media.Display
	display  media.Display
	info     nat.ViewStreamInfo
	used     bool
}

func newAccountViewSource() *incomingViewSource {
	s := &viewScreenSource{reserve: reserveViewScreen, displays: media.Displays, withFrames: withViewScreenFrames}
	return &incomingViewSource{prepare: s.prepare, share: func(ctx context.Context, g account.ViewGrant, p *nat.ViewPeer, info nat.ViewStreamInfo) error {
		return s.share(ctx, g, p, info)
	}}
}

func reserveViewScreen() (func(), error) {
	releaseRole, err := acquireSessionRole(true)
	if err != nil {
		return nil, err
	}
	releaseNative, ok := host.ReserveViewCapture()
	if !ok {
		releaseRole()
		return nil, errors.New("本机已有桌面采集会话")
	}
	return func() { releaseNative(); releaseRole() }, nil
}

func viewPrimary(ds []media.Display) (media.Display, error) {
	var primary media.Display
	// The native enumeration buffer holds 16 entries. Do not use a potentially
	// truncated topology as the identity of the consented display set.
	if len(ds) == 0 {
		return primary, host.ErrNoActiveDisplay
	}
	if len(ds) >= 16 {
		return primary, errors.New("未找到可唯一识别的主显示屏")
	}
	names := make(map[string]bool, len(ds))
	for _, d := range ds {
		if d.DeviceName == "" || names[d.DeviceName] {
			return media.Display{}, errViewScreenChanged
		}
		names[d.DeviceName] = true
		if d.Primary == 0 {
			continue
		}
		if primary.DeviceName != "" {
			return media.Display{}, errViewScreenChanged
		}
		primary = d
	}
	if primary.DeviceName == "" || primary.Width < 16 || primary.Height < 16 || primary.Height > 4320 || !proto.ValidNV12Dimensions(primary.Width, primary.Height) {
		return media.Display{}, errors.New("主显示屏尺寸不适合观看")
	}
	return primary, nil
}

func (s *viewScreenSource) prepare(ctx context.Context, v account.ViewInvitation) (nat.ViewStreamInfo, func(), error) {
	var zero nat.ViewStreamInfo
	if err := ctx.Err(); err != nil {
		return zero, nil, err
	}
	if v.State != account.ViewAccepted || !time.Now().Before(v.ExpiresAt) || !account.ValidSecret(v.ID) || !account.ValidSecret(v.ViewerKey) || !account.ValidSecret(v.ReceiverKey) || v.ViewerKey == v.ReceiverKey || !desktopDeviceID(v.Viewer.ID) || !desktopDeviceID(v.Receiver.ID) || v.Viewer.ID == v.Receiver.ID {
		return zero, nil, account.ErrViewConflict
	}
	if !s.mu.TryLock() {
		return zero, nil, account.ErrViewConflict
	}
	defer s.mu.Unlock()
	if s.active != nil {
		return zero, nil, account.ErrViewConflict
	}
	free, err := s.reserve()
	if err != nil {
		return zero, nil, err
	}
	ds := slices.Clone(s.displays())
	d, err := viewPrimary(ds)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		free()
		return zero, nil, err
	}
	name := d.Name
	if name == "" {
		name = "主显示屏"
	}
	info := nat.ViewStreamInfo{Width: int(d.Width), Height: int(d.Height), FPS: accountViewFPS, DisplayName: name, DeviceID: v.Receiver.ID, DeviceName: v.Receiver.Name, Version: ident.AppVersion, OS: ident.OSVersion()}
	b := &viewScreenReservation{invite: v, display: d, displays: ds, info: info}
	s.active = b
	return info, sync.OnceFunc(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.active == b {
			s.active = nil
			free()
		}
	}), nil
}

// answerView installs the local Stop action before calling share. useViewGrant
// independently checks the two public keys and revokes ctx on logout/withdrawal.
func (s *viewScreenSource) share(parent context.Context, g account.ViewGrant, peer viewFrameSender, info nat.ViewStreamInfo) error {
	if err := parent.Err(); err != nil {
		return err
	}
	if peer == nil {
		return nat.ErrViewNotApproved
	}
	if err := peer.CheckVideoSender(); err != nil {
		return err
	}
	if !s.mu.TryLock() {
		return account.ErrViewConflict
	}
	defer s.mu.Unlock()
	b := s.active
	if b == nil || b.used || b.info != info || !matchesViewGrant(b.invite, g) {
		return errViewRevoked
	}
	if g.RelayMaxKbps != 0 && !proto.ValidQualityKbps(g.RelayMaxKbps) {
		return errors.New("服务器返回的观看中转带宽无效")
	}
	b.used = true
	ctx, stop := context.WithDeadline(parent, g.ExpiresAt)
	defer stop()
	screenOK := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := peer.CheckVideoSender(); err != nil {
			return err
		}
		if !slices.Equal(b.displays, s.displays()) {
			return errViewScreenChanged
		}
		return ctx.Err()
	}
	if err := screenOK(); err != nil {
		return err
	}
	return s.withFrames(ctx, b.display, func(next viewSample) error {
		if err := screenOK(); err != nil {
			return err
		}
		ticker := time.NewTicker(time.Second / accountViewFPS)
		defer ticker.Stop()
		var lastKey time.Time
		needIDR := true
		lastTarget := 0
		recheck := time.Now().Add(time.Second)
		for {
			select {
			case <-ctx.Done():
				return context.Cause(ctx)
			case <-ticker.C:
			}
			now := time.Now()
			if !now.Before(recheck) {
				if err := screenOK(); err != nil {
					return err
				}
				recheck = now.Add(time.Second)
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := peer.CheckVideoSender(); err != nil {
				return err
			}
			target := viewTargetKbps(g.RelayMaxKbps, peer.Route)
			if target != lastTarget {
				needIDR = true // reference pictures from the other encoder were discarded
				lastTarget = target
			}
			au, err := next(needIDR || now.Sub(lastKey) >= accountViewKeyInterval, target)
			if err != nil {
				return err
			}
			if len(au) == 0 {
				continue
			}
			key := proto.HasAnnexBIDR(au)
			if needIDR && !key {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			// Capture/encode may have blocked while ICE changed. Do not send a
			// buffered high-target picture onto a now budgeted/unknown path.
			if g.RelayMaxKbps != 0 && uint32(target) > g.RelayMaxKbps && viewTargetKbps(g.RelayMaxKbps, peer.Route) < target {
				needIDR = true
				continue
			}
			if err := peer.WriteVideoFrame(ctx, au); errors.Is(err, nat.ErrViewBackpressure) {
				needIDR = true
				continue
			} else if err != nil {
				return err
			}
			if key {
				lastKey = now
				needIDR = false
			}
		}
	})
}

// All native resources have a single thread owner. A lost output terminates
// this share; it is never reopened by ordinal or replaced with another screen.
func withViewScreenFrames(ctx context.Context, d media.Display, run func(viewSample) error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	uninit, err := media.OpenCOM()
	if err != nil {
		return err
	}
	defer uninit()
	if err := media.StartFoundation(); err != nil {
		return err
	}
	defer media.StopFoundation()
	if err := ctx.Err(); err != nil {
		return err
	}
	cap, w, h, err := media.OpenCaptureDevice(d.DeviceName)
	if err != nil {
		return err
	}
	defer cap.Close()
	if w != int(d.Width) || h != int(d.Height) {
		return errViewScreenChanged
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var enc *media.Encoder
	var activeKbps int
	defer func() {
		if enc != nil {
			enc.Close()
		}
	}()
	return run(func(key bool, kbps int) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if enc == nil || activeKbps != kbps {
			// Reopen instead of carrying over queued AUs from the higher target.
			if enc != nil {
				enc.Close()
				enc = nil
			}
			enc, err = media.OpenEncoder(w, h, accountViewFPS, kbps)
			if err != nil {
				return nil, err
			}
			activeKbps, key = kbps, true
		}
		fr := cap.NextFrame(100)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if fr.Lost {
			return nil, errViewScreenChanged
		}
		if fr.Timeout {
			if !key {
				return nil, nil
			}
			fr = cap.LastFrame()
			if fr.Len == 0 {
				return nil, nil
			}
		}
		if fr.P == nil || fr.Len <= 0 {
			return nil, errors.New("读取主显示屏画面失败")
		}
		if key {
			enc.ForceKeyFrame()
		}
		if fr.NV12 && fr.Len == w*h*3/2 {
			au, _ := enc.EncodeNV12(fr.P, fr.Len)
			return au, nil
		}
		if !fr.NV12 && fr.Len == w*h*4 {
			au, _ := enc.Encode(unsafe.Slice((*byte)(fr.P), fr.Len))
			return au, nil
		}
		return nil, fmt.Errorf("主显示屏画面尺寸变化：%d bytes", fr.Len)
	})
}
