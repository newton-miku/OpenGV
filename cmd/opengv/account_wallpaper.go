package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"github.com/egoist/mygo/ui"

	"opengv/internal/account"
	"opengv/internal/wallpaper"
)

const wallpaperReadInterval = time.Minute

type wallpaperAPI interface {
	PutWallpaper(context.Context, string, []byte) error
	Wallpaper(context.Context, string, string) ([]byte, error)
}

type accountWallpapers struct {
	api     wallpaperAPI
	current func() ([]byte, error)
	session *wallpaperSession
}

func (w *accountWallpapers) configure(client *account.Client, devHTTP bool) {
	w.api = client
	w.current = nil
	// Loopback fixtures and the isolated preview must never sample the host.
	if !devHTTP {
		w.current = wallpaper.CurrentJPEG
	}
}

type wallpaperPreview struct {
	hash   string
	jpeg   []byte
	source ui.ImageSource
}

type wallpaperPeer struct {
	wallpaperPreview
	cancel context.CancelFunc
}

// UI-thread state for exactly one authenticated directory. Workers use the
// immutable login and publish back to this session, never a replacement.
type wallpaperSession struct {
	ctx                       context.Context
	cancel                    context.CancelFunc
	token, username, deviceID string
	expires                   time.Time
	peers                     map[string]*wallpaperPeer
	slots                     chan struct{}

	local                 wallpaperPreview
	lastRead              time.Time
	reading               bool
	advertised, confirmed string
}

func (s *wallpaperSession) active() bool {
	return s.ctx.Err() == nil && time.Now().Before(s.expires)
}

func (s *wallpaperSession) preview(id string) wallpaperPreview {
	if s.active() {
		if id == s.deviceID {
			return s.local
		}
		if p := s.peers[id]; p != nil {
			return p.wallpaperPreview
		}
	}
	return wallpaperPreview{}
}

func (w *accountWallpapers) remove(id string) {
	if s := w.session; s != nil {
		if p := s.peers[id]; p != nil {
			p.cancel()
			delete(s.peers, id)
		}
	}
}

func (c *accountController) stopWallpapers() {
	if s := c.wallpapers.session; s != nil {
		s.cancel()
		s.peers, s.local = nil, wallpaperPreview{}
		c.page.Wallpaper, c.page.WallpaperJPEG = nil, nil
		c.wallpapers.session = nil
	}
}

// Called only for accepted login, restore and directory responses. Neither a
// guest lease nor an arbitrary UI lookup can initiate a transfer.
func (c *accountController) syncWallpapers(snapshot account.Snapshot) {
	w := &c.wallpapers
	if w.api == nil || !snapshot.Wallpapers || !account.ValidSecret(c.token) ||
		c.ctx.Err() != nil || !time.Now().Before(c.expiresAt) ||
		snapshot.Username == "" || snapshot.Username != c.page.Username ||
		snapshot.DeviceID == "" || snapshot.DeviceID != c.deviceID {
		c.stopWallpapers()
		return
	}
	// account.Client validates device IDs, membership, hash syntax and size.
	want := make(map[string]string, len(snapshot.Devices))
	for _, d := range snapshot.Devices {
		want[d.ID] = d.WallpaperHash
	}
	self, ok := want[c.deviceID]
	if !ok {
		c.stopWallpapers()
		return
	}
	s := w.session
	if s == nil || !s.active() || s.token != c.token || s.username != snapshot.Username ||
		s.deviceID != c.deviceID || !s.expires.Equal(c.expiresAt) {
		c.stopWallpapers()
		ctx, cancel := context.WithDeadline(c.ctx, c.expiresAt)
		s = &wallpaperSession{
			ctx: ctx, cancel: cancel, token: c.token, username: snapshot.Username,
			deviceID: c.deviceID, expires: c.expiresAt,
			peers: make(map[string]*wallpaperPeer), slots: make(chan struct{}, 2),
		}
		w.session = s
		c.page.Wallpaper = func(id string) ui.ImageSource { return s.preview(id).source }
		c.page.WallpaperJPEG = func(id string) []byte { return s.preview(id).jpeg }
	}
	for id, p := range s.peers {
		if p.hash != want[id] {
			w.remove(id)
		}
	}
	for id, hash := range want {
		if id != s.deviceID && hash != "" && s.peers[id] == nil {
			c.fetchWallpaper(s, id, hash)
		}
	}
	c.sampleWallpaper(s, self)
}

func wallpaperDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func decodeWallpaper(data []byte, hash string) (wallpaperPreview, error) {
	img, err := wallpaper.DecodeJPEG(data)
	if err != nil {
		return wallpaperPreview{}, err
	}
	return wallpaperPreview{hash: hash, jpeg: data[:len(data):len(data)], source: ui.NewBitmap(img)}, nil
}

// Revoke queued transfers immediately, even if the UI has not processed the
// rejection yet. Normal login state remains owned by the account controller.
func (c *accountController) publishWallpaper(s *wallpaperSession, err error, update func()) {
	denied := errors.Is(err, account.ErrSession) || errors.Is(err, account.ErrPolicyBlocked)
	if denied {
		s.cancel()
	}
	c.publish(func() {
		if c.wallpapers.session != s {
			return
		}
		if denied {
			c.stopWallpapers()
		} else if s.active() {
			update()
		}
	})
}

func (c *accountController) fetchWallpaper(s *wallpaperSession, id, hash string) {
	ctx, cancel := context.WithCancel(s.ctx)
	p := &wallpaperPeer{wallpaperPreview: wallpaperPreview{hash: hash}, cancel: cancel}
	s.peers[id] = p
	api := c.wallpapers.api
	c.authWorkers.Go(func() {
		defer cancel()
		select {
		case s.slots <- struct{}{}:
			defer func() { <-s.slots }()
		case <-ctx.Done():
			return
		}
		if ctx.Err() != nil || !s.active() {
			return
		}
		data, err := api.Wallpaper(ctx, s.token, id)
		if ctx.Err() != nil {
			return
		}
		var preview wallpaperPreview
		if err == nil && wallpaperDigest(data) == hash {
			preview, err = decodeWallpaper(data, hash)
		}
		c.publishWallpaper(s, err, func() {
			// A removal followed by re-enrollment can even reuse the same hash.
			if s.peers[id] != p {
				return
			}
			if preview.source == nil {
				delete(s.peers, id) // Retry only on another accepted snapshot.
			} else {
				p.wallpaperPreview = preview
			}
		})
	})
}

func (c *accountController) sampleWallpaper(s *wallpaperSession, advertised string) {
	// A snapshot already in flight when PUT succeeded may still advertise
	// the old hash. Keep the acknowledgement until the directory changes.
	if advertised != s.advertised {
		s.advertised, s.confirmed = advertised, advertised
	}
	read := c.wallpapers.current
	if read == nil || s.reading || time.Since(s.lastRead) < wallpaperReadInterval {
		return
	}
	s.lastRead, s.reading = time.Now(), true
	previous := s.local
	c.authWorkers.Go(func() {
		if !s.active() {
			return
		}
		data, err := read()
		if !s.active() {
			return
		}
		var next wallpaperPreview
		// Only an explicit (nil, nil) means clear. A file error never sends
		// anything, even if the reader also returned partial bytes.
		if err == nil && data != nil {
			hash := wallpaperDigest(data)
			if hash == previous.hash {
				next = previous
			} else {
				next, err = decodeWallpaper(data, hash)
			}
		}
		c.publishWallpaper(s, err, func() {
			s.reading = false
			if err != nil {
				return
			}
			s.local = next
			if next.hash != s.confirmed {
				c.putWallpaper(s, next)
			}
		})
	})
}

func (c *accountController) putWallpaper(s *wallpaperSession, next wallpaperPreview) {
	api := c.wallpapers.api
	s.reading = true
	c.authWorkers.Go(func() {
		if !s.active() {
			return
		}
		err := api.PutWallpaper(s.ctx, s.token, next.jpeg)
		c.publishWallpaper(s, err, func() {
			s.reading = false
			if err == nil {
				s.confirmed = next.hash
			}
		})
	})
}
