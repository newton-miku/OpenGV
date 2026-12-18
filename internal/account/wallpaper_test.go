package account

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func testWallpaper(t *testing.T, width, height int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, width, height)), nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func checkWallpaperHash(t *testing.T, snapshot Snapshot, id, want string) {
	t.Helper()
	if !snapshot.Wallpapers {
		t.Fatal("missing wallpaper capability")
	}
	for _, d := range snapshot.Devices {
		if d.ID == id {
			if d.WallpaperHash != want {
				t.Fatalf("wallpaper hash %q, want %q", d.WallpaperHash, want)
			}
			return
		}
	}
	t.Fatal("missing device")
}

func TestWallpaperPrivateDirectory(t *testing.T) {
	s, c, advance := setupViewDirectory(t)
	ctx := t.Context()
	install := NewSecret()
	a := testLogin(t, c, "alice", install, "A")
	id := a.Snapshot.DeviceID
	checkWallpaperHash(t, a.Snapshot, id, "")
	data := testWallpaper(t, 640, 360)
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	if err := c.PutWallpaper(ctx, a.Token, data); err != nil {
		t.Fatal(err)
	}
	b := testLogin(t, c, "alice", NewSecret(), "B")
	checkWallpaperHash(t, b.Snapshot, id, hash)
	checkWallpaperHash(t, b.Snapshot, b.Snapshot.DeviceID, "")
	other := testLogin(t, c, "bob", install, "Same installation")
	if got, err := c.Wallpaper(ctx, other.Token, id); got != nil || !errors.Is(err, ErrWallpaperUnavailable) {
		t.Fatalf("cross-account read: %v", err)
	}
	advance(onlineFor + time.Second)
	for _, token := range []string{a.Token, b.Token} {
		got, err := c.Wallpaper(ctx, token, id)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("preview read: %v", err)
		}
	}
	snap, err := c.Devices(ctx, b.Token)
	if err != nil {
		t.Fatal(err)
	}
	checkWallpaperHash(t, snap, id, hash)
	for _, d := range snap.Devices {
		if d.ID == id && d.Online {
			t.Fatal("wallpaper access renewed presence")
		}
	}
	w := moderationRequest(s, http.MethodGet, "/v1/devices", b.Token, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"wallpapers":true`) ||
		!strings.Contains(w.Body.String(), `"wallpaperHash":"`+hash+`"`) || w.Body.Len() > 512 {
		t.Fatal("snapshot should contain only the capability and identifier")
	}
	if err := c.PutWallpaper(ctx, b.Token, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Wallpaper(ctx, b.Token, id); err != nil || !bytes.Equal(got, data) {
		t.Fatal("clearing B changed A")
	}
	if err := c.PutWallpaper(ctx, a.Token, []byte{}); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Wallpaper(ctx, b.Token, id); got != nil || !errors.Is(err, ErrWallpaperUnavailable) {
		t.Fatalf("cleared preview: %v", err)
	}
	snap, err = c.Devices(ctx, b.Token)
	if err != nil {
		t.Fatal(err)
	}
	checkWallpaperHash(t, snap, id, "")
}

func TestWallpaperJPEGAndWireLimits(t *testing.T) {
	s, c, advance := setupViewDirectory(t)
	a := testLogin(t, c, "alice", NewSecret(), "A")
	ctx := t.Context()
	// Pad a valid JPEG with a comment segment to exactly the transfer limit.
	base := testWallpaper(t, 640, 360)
	size := maxWallpaperBytes - len(base) - 2
	data := []byte{0xff, 0xd8, 0xff, 0xfe, byte(size >> 8), byte(size)}
	data = append(data, make([]byte, size-2)...)
	data = append(data, base[2:]...)
	if len(data) != 48<<10 || maxRequest != 8<<10 {
		t.Fatal("unexpected wire limits")
	}
	if err := c.PutWallpaper(ctx, a.Token, data); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		body   []byte
		status int
	}{
		{"opaque", []byte("bogus"), 400},
		{"truncated", base[:len(base)-1], 400},
		{"trailing", bytes.Join([][]byte{base, base}, nil), 400},
		{"wide", testWallpaper(t, 641, 1), 400},
		{"tall", testWallpaper(t, 1, 361), 400},
		{"oversize", append(bytes.Clone(data), 0), 413},
	} {
		t.Run(tc.name, func(t *testing.T) {
			advance(HeartbeatPeriod)
			if err := c.PutWallpaper(ctx, a.Token, tc.body); err == nil {
				t.Fatal("client accepted invalid wallpaper")
			}
			moderationStatus(t, wallpaperHTTP(s, "PUT", wallpaperPath, a.Token, tc.body), tc.status)
		})
	}
	for _, tc := range []struct {
		header, value string
		status        int
	}{
		{"Origin", "https://example.invalid", 400},
		{"Content-Type", "text/plain", 415},
		{"Content-Encoding", "gzip", 415},
		{"Authorization", "Bearer " + a.Token, 401},
	} {
		advance(HeartbeatPeriod)
		r := httptest.NewRequest("PUT", wallpaperPath, bytes.NewReader(base))
		r.Header.Set("Authorization", "Bearer "+a.Token)
		r.Header.Set("Content-Type", wallpaperMedia)
		if tc.header == "Authorization" {
			r.Header.Add(tc.header, tc.value)
		} else {
			r.Header.Set(tc.header, tc.value)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		moderationStatus(t, w, tc.status)
	}
	stream := bytes.NewReader(make([]byte, maxWallpaperBytes*2))
	r := httptest.NewRequest("PUT", wallpaperPath, stream)
	r.ContentLength = -1
	r.Header.Set("Authorization", "Bearer "+a.Token)
	r.Header.Set("Content-Type", wallpaperMedia)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 413 || stream.Len() != maxWallpaperBytes-1 {
		t.Fatal("unbounded upload read")
	}
	got, err := c.Wallpaper(ctx, a.Token, a.Snapshot.DeviceID)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("invalid PUT changed the previous preview", err)
	}
}

func TestWallpaperRechecksInFlightUpload(t *testing.T) {
	s, c, _ := setupViewDirectory(t)
	a := testLogin(t, c, "alice", NewSecret(), "A")
	b := testLogin(t, c, "alice", NewSecret(), "B")
	data := testWallpaper(t, 32, 24)
	for _, tc := range []struct {
		interrupt func() error
		status    int
	}{
		{func() error { return c.PutWallpaper(t.Context(), a.Token, nil) }, 409},
		{func() error { return c.RemoveDevice(t.Context(), b.Token, a.Snapshot.DeviceID) }, 401},
	} {
		r := httptest.NewRequest("PUT", wallpaperPath, bytes.NewReader(data))
		r.Header.Set("Authorization", "Bearer "+a.Token)
		r.Header.Set("Content-Type", wallpaperMedia)
		r.Body = io.NopCloser(io.MultiReader(accountTestRead(func([]byte) (int, error) {
			if !s.mu.TryLock() {
				t.Fatal("directory lock held during upload")
			}
			s.mu.Unlock()
			if err := tc.interrupt(); err != nil {
				t.Fatal(err)
			}
			return 0, io.EOF
		}), r.Body))
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		moderationStatus(t, w, tc.status)
		s.mu.RLock()
		count := len(s.wallpapers)
		s.mu.RUnlock()
		if count != 0 {
			t.Fatal("delayed upload restored a preview")
		}
	}
}

func TestWallpaperIdleExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, err := OpenServer(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if err := s.AddUser("alice", accountTestPassword); err != nil {
			t.Fatal(err)
		}
		body, _ := json.Marshal(LoginRequest{"alice", accountTestPassword, NewSecret(), "A"})
		w := moderationRequest(s, "POST", "/v1/login", "", string(body))
		var login LoginResult
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &login) != nil {
			t.Fatal("login failed")
		}
		data := testWallpaper(t, 32, 24)
		moderationStatus(t, wallpaperHTTP(s, "PUT", wallpaperPath, login.Token, data), 204)
		time.Sleep(wallpaperTTL / 2)
		moderationStatus(t, wallpaperHTTP(s, "PUT", wallpaperPath, login.Token, data), 204)
		time.Sleep(wallpaperTTL / 2)
		synctest.Wait()
		if len(s.wallpapers) != 1 {
			t.Fatal("timer discarded refreshed entry")
		}
		time.Sleep(wallpaperTTL / 2)
		synctest.Wait()
		if len(s.wallpapers) != 0 || s.wallpaperTimer != nil {
			t.Fatal("idle cache did not release data and timer")
		}
	})
}

func TestWallpaperClientLimits(t *testing.T) {
	c, err := NewClient("https://accounts.example.test", false)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	token, id := NewSecret(), "123456789"
	data := testWallpaper(t, 40, 30)
	c.http.Transport = accountTestRoundTrip(func(*http.Request) (*http.Response, error) {
		t.Fatal("invalid inputs reached the server")
		return nil, io.ErrUnexpectedEOF
	})
	if err := c.PutWallpaper(ctx, "", data); !errors.Is(err, ErrSession) {
		t.Fatal("empty credential", err)
	}
	if err := c.PutWallpaper(ctx, token, make([]byte, maxWallpaperBytes+1)); err == nil {
		t.Fatal("oversized upload")
	}
	if _, err := c.Wallpaper(ctx, token, id+"?x"); !errors.Is(err, ErrDevice) {
		t.Fatal("ambiguous device ID", err)
	}
	for _, tc := range []struct {
		name, media string
		body        []byte
		size        int64
		read        int
	}{
		{"oversize length", wallpaperMedia, data, maxWallpaperBytes + 1, 0},
		{"oversize stream", wallpaperMedia, make([]byte, 2*maxWallpaperBytes), -1, maxWallpaperBytes + 1},
		{"wrong type", "text/plain", data, -1, 0},
		{"bad JPEG", wallpaperMedia, []byte("bad"), 3, 3},
		{"empty", wallpaperMedia, nil, 0, 0},
		{"length mismatch", wallpaperMedia, data, int64(len(data) + 1), len(data)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := bytes.NewReader(tc.body)
			c.http.Transport = accountTestRoundTrip(func(r *http.Request) (*http.Response, error) {
				if r.Header.Get("Authorization") != "Bearer "+token || r.URL.Path != deviceWallpaperPath(id) || r.URL.RawQuery != "" {
					t.Fatal("unexpected request")
				}
				h := http.Header{"Content-Type": {tc.media}}
				return &http.Response{StatusCode: 200, Header: h, ContentLength: tc.size, Body: io.NopCloser(reader)}, nil
			})
			got, err := c.Wallpaper(ctx, token, id)
			if got != nil || !errors.Is(err, ErrService) || len(tc.body)-reader.Len() != tc.read {
				t.Fatalf("read %d bytes, error %v", len(tc.body)-reader.Len(), err)
			}
		})
	}
	c.http.Transport = accountTestRoundTrip(func(r *http.Request) (*http.Response, error) {
		cancel()
		return nil, r.Context().Err()
	})
	if _, err := c.Wallpaper(ctx, token, id); !errors.Is(err, context.Canceled) {
		t.Fatal("lost caller cancellation", err)
	}
}

func TestWallpaperThrottlingAllowsClear(t *testing.T) {
	s, c, advance := setupViewDirectory(t)
	a := testLogin(t, c, "alice", NewSecret(), "A")
	ctx, id := t.Context(), a.Snapshot.DeviceID
	data := testWallpaper(t, 32, 24)
	for range 4 {
		if err := c.PutWallpaper(ctx, a.Token, data); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.PutWallpaper(ctx, a.Token, data); !errors.Is(err, ErrBusy) {
		t.Fatalf("upload throttle: %v", err)
	}
	for range cap(s.wallpaperDownloads) {
		s.wallpaperDownloads <- struct{}{}
	}
	if _, err := c.Wallpaper(ctx, a.Token, id); !errors.Is(err, ErrBusy) {
		t.Fatalf("download throttle: %v", err)
	}
	<-s.wallpaperDownloads
	for range cap(s.wallpaperUploads) {
		s.wallpaperUploads <- struct{}{}
	}
	if err := c.PutWallpaper(ctx, a.Token, nil); err != nil {
		t.Fatal("clear throttled", err)
	}
	if _, err := c.Wallpaper(ctx, a.Token, id); !errors.Is(err, ErrWallpaperUnavailable) {
		t.Fatal("clear failed", err)
	}
	advance(HeartbeatPeriod)
	if err := c.PutWallpaper(ctx, a.Token, data); !errors.Is(err, ErrBusy) {
		t.Fatalf("global upload throttle: %v", err)
	}
}

func TestWallpaperRevocationAndRestart(t *testing.T) {
	s, c, _ := setupViewDirectory(t)
	ctx := t.Context()
	install := NewSecret()
	a := testLogin(t, c, "alice", install, "A")
	b := testLogin(t, c, "alice", NewSecret(), "B")
	id := a.Snapshot.DeviceID
	data := testWallpaper(t, 32, 24)
	for _, event := range []string{"logout", "remove", "rotate", "restart"} {
		if err := c.PutWallpaper(ctx, a.Token, data); err != nil {
			t.Fatal(err)
		}
		old := a.Token
		switch event {
		case "logout":
			if err := c.Logout(ctx, a.Token); err != nil {
				t.Fatal(err)
			}
		case "remove":
			if err := c.RemoveDevice(ctx, b.Token, id); err != nil {
				t.Fatal(err)
			}
		case "restart":
			body, err := os.ReadFile(s.path)
			if err != nil || bytes.Contains(body, []byte("wallpaper")) || bytes.Contains(body, fmt.Appendf(nil, "%x", sha256.Sum256(data))) {
				t.Fatal("wallpaper leaked to the account directory", err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := OpenServer(filepath.Dir(s.path))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = reopened.Close() })
			c = newTestClient(t, reopened)
		}
		if event != "restart" {
			a = testLogin(t, c, "alice", install, "A")
			checkWallpaperHash(t, a.Snapshot, id, "")
			if err := c.PutWallpaper(ctx, old, data); !errors.Is(err, ErrSession) {
				t.Fatalf("%s: old token upload: %v", event, err)
			}
			s.mu.RLock()
			count := len(s.wallpapers)
			s.mu.RUnlock()
			if count != 0 {
				t.Fatalf("%s: retained revoked data", event)
			}
		}
		if got, err := c.Wallpaper(ctx, b.Token, id); got != nil || !errors.Is(err, ErrWallpaperUnavailable) {
			t.Fatalf("%s: read stale preview: %v", event, err)
		}
	}
}

func TestWallpaperCacheBoundsAndExpiry(t *testing.T) {
	now := time.Now()
	cache := make(wallpaperCache)
	for i := range maxWallpapers + 1 {
		k := sha256.Sum256([]byte(fmt.Sprint(i)))
		cache.put(k, cachedWallpaper{expires: now.Add(time.Duration(i) * time.Minute)})
	}
	if _, stale := cache[sha256.Sum256([]byte("0"))]; stale || len(cache) != maxWallpapers {
		t.Fatal("global cache did not evict the earliest expiry")
	}
	s, c, advance := setupViewDirectory(t)
	a := testLogin(t, c, "alice", NewSecret(), "A")
	ctx, id := t.Context(), a.Snapshot.DeviceID
	if err := c.PutWallpaper(ctx, a.Token, testWallpaper(t, 32, 24)); err != nil {
		t.Fatal(err)
	}
	advance(wallpaperTTL - time.Second)
	if _, err := c.Wallpaper(ctx, a.Token, id); err != nil {
		t.Fatal(err)
	}
	advance(time.Second)
	snap, err := c.Devices(ctx, a.Token)
	if err != nil {
		t.Fatal(err)
	}
	checkWallpaperHash(t, snap, id, "")
	if data, err := c.Wallpaper(ctx, a.Token, id); data != nil || !errors.Is(err, ErrWallpaperUnavailable) {
		t.Fatalf("expired preview: %v", err)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.wallpapers) != 0 {
		t.Fatal("expired preview not released")
	}
}

func TestWallpaperSnapshotCompatibility(t *testing.T) {
	var snap Snapshot
	if err := json.Unmarshal([]byte(`{"username":"alice","deviceId":"123456789","devices":[{"id":"123456789","name":"A","online":true}]}`), &snap); err != nil || !validSnapshot(snap) || snap.Wallpapers {
		t.Fatal("old account response should remain valid")
	}
	wire, _ := json.Marshal(snap)
	if bytes.Contains(wire, []byte("wallpaper")) {
		t.Fatal("empty optional fields must be omitted")
	}
	snap.Wallpapers = true
	for _, bad := range []string{strings.Repeat("F", 64), strings.Repeat("a", 63), strings.Repeat("z", 64), "https://example.invalid/"} {
		snap.Devices[0].WallpaperHash = bad
		if validSnapshot(snap) {
			t.Fatal("non-canonical wallpaper identifier accepted")
		}
	}
}

func wallpaperHTTP(s *Server, method, path, token string, data []byte) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, bytes.NewReader(data))
	r.Header.Set("Content-Type", wallpaperMedia)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func TestWallpaperAuthAndRiskPolicy(t *testing.T) {
	s, admin := newAdminActivityTestServer(t)
	if err := s.AddUser("alice", accountTestPassword); err != nil {
		t.Fatal(err)
	}
	if err := s.EnableGuestDesktop(); err != nil {
		t.Fatal(err)
	}
	ctx, c := t.Context(), newTestClient(t, s)
	guest, err := c.OpenGuestDesktopReceiver(ctx, newTestViewKey(t))
	if err != nil {
		t.Fatal(err)
	}
	a := testLogin(t, c, "alice", NewSecret(), "A")
	b := testLogin(t, c, "alice", NewSecret(), "B")
	data := testWallpaper(t, 32, 24)
	id := a.Snapshot.DeviceID
	path := deviceWallpaperPath(id)
	if err := c.PutWallpaper(ctx, a.Token, data); err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"", NewSecret(), admin, guest.Token} {
		moderationStatus(t, wallpaperHTTP(s, "GET", path, token, nil), 401)
		moderationStatus(t, wallpaperHTTP(s, "PUT", wallpaperPath, token, data), 401)
	}
	moderationStatus(t, wallpaperHTTP(s, "PUT", path, b.Token, data), 405)
	moderationStatus(t, wallpaperHTTP(s, "PUT", wallpaperPath+"?deviceId="+id, b.Token, data), 400)
	moderationStatus(t, wallpaperHTTP(s, "GET", path+"?token="+a.Token, "", nil), 400)
	w := wallpaperHTTP(s, "GET", path, b.Token, nil)
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), data) || w.Header().Get("Cache-Control") != "no-store" ||
		w.Header().Get("Content-Type") != wallpaperMedia || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("private JPEG response")
	}
	if activity := getAdminActivity(s, admin); activity.Code != 200 || bytes.Contains(activity.Body.Bytes(), []byte("wallpaper")) {
		t.Fatal("admin activity exposed wallpaper info")
	}
	moderationStatus(t, moderationRequest(s, "POST", adminRiskRulesPath, admin, `{"kind":"device","value":"`+id+`"}`), 201)
	if err := c.PutWallpaper(ctx, a.Token, data); !errors.Is(err, ErrPolicyBlocked) {
		t.Fatalf("blocked write: %v", err)
	}
	if _, err := c.Wallpaper(ctx, a.Token, id); !errors.Is(err, ErrPolicyBlocked) {
		t.Fatalf("blocked read: %v", err)
	}
	if got, err := c.Wallpaper(ctx, b.Token, id); got != nil || !errors.Is(err, ErrWallpaperUnavailable) {
		t.Fatalf("blocked target: %v", err)
	}
	snap, err := c.Devices(ctx, b.Token)
	if err != nil {
		t.Fatal(err)
	}
	checkWallpaperHash(t, snap, id, "")
}
