package main

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"opengv/internal/account"
	"opengv/internal/host"
	"opengv/internal/media"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

func TestViewNoActiveDisplayNeverOpensSource(t *testing.T) {
	f := newViewSourceFixture(t)
	f.screens = nil
	_, release, err := f.source.prepare(t.Context(), f.inv)
	if !errors.Is(err, host.ErrNoActiveDisplay) || release != nil || f.held != 0 || f.releases != 1 || f.opens != 0 {
		t.Fatalf("empty topology: err=%v held=%d releases=%d opens=%d", err, f.held, f.releases, f.opens)
	}
}

type fixtureViewSender struct {
	check error
	write func([]byte) error
	route func() (nat.ProbeResult, error)
}

func (p *fixtureViewSender) Route() (nat.ProbeResult, error) {
	if p.route == nil {
		return nat.ProbeResult{}, nat.ErrViewClosed
	}
	return p.route()
}
func (p *fixtureViewSender) CheckVideoSender() error { return p.check }
func (p *fixtureViewSender) WriteVideoFrame(ctx context.Context, b []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return p.write(b)
}

// No test in this file opens a capture or reads pixels from the Windows session.
type viewSourceFixture struct {
	source                viewScreenSource
	screens               []media.Display
	held, releases, opens int
	inv                   account.ViewInvitation
}

func newViewSourceFixture(t *testing.T) *viewSourceFixture {
	t.Helper()
	key := func() string {
		k, err := account.NewViewKey()
		if err != nil {
			t.Fatal(err)
		}
		return k.Public()
	}
	f := &viewSourceFixture{screens: []media.Display{{DeviceName: "fixture/other", Name: "Panel", Width: 640, Height: 480}, {DeviceName: "fixture/selected", Name: "Panel", Primary: 1, Width: 1280, Height: 720}}, inv: account.ViewInvitation{ID: account.NewSecret(), State: account.ViewAccepted, Viewer: account.ViewDevice{ID: "204958173", Name: "Viewer"}, Receiver: account.ViewDevice{ID: "827413659", Name: "Sharing PC"}, ViewerKey: key(), ReceiverKey: key(), ExpiresAt: time.Now().Add(time.Minute)}}
	f.source.reserve = func() (func(), error) {
		if f.held != 0 {
			t.Fatal("duplicate reservation")
		}
		f.held++
		return func() { f.held--; f.releases++ }, nil
	}
	f.source.displays = func() []media.Display { return f.screens }
	f.source.withFrames = func(context.Context, media.Display, func(viewSample) error) error {
		f.opens++
		return errors.New("unexpected open")
	}
	return f
}
func (f *viewSourceFixture) grant() account.ViewGrant {
	g := account.ViewGrant{ViewInvitation: f.inv, Sharing: true}
	g.ExpiresAt = time.Now().Add(2 * time.Minute)
	return g
}
func (f *viewSourceFixture) prepare(t *testing.T) (nat.ViewStreamInfo, func()) {
	t.Helper()
	info, release, err := f.source.prepare(t.Context(), f.inv)
	if err != nil || release == nil {
		t.Fatalf("prepare: %v", err)
	}
	t.Cleanup(release)
	return info, release
}

func TestViewSourceOnlyOpensForReservedExchange(t *testing.T) {
	f := newViewSourceFixture(t)
	ctx := t.Context()
	peer := &fixtureViewSender{}
	for _, bad := range []func(*account.ViewInvitation){func(v *account.ViewInvitation) { v.State = account.ViewPending }, func(v *account.ViewInvitation) { v.Receiver = v.Viewer }, func(v *account.ViewInvitation) { v.ReceiverKey = v.ViewerKey }, func(v *account.ViewInvitation) { v.ExpiresAt = time.Now().Add(-time.Second) }} {
		v := f.inv
		bad(&v)
		if _, release, err := f.source.prepare(ctx, v); err == nil || release != nil {
			t.Fatal("prepared invalid invitation")
		}
	}
	if f.held != 0 || f.releases != 0 || f.opens != 0 {
		t.Fatal("invalid prepare touched the source")
	}
	info, release := f.prepare(t)
	if info.DeviceID != f.inv.Receiver.ID || info.Width != 1280 || info.Height != 720 || f.opens != 0 {
		t.Fatal("prepare did more than bind primary display metadata")
	}
	if _, again, err := f.source.prepare(ctx, f.inv); !errors.Is(err, account.ErrViewConflict) || again != nil {
		t.Fatalf("overlap: %v", err)
	}
	for _, mutate := range []func(*account.ViewGrant){func(g *account.ViewGrant) { g.ID = account.NewSecret() }, func(g *account.ViewGrant) { g.Viewer, g.Receiver = g.Receiver, g.Viewer }, func(g *account.ViewGrant) { g.ViewerKey = account.NewSecret() }, func(g *account.ViewGrant) { g.ReceiverKey = account.NewSecret() }, func(g *account.ViewGrant) { g.Sharing = false }, func(g *account.ViewGrant) { g.State = account.ViewPending }, func(g *account.ViewGrant) { g.ExpiresAt = time.Now().Add(-time.Second) }} {
		g := f.grant()
		mutate(&g)
		if err := f.source.share(ctx, g, peer, info); !errors.Is(err, errViewRevoked) {
			t.Fatalf("grant mismatch: %v", err)
		}
	}
	other := info
	other.DeviceID = f.inv.Viewer.ID
	if err := f.source.share(ctx, f.grant(), peer, other); !errors.Is(err, errViewRevoked) {
		t.Fatalf("stream mismatch: %v", err)
	}
	peer.check = nat.ErrViewNotApproved
	if err := f.source.share(ctx, f.grant(), peer, info); !errors.Is(err, nat.ErrViewNotApproved) {
		t.Fatalf("not approved: %v", err)
	}
	peer.check = nil
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if err := f.source.share(stopped, f.grant(), peer, info); !errors.Is(err, context.Canceled) {
		t.Fatalf("local stop: %v", err)
	}
	if f.opens != 0 {
		t.Fatalf("invalid/stopped exchange opened %d sources", f.opens)
	}
	// Same friendly names, new physical output at the old primary position.
	f.screens[1].DeviceName = "fixture/replaced"
	if err := f.source.share(ctx, f.grant(), peer, info); !errors.Is(err, errViewScreenChanged) || f.opens != 0 {
		t.Fatalf("substituted primary admitted: %v", err)
	}
	release()
	release()
	if f.held != 0 || f.releases != 1 {
		t.Fatal("release not idempotent")
	}
	if err := f.source.share(ctx, f.grant(), peer, info); !errors.Is(err, errViewRevoked) {
		t.Fatalf("release replay: %v", err)
	}
	_, next := f.prepare(t)
	release()
	if f.held != 1 {
		t.Fatal("old release unlocked new reservation")
	}
	next()
}

