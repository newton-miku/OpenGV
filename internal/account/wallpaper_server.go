package account

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"time"

	"golang.org/x/time/rate"
)

const (
	maxWallpapers = 256 // At most 12 MiB of JPEGs across all accounts.
	wallpaperTTL  = 24 * time.Hour
)

// Cache by login instance. Neither a stable installation nor a recycled
// public ID can inherit another login's preview. All access is under s.mu.
type wallpaperCache map[tokenHash]cachedWallpaper

type cachedWallpaper struct {
	data    []byte // immutable, so a slow response can finish without s.mu
	hash    string
	expires time.Time
}

func (cache wallpaperCache) put(key tokenHash, entry cachedWallpaper) {
	if _, replacing := cache[key]; !replacing && len(cache) >= maxWallpapers {
		// Evict expired entries first, otherwise the earliest to expire.
		var victim tokenHash
		var earliest time.Time
		for k, v := range cache {
			if earliest.IsZero() || v.expires.Before(earliest) {
				victim, earliest = k, v.expires
			}
		}
		delete(cache, victim)
	}
	cache[key] = entry
}

// One timer releases idle accounts' bytes even if nobody polls again. Every
// upload has the same TTL, so a new entry cannot precede the current wakeup.
func (s *Server) expireWallpapers() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	var next time.Time
	for key, entry := range s.wallpapers {
		if !now.Before(entry.expires) {
			delete(s.wallpapers, key)
		} else if next.IsZero() || entry.expires.Before(next) {
			next = entry.expires
		}
	}
	if next.IsZero() {
		s.wallpaperTimer = nil
	} else {
		s.wallpaperTimer.Reset(next.Sub(now))
	}
}

// Snapshots and downloads must agree on visibility. Reads do not extend TTL.
func (s *Server) wallpaperLocked(now time.Time, key tokenHash, a activeSession) cachedWallpaper {
	entry, ok := s.wallpapers[key]
	if !ok {
		return cachedWallpaper{}
	}
	if !now.Before(entry.expires) || !now.Before(a.expires) {
		delete(s.wallpapers, key)
		return cachedWallpaper{}
	}
	if s.riskDeniesTokenLocked(now, key, a) {
		return cachedWallpaper{}
	}
	return entry
}

// Only a live account login, still current for its enrollment, may use
// either endpoint. This does not renew presence or a receiving lease.
func (s *Server) wallpaperSessionLocked(r *http.Request, now time.Time) (tokenHash, activeSession, int) {
	key, a, ok := s.authorize(r, now)
	current, bound := s.byDevice[a.device]
	_, known := s.data.Users[a.device.username].Devices[a.device.installation]
	if !ok || !bound || current != key || !known || s.wallpapers == nil {
		return key, a, http.StatusUnauthorized
	}
	if s.guardRequestLocked(r, now, key, a) {
		return key, a, http.StatusForbidden
	}
	return key, a, http.StatusOK
}

func writeWallpaperStatus(w http.ResponseWriter, status int) {
	if status == http.StatusForbidden {
		writeRiskBlocked(w)
		return
	}
	w.WriteHeader(status)
}

func (s *Server) handlePutWallpaper(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" || len(r.Header.Values("Origin")) != 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	now := s.now()
	key, a, status := s.wallpaperSessionLocked(r, now)
	if status == http.StatusOK && r.ContentLength != 0 {
		if a.wallpaperPut == nil {
			a.wallpaperPut = rate.NewLimiter(rate.Every(HeartbeatPeriod), 4)
			s.sessions[key] = a
		}
		if !a.wallpaperPut.AllowN(now, 1) {
			status = http.StatusTooManyRequests
		}
	}
	s.mu.Unlock()
	if status != http.StatusOK {
		writeWallpaperStatus(w, status)
		return
	}

	// Bound simultaneous body reads and pixel allocations across all users.
	if r.ContentLength != 0 {
		select {
		case s.wallpaperUploads <- struct{}{}:
			defer func() { <-s.wallpaperUploads }()
		default:
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
	}
	data, status := readWallpaper(r.Header, r.Body, r.ContentLength)
	if status != http.StatusOK {
		w.WriteHeader(status)
		return
	}
	var entry cachedWallpaper
	if len(data) != 0 {
		sum := sha256.Sum256(data)
		entry = cachedWallpaper{data: bytes.Clone(data), hash: hex.EncodeToString(sum[:])}
	}
	writeWallpaperStatus(w, s.commitWallpaper(r, key, a.wallpaperRev, entry))
}

// The login or policy may have changed while reading and decoding.
func (s *Server) commitWallpaper(r *http.Request, key tokenHash, revision uint64, entry cachedWallpaper) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	current, session, status := s.wallpaperSessionLocked(r, now)
	if status != http.StatusOK {
		return status
	}
	if current != key {
		return http.StatusUnauthorized
	}
	if len(entry.data) == 0 {
		// A slow upload started before this clear must not restore the image.
		session.wallpaperRev++
		s.sessions[key] = session
		delete(s.wallpapers, key)
		return http.StatusNoContent
	}
	if session.wallpaperRev != revision {
		return http.StatusConflict
	}
	entry.expires = now.Add(wallpaperTTL)
	s.wallpapers.put(key, entry)
	if s.wallpaperTimer == nil {
		s.wallpaperTimer = time.AfterFunc(wallpaperTTL, s.expireWallpapers)
	}
	return http.StatusNoContent
}

func (s *Server) handleGetWallpaper(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if r.URL.RawQuery != "" || len(r.Header.Values("Origin")) != 0 || r.ContentLength != 0 || !validDeviceID(id) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	data, status := s.lookupWallpaper(r, id)
	if status != http.StatusOK {
		writeWallpaperStatus(w, status)
		return
	}
	// Slow readers may still reference an image after replacement or eviction.
	select {
	case s.wallpaperDownloads <- struct{}{}:
		defer func() { <-s.wallpaperDownloads }()
	default:
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	w.Header().Set("Content-Type", wallpaperMedia)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
}

func (s *Server) lookupWallpaper(r *http.Request, id string) ([]byte, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	key, a, status := s.wallpaperSessionLocked(r, now)
	if status != http.StatusOK {
		return nil, status
	}
	if a.wallpaperGet == nil {
		a.wallpaperGet = rate.NewLimiter(2, 2*MaxDevices)
		s.sessions[key] = a
	}
	if !a.wallpaperGet.AllowN(now, 1) {
		return nil, http.StatusTooManyRequests
	}
	// Resolve only within this account. Missing, signed-out, blocked and
	// out-of-account devices all produce the same empty response.
	for install, device := range s.data.Users[a.device.username].Devices {
		if device.ID != id {
			continue
		}
		en := enrollment{a.device.username, install}
		target, bound := s.byDevice[en]
		peer, live := s.sessions[target]
		if bound && live && peer.device == en {
			if entry := s.wallpaperLocked(now, target, peer); entry.data != nil {
				return entry.data, http.StatusOK
			}
		}
		break
	}
	return nil, http.StatusNotFound
}
