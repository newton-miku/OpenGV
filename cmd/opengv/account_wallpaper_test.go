package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"opengv/internal/account"
	"opengv/internal/desktopui"
)

const (
	wallpaperSelfID = "123456789"
	wallpaperPeerID = "234567891"
)

func syntheticWallpaper(t *testing.T, gray byte) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 32, 18))
	for i := range img.Pix {
		img.Pix[i] = gray
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func wallpaperDirectory() account.Snapshot {
	return account.Snapshot{
		Username: "fixture", DeviceID: wallpaperSelfID, Wallpapers: true,
		Devices: []account.Device{
			{ID: wallpaperSelfID, Name: "Self"},
			{ID: wallpaperPeerID, Name: "Peer"},
		},
	}
}

type wallpaperStub struct {
	get func(context.Context, string, string) ([]byte, error)
	put func(context.Context, string, []byte) error
}

func (a wallpaperStub) Wallpaper(ctx context.Context, token, id string) ([]byte, error) {
	return a.get(ctx, token, id)
}

func (a wallpaperStub) PutWallpaper(ctx context.Context, token string, data []byte) error {
	return a.put(ctx, token, data)
}

func wallpaperController(t *testing.T, api wallpaperAPI, read func() ([]byte, error)) (*accountController, fixtureUIQueue) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	q := make(fixtureUIQueue, 128)
	c := &accountController{ctx: ctx, page: &desktopui.AccountPage{}, update: q.post,
		wallpapers: accountWallpapers{api: api, current: read}}
	t.Cleanup(func() {
		cancel()
		c.stopWallpapers()
		c.pausePoll()
		c.authWorkers.Wait()
	})
	return c, q
}

// Local reads, their UI publications and conditional PUTs are separate jobs.
func drainWallpapers(c *accountController, q fixtureUIQueue) {
	for {
		c.authWorkers.Wait()
		select {
		case f := <-q:
			f()
		default:
			return
		}
	}
}