func TestViewSourceInvalidTopologyReleasesRole(t *testing.T) {
	for _, change := range []func([]media.Display) []media.Display{func(ds []media.Display) []media.Display { return nil }, func(ds []media.Display) []media.Display { ds[1].Primary = 0; return ds }, func(ds []media.Display) []media.Display { ds[0].Primary = 1; return ds }, func(ds []media.Display) []media.Display { ds[0].DeviceName = ds[1].DeviceName; return ds }, func(ds []media.Display) []media.Display { ds[1].Width = 641; return ds }, func(ds []media.Display) []media.Display { return make([]media.Display, 16) }} {
		f := newViewSourceFixture(t)
		f.screens = change(f.screens)
		if _, release, err := f.source.prepare(t.Context(), f.inv); err == nil || release != nil || f.releases != 1 || f.held != 0 || f.opens != 0 {
			t.Fatalf("invalid topology: err=%v releases=%d opens=%d", err, f.releases, f.opens)
		}
	}
}

func TestViewSourceIDRRecoveryAndStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newViewSourceFixture(t)
		info, release := f.prepare(t)
		defer release()
		ctx, stop := context.WithTimeout(t.Context(), 8*time.Second)
		defer stop()
		idr, delta := []byte{0, 0, 1, 0x65, 1}, []byte{0, 0, 1, 0x41, 2}
		var requested, written []bool
		var attempts int
		var recovered time.Time
		f.source.withFrames = func(_ context.Context, d media.Display, run func(viewSample) error) error {
			f.opens++
			if d != f.screens[1] {
				t.Fatal("did not open selected primary")
			}
			return run(func(key bool, target int) ([]byte, error) {
				if target != accountViewKbps {
					t.Fatalf("uncapped share unexpectedly targets %d", target)
				}
				requested = append(requested, key)
				switch len(requested) {
				case 1, 4:
					return delta, nil // encoder ignored a forced key
				case 2, 5:
					return idr, nil
				case 3:
					return delta, nil // send queue full; recover at next true IDR
				default:
					if key {
						return idr, nil
					}
					return nil, nil // idle desktop
				}
			})
		}
		p := &fixtureViewSender{write: func(au []byte) error {
			attempts++
			isKey := proto.HasAnnexBIDR(au)
			written = append(written, isKey)
			switch attempts {
			case 2:
				return nat.ErrViewBackpressure
			case 3:
				recovered = time.Now()
			case 4:
				if !isKey || time.Since(recovered) < accountViewKeyInterval {
					t.Fatal("missing periodic static IDR")
				}
				stop()
			}
			return nil
		}}
		if err := f.source.share(ctx, f.grant(), p, info); !errors.Is(err, context.Canceled) {
			t.Fatalf("share: %v", err)
		}
		if len(requested) < 6 || !slices.Equal(requested[:5], []bool{true, true, false, true, true}) || !slices.Equal(written, []bool{true, false, true, true}) || f.opens != 1 {
			t.Fatalf("key recovery: requested=%v writes=%v opens=%d", requested, written, f.opens)
		}
		if err := f.source.share(t.Context(), f.grant(), p, info); !errors.Is(err, errViewRevoked) {
			t.Fatalf("reused completed share: %v", err)
		}
	})
}

func TestViewSourceDropsFrameAfterLocalStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newViewSourceFixture(t)
		info, release := f.prepare(t)
		defer release()
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		f.source.withFrames = func(_ context.Context, _ media.Display, run func(viewSample) error) error {
			return run(func(bool, int) ([]byte, error) { stop(); return []byte{0, 0, 1, 0x65, 1}, nil })
		}
		p := &fixtureViewSender{write: func([]byte) error { t.Fatal("wrote frame after local stop"); return nil }}
		if err := f.source.share(ctx, f.grant(), p, info); !errors.Is(err, context.Canceled) {
			t.Fatalf("stop during read: %v", err)
		}
	})
}