// Exercise the real login, client and remove/logout paths against an in-memory
// loopback fixture. No user config, system image or saved credentials are used.
func TestAccountWallpaperLoginLoopback(t *testing.T) {
	local, peer := syntheticWallpaper(t, 30), syntheticWallpaper(t, 200)
	snap := wallpaperDirectory()
	snap.Devices[1].WallpaperHash = wallpaperDigest(peer)
	token := account.NewSecret()
	login := account.LoginResult{Token: token, ExpiresAt: time.Now().Add(time.Hour), Snapshot: snap}
	var gets, puts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/login" {
			_ = json.NewEncoder(w).Encode(login)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("request outside the signed-in session")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/devices/" + wallpaperPeerID + "/wallpaper":
			gets.Add(1)
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(peer)
		case "PUT /v1/device/wallpaper":
			puts.Add(1)
			var b bytes.Buffer
			if _, err := b.ReadFrom(r.Body); err != nil || !bytes.Equal(b.Bytes(), local) {
				t.Error("wrong local preview")
			}
			w.WriteHeader(http.StatusNoContent)
		case "DELETE /v1/devices/" + wallpaperPeerID, "POST /v1/logout":
			w.WriteHeader(http.StatusNoContent)
		case "GET /v1/devices":
			w.WriteHeader(http.StatusServiceUnavailable) // Removal must still evict the preview.
		default:
			t.Error("unexpected account request")
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	client, err := account.NewClient(srv.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	c, q := wallpaperController(t, client, nil)
	c.wallpapers.configure(client, true)
	if c.wallpapers.current != nil {
		t.Fatal("preview build must not inspect the system wallpaper")
	}
	resume := make(chan struct{})
	c.wallpapers.current = func() ([]byte, error) {
		select {
		case <-resume:
			return local, nil
		case <-c.ctx.Done():
			return nil, c.ctx.Err()
		}
	}
	c.api, c.deviceName = client, "Self"
	c.installation = func() (string, error) { return account.NewSecret(), nil }
	c.bind()
	p := c.page
	p.OnLogin(snap.Username, account.NewSecret())
	q.until(t, func() bool {
		return !p.Busy && p.Username == snap.Username && p.Wallpaper != nil && p.Wallpaper(wallpaperPeerID) != nil
	})
	if puts.Load() != 0 || p.Wallpaper(wallpaperSelfID) != nil || p.WallpaperJPEG("999999999") != nil {
		t.Fatal("unexpected data while local read is blocked")
	}
	status := p.Message
	close(resume)
	drainWallpapers(c, q)
	bitmap := p.Wallpaper(wallpaperPeerID)
	w, h := ui.ImageSize(bitmap)
	if w != 32 || h != 18 || !bytes.Equal(p.WallpaperJPEG(wallpaperPeerID), peer) ||
		!bytes.Equal(p.WallpaperJPEG(wallpaperSelfID), local) || p.Busy || p.Message != status {
		t.Fatal("thumbnails missing or normal login state changed")
	}
	c.acceptSnapshot(snap, nil)
	drainWallpapers(c, q)
	if p.Wallpaper(wallpaperPeerID) != bitmap || gets.Load() != 1 || puts.Load() != 1 {
		t.Fatal("unchanged snapshot transferred or replaced a preview")
	}
	p.OnRemove(wallpaperPeerID)
	q.until(t, func() bool { return !p.Busy })
	if p.Wallpaper(wallpaperPeerID) != nil || p.WallpaperJPEG(wallpaperPeerID) != nil || len(p.Devices) != 1 {
		t.Fatal("removal with failed refresh left peer data accessible")
	}
	old := p.WallpaperJPEG
	p.OnLogout()
	if old(wallpaperSelfID) != nil || p.Wallpaper != nil || p.WallpaperJPEG != nil {
		t.Fatal("logout retained wallpaper callbacks or data")
	}
	q.until(t, func() bool { return !p.Busy })
}

func TestAccountWallpaperLocalChanges(t *testing.T) {
	first, next := syntheticWallpaper(t, 40), syntheticWallpaper(t, 120)
	snap := wallpaperDirectory()
	snap.Devices[0].WallpaperHash = wallpaperDigest(first)
	token := account.NewSecret()
	data := first
	var readErr, putErr error
	var reads int
	var sent [][]byte
	c, q := wallpaperController(t, wallpaperStub{put: func(ctx context.Context, tok string, b []byte) error {
		if tok != token || ctx.Err() != nil {
			t.Error("wrong upload session")
		}
		sent = append(sent, b)
		return putErr
	}}, func() ([]byte, error) {
		reads++
		return data, readErr
	})
	c.useAccount(token, time.Now().Add(time.Hour), snap)
	drainWallpapers(c, q)
	firstImage := c.page.Wallpaper(wallpaperSelfID)
	for range 10 {
		c.acceptSnapshot(snap, nil)
	}
	drainWallpapers(c, q)
	if reads != 1 || len(sent) != 0 || firstImage == nil {
		t.Fatal("identical advertised digest or read throttling ignored")
	}
	check := func() {
		c.wallpapers.session.lastRead = time.Time{}
		c.acceptSnapshot(snap, nil)
		drainWallpapers(c, q)
	}
	data, readErr = nil, errors.New("unavailable")
	check()
	data = next
	check()
	data, readErr = []byte("invalid JPEG"), nil
	check()
	if len(sent) != 0 || c.page.Wallpaper(wallpaperSelfID) != firstImage {
		t.Fatal("failed read or invalid JPEG overwrote a good preview")
	}
	data, putErr = next, account.ErrBusy
	check()
	putErr = nil
	check()
	check() // Even a late snapshot with the old digest must not repeat a successful PUT.
	if len(sent) != 2 || !bytes.Equal(sent[0], next) || !bytes.Equal(sent[1], next) {
		t.Fatal("failed PUT was not retried, or successful PUT was repeated")
	}
	snap.Devices[0].WallpaperHash = wallpaperDigest(next)
	check()
	snap.Devices[0].WallpaperHash = "" // Server eviction after acknowledging the upload.
	check()
	if len(sent) != 3 || !bytes.Equal(sent[2], next) {
		t.Fatal("server-side eviction did not resynchronize")
	}
	snap.Devices[0].WallpaperHash = wallpaperDigest(next)
	data = nil
	check()
	check()
	if len(sent) != 4 || sent[3] != nil || c.page.Wallpaper(wallpaperSelfID) != nil {
		t.Fatal("explicit clear must be sent exactly once")
	}
}

func TestAccountWallpaperSnapshotIsolation(t *testing.T) {
	first, second := syntheticWallpaper(t, 80), syntheticWallpaper(t, 180)
	snap := wallpaperDirectory()
	snap.Devices[1].WallpaperHash = wallpaperDigest(first)
	data := first
	var calls int
	c, q := wallpaperController(t, wallpaperStub{get: func(_ context.Context, _, id string) ([]byte, error) {
		calls++
		if id != wallpaperPeerID {
			t.Error("unexpected download target")
		}
		return data, nil
	}}, func() ([]byte, error) {
		t.Error("read outside an authorized directory")
		return nil, nil
	})
	expiry := time.Now().Add(time.Hour)
	c.showSnapshot(snap) // Not signed in.
	c.useAccount("invalid-token", expiry, snap)
	c.useAccount(account.NewSecret(), time.Now().Add(-time.Second), snap)
	missing := snap
	missing.Devices = missing.Devices[1:]
	c.useAccount(account.NewSecret(), expiry, missing)
	snap.Wallpapers = false
	c.useAccount(account.NewSecret(), expiry, snap)
	drainWallpapers(c, q)
	if calls != 0 || c.page.Wallpaper != nil {
		t.Fatal("anonymous, expired or unsupported directory transferred a preview")
	}
	c.wallpapers.current = nil
	snap.Wallpapers = true
	c.acceptSnapshot(snap, nil)
	c.authWorkers.Wait() // Hold the first publication until the hash changes.
	stale := awaitDesktopFixture(t, c.ctx, q, "first wallpaper")
	snap.Devices[1].WallpaperHash = wallpaperDigest(second)
	c.acceptSnapshot(snap, nil)
	drainWallpapers(c, q) // GET still returns the first JPEG.
	stale()
	if c.page.Wallpaper(wallpaperPeerID) != nil || c.page.WallpaperJPEG(wallpaperPeerID) != nil {
		t.Fatal("stale publication or mismatched response entered the cache")
	}
	data = []byte("not a JPEG")
	snap.Devices[1].WallpaperHash = wallpaperDigest(data)
	c.acceptSnapshot(snap, nil)
	drainWallpapers(c, q)
	if c.page.WallpaperJPEG(wallpaperPeerID) != nil {
		t.Fatal("malformed image reached the launch callback")
	}
	data = second
	snap.Devices[1].WallpaperHash = wallpaperDigest(second)
	c.acceptSnapshot(snap, nil)
	drainWallpapers(c, q)
	old := c.page.WallpaperJPEG
	if !bytes.Equal(old(wallpaperPeerID), second) {
		t.Fatal("valid replacement missing")
	}
	snap.Devices[1].WallpaperHash = ""
	c.acceptSnapshot(snap, nil)
	if old(wallpaperPeerID) != nil {
		t.Fatal("server-side clear left stale image accessible")
	}
	snap.Devices[1].WallpaperHash = wallpaperDigest(second)
	c.acceptSnapshot(snap, nil)
	c.authWorkers.Wait()
	snap.Username = "other"
	c.useAccount(account.NewSecret(), expiry, snap)
	if c.page.WallpaperJPEG(wallpaperPeerID) != nil {
		t.Fatal("new login inherited the old directory")
	}
	awaitDesktopFixture(t, c.ctx, q, "old login wallpaper")()
	if c.page.WallpaperJPEG(wallpaperPeerID) != nil {
		t.Fatal("old queued result published to a new account")
	}
	drainWallpapers(c, q)
	if old(wallpaperPeerID) != nil || !bytes.Equal(c.page.WallpaperJPEG(wallpaperPeerID), second) {
		t.Fatal("lookup retargeted across accounts")
	}
	snap.Wallpapers = false
	c.acceptSnapshot(snap, nil)
	if c.page.WallpaperJPEG != nil || c.page.Wallpaper != nil {
		t.Fatal("capability removal left wallpapers enabled")
	}
}

func TestAccountWallpaperCancelPending(t *testing.T) {
	snap := wallpaperDirectory()
	data := syntheticWallpaper(t, 50)
	snap.Devices[1].WallpaperHash = wallpaperDigest(data)
	for _, id := range []string{"345678912", "456789123"} {
		snap.Devices = append(snap.Devices, account.Device{ID: id, Name: "More", WallpaperHash: wallpaperDigest(data)})
	}
	gets := make(chan context.Context, 8)
	reads := make(chan struct{}, 8)
	release := make(chan struct{})
	c, q := wallpaperController(t, wallpaperStub{
		get: func(ctx context.Context, _, _ string) ([]byte, error) {
			gets <- ctx
			<-release // Simulate a result that arrives despite cancellation.
			return data, nil
		},
		put: func(context.Context, string, []byte) error {
			t.Error("a late read triggered an upload")
			return nil
		},
	}, func() ([]byte, error) {
		reads <- struct{}{}
		<-release
		return data, nil
	})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	expiry := time.Now().Add(time.Hour)
	c.useAccount(account.NewSecret(), expiry, snap)
	awaitDesktopFixture(t, c.ctx, reads, "local read")
	a := awaitDesktopFixture(t, c.ctx, gets, "first download")
	b := awaitDesktopFixture(t, c.ctx, gets, "second download")
	for range 5 {
		c.acceptSnapshot(snap, nil)
	}
	snap.Devices = snap.Devices[:1]
	c.acceptSnapshot(snap, nil)
	if a.Err() == nil || b.Err() == nil {
		t.Fatal("removing devices failed to cancel downloads")
	}
	c.wallpapers.current = nil
	snap.Username = "replacement"
	c.useAccount(account.NewSecret(), expiry, snap)
	unblock()
	drainWallpapers(c, q)
	if len(gets) != 0 || len(reads) != 0 || c.page.Wallpaper(wallpaperSelfID) != nil || c.page.Wallpaper(wallpaperPeerID) != nil {
		t.Fatal("excess concurrent work or stale publication after replacement")
	}
}

func TestAccountWallpaperRevocation(t *testing.T) {
	data := syntheticWallpaper(t, 70)
	snap := wallpaperDirectory()
	snap.Devices[1].WallpaperHash = wallpaperDigest(data)
	put := make(chan context.Context, 1)
	c, q := wallpaperController(t, wallpaperStub{
		get: func(context.Context, string, string) ([]byte, error) { return data, nil },
		put: func(ctx context.Context, _ string, _ []byte) error {
			put <- ctx
			<-ctx.Done()
			return ctx.Err()
		},
	}, func() ([]byte, error) { return data, nil })
	c.useAccount(account.NewSecret(), time.Now().Add(time.Hour), snap)
	q.until(t, func() bool {
		return c.page.Wallpaper(wallpaperPeerID) != nil && c.page.Wallpaper(wallpaperSelfID) != nil
	})
	ctx := awaitDesktopFixture(t, c.ctx, put, "blocked upload")
	old := c.page.WallpaperJPEG
	c.acceptSnapshot(account.Snapshot{}, account.ErrPolicyBlocked)
	if ctx.Err() == nil || old(wallpaperPeerID) != nil || old(wallpaperSelfID) != nil || c.token == "" {
		t.Fatal("policy denial should stop only wallpaper sharing")
	}
	drainWallpapers(c, q)
	c.wallpapers.current = nil
	snap.Devices = append(snap.Devices,
		account.Device{ID: "345678912", Name: "Third", WallpaperHash: wallpaperDigest(data)},
		account.Device{ID: "456789123", Name: "Fourth", WallpaperHash: wallpaperDigest(data)})
	var requests atomic.Int32
	c.wallpapers.api = wallpaperStub{get: func(context.Context, string, string) ([]byte, error) {
		requests.Add(1)
		return nil, account.ErrSession
	}}
	c.acceptSnapshot(snap, nil)
	c.authWorkers.Wait()
	if requests.Load() > 2 || c.wallpapers.session.active() {
		t.Fatal("queued downloads continued after the broker rejected this session")
	}
	drainWallpapers(c, q)
	if c.wallpapers.session != nil || c.token == "" || c.page.Busy || c.page.Message != "" {
		t.Fatal("thumbnail rejection leaked into normal account processing")
	}
}
