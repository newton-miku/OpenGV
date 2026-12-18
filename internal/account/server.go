package account

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"mime"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/time/rate"
)

// tokenHash is the SHA-256 hash of a bearer token. The server keeps only
// hashes; the cleartext token stays with the client.
type tokenHash [32]byte

// enrollment identifies one installation of one account. installation is the
// hex-encoded SHA-256 of the installation secret, which doubles as the device
// map key inside the persisted directory.
type enrollment struct {
	username     string
	installation string
}

// activeSession combines durable login metadata with process-local presence
// and receiving permission, which are never carried over a restart.
type activeSession struct {
	device       enrollment
	when         time.Time
	seen         time.Time
	riskPeer     netip.Addr
	riskSeen     time.Time
	expires      time.Time
	desktopMode  DesktopMode
	desktopUntil time.Time
	desktopIDKey string
	viewUntil    time.Time
	filesUntil   time.Time
	viewAttempts *rate.Limiter
	idAttempts   *rate.Limiter
	limiter      *rate.Limiter
	wallpaperPut *rate.Limiter
	wallpaperGet *rate.Limiter
	wallpaperRev uint64
}

// loginBucket rate-limits credential attempts per account and network peer.
type loginBucket struct {
	limiter *rate.Limiter
	token   string
	when    time.Time
	seen    time.Time
}

// Server is the OpenGV account directory and device registry.
type Server struct {
	path                      string
	data                      directory
	lock                      *os.File
	mu                        sync.RWMutex
	allowRegistration         bool          // POST /v1/register open to anonymous callers when true
	captchaConfig             CaptchaConfig // empty = captcha disabled for registration
	system                    systemSampler
	ops                       adminOps
	history                   atomic.Pointer[metricHistory]
	daily                     admissionDaily
	adminRotated              *adminPasswordRecord
	adminPasswordGate         sync.Mutex
	sessions                  map[tokenHash]activeSession
	byDevice                  map[enrollment]tokenHash
	wallpapers                wallpaperCache
	wallpaperTimer            *time.Timer
	wallpaperUploads          chan struct{}
	wallpaperDownloads        chan struct{}
	loginLimits               map[string]loginBucket
	registerPeers             map[string]loginBucket // POST /v1/register per client IP
	reset                     passwordReset          // e-mailed codes for forgotten passwords
	viewInvites               map[string]*viewExchange
	invitations               map[uint64]any
	notices                   *announcementStore
	risk                      riskRuleStore
	trustRiskLoopbackProxy    atomic.Bool
	runtime                   runtimeConfigStore
	relayBandwidth            RelayBandwidth // immutable, set at process startup
	turnSecret                []byte
	hasRelayStats             bool // set once before serving
	adminUser                 string
	adminPassword             []byte
	adminSessions             map[adminSessionKey]adminSession
	adminSessionsTTL          time.Duration
	guests                    *guestReceiverRegistry
	guestDeviceBindings       *GuestDeviceBinding
	deviceIDRandom            io.Reader // used only for public nine-digit addresses
	trustProfileLoopbackProxy atomic.Bool
	guestProfileServerKey     *ViewKey   // process-local; lazily created for explicitly shared guest inventory
	webID                     webIDQueue // process-local browser device-ID requests
	now                       func() time.Time
	mux                       *http.ServeMux
}

// OpenServer opens or creates the account directory at path. A second open on
// the same directory fails while the first server is running.
func OpenServer(path string) (*Server, error) {
	return OpenServerWithRelayBandwidth(path, RelayBandwidth{})
}

// OpenServerWithRelayBandwidth also configures the receiver grant metadata.
// The TURN server enforces its own matching max-bps setting independently.
func OpenServerWithRelayBandwidth(path string, limit RelayBandwidth) (*Server, error) {
	directoryPath, lock, data, err := openDirectory(path)
	if err != nil {
		return nil, err
	}
	runtime, err := openRuntimeConfig(filepath.Join(path, "client-config.json"))
	if err != nil {
		lock.Close()
		return nil, err
	}
	bindings, err := loadGuestDeviceBindings(filepath.Join(path, deviceBindingsFile))
	if err != nil {
		lock.Close()
		return nil, err
	}
	s := &Server{
		path:                directoryPath,
		data:                data,
		lock:                lock,
		sessions:            make(map[tokenHash]activeSession),
		byDevice:            make(map[enrollment]tokenHash),
		wallpapers:          make(wallpaperCache),
		wallpaperUploads:    make(chan struct{}, 4),
		wallpaperDownloads:  make(chan struct{}, 64),
		loginLimits:         make(map[string]loginBucket),
		viewInvites:         make(map[string]*viewExchange),
		invitations:         make(map[uint64]any),
		runtime:             runtime,
		relayBandwidth:      limit,
		adminSessions:       make(map[adminSessionKey]adminSession),
		adminSessionsTTL:    time.Hour,
		guestDeviceBindings: bindings,
		deviceIDRandom:      rand.Reader,
		now:                 time.Now,
		mux:                 http.NewServeMux(),
	}
	s.mux.HandleFunc("POST /v1/register", s.handleRegister)
	s.mux.HandleFunc("GET /v1/register/meta", s.handleRegisterMeta)
	s.mux.HandleFunc("POST /v1/password/forgot", s.handlePasswordForgot)
	s.mux.HandleFunc("POST /v1/password/reset", s.handlePasswordReset)
	s.mux.HandleFunc("POST /v1/login", s.handleLogin)
	s.mux.HandleFunc("GET /v1/devices", s.handleDevices)
	s.mux.HandleFunc("PUT "+deviceProfilePath, s.handleDeviceProfile)
	s.mux.HandleFunc("PUT "+wallpaperPath, s.handlePutWallpaper)
	s.mux.HandleFunc("GET "+deviceWallpaperPath("{id}"), s.handleGetWallpaper)
	s.mux.HandleFunc("POST "+guestProfileKeyPath, s.handleGuestProfileKey)
	s.mux.HandleFunc("DELETE /v1/devices/{id}", s.handleRemoveDevice)
	s.mux.HandleFunc("POST /v1/logout", s.handleLogout)
	s.mux.HandleFunc("GET /v1/client-config", s.getClientConfig)
	// Only served after startup has loaded the directory and configuration.
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	s.mux.HandleFunc("POST /v1/ice/credentials", s.issueICECredentials)
	s.mux.HandleFunc("POST /v1/admin/login", s.adminLogin)
	s.mux.HandleFunc("POST /v1/admin/logout", s.adminLogout)
	s.mux.HandleFunc("GET /v1/admin/config", s.adminGetConfig)
	adminWrites := http.NewCrossOriginProtection()
	if err := s.registerRiskRules(filepath.Dir(directoryPath), adminWrites); err != nil {
		lock.Close()
		return nil, err
	}
	if err := s.registerAnnouncements(filepath.Dir(directoryPath), adminWrites); err != nil {
		lock.Close()
		return nil, err
	}
	s.mux.Handle("PUT /v1/admin/config", adminWrites.Handler(http.HandlerFunc(s.adminPutConfig)))
	s.mux.Handle("GET /v1/admin/accounts", s.withAdminAuth(http.HandlerFunc(s.adminGetAccounts)))
	s.mux.Handle("POST /v1/admin/accounts", s.withAdminAuth(adminWrites.Handler(http.HandlerFunc(s.adminCreateAccount))))
	s.mux.HandleFunc("GET /v1/admin/activity", s.adminActivity)
	s.mux.Handle("GET /v1/admin/device-profiles/{kind}/{id}", s.withAdminAuth(http.HandlerFunc(s.adminDeviceProfile)))
	s.mux.Handle("GET /v1/admin/system", s.withAdminAuth(http.HandlerFunc(s.adminSystem)))
	s.mux.Handle("GET /v1/admin/health", s.withAdminAuth(http.HandlerFunc(s.adminHealth)))
	s.mux.Handle("GET /v1/admin/history", s.withAdminAuth(http.HandlerFunc(s.adminHistory)))
	s.mux.Handle("GET /v1/admin/audit", s.withAdminAuth(http.HandlerFunc(s.adminAudit)))
	s.mux.Handle("POST /v1/admin/password", adminWrites.Handler(http.HandlerFunc(s.adminChangePassword)))
	s.registerAdminWeb()
	s.registerViewRoutes()
	s.registerWebIDRoutes()
	started := s.now()
	s.restoreLogins(started)
	s.ops.start(started)
	s.daily.start(started)
	return s, nil
}

// Close releases the directory lock. The server must not be used afterwards.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.wallpaperTimer != nil {
		s.wallpaperTimer.Stop()
		s.wallpaperTimer = nil
	}
	s.wallpapers = nil
	s.mu.Unlock()
	if s.lock != nil {
		return s.lock.Close()
	}
	return nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.serveObserved(w, r, http.HandlerFunc(s.serveAccountHTTP))
}

func (s *Server) serveAccountHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	// Reject path traversal and ambiguous query forms before the mux would
	// silently redirect them.
	if strings.Contains(r.URL.Path, "..") || r.URL.ForceQuery {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	s.mux.ServeHTTP(w, r)
}

var (
	errInvalidAccount = errors.New("用户名或密码不符合要求")
	errAccountLimit   = errors.New("账户数量已达上限")
)

// AddUser registers a new account. The directory row is written before the
// in-memory state is updated.
func (s *Server) AddUser(username, password string) error {
	u, ok := normalizeUsername(username)
	if !ok || !validAccountPassword(password) {
		return errInvalidAccount
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return os.ErrClosed
	}
	if _, exists := s.data.Users[u]; exists {
		return ErrUserExists
	}
	if len(s.data.Users) >= maxAccounts {
		return errAccountLimit
	}
	next := s.data.withUser(u, newStoredUser(password))
	if err := s.save(next); err != nil {
		return err
	}
	s.data = next
	return nil
}

// save persists the directory. The caller holds s.mu; commit happens only
// after save reports success.
func (s *Server) save(d directory) error {
	if err := writeDirectory(s.path, d); err != nil {
		return err
	}
	// The directory file is the source of truth: publish it in memory only
	// after the write succeeded so a failed save never half-applies.
	s.data = d
	return nil
}

// bearer extracts a device session token from the Authorization header.
func bearer(r *http.Request) (tokenHash, bool) {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return tokenHash{}, false
	}
	token, ok := strings.CutPrefix(values[0], "Bearer ")
	if !ok || !ValidSecret(token) {
		return tokenHash{}, false
	}
	return sha256.Sum256([]byte(token)), true
}

// authorize resolves a live device session. The caller holds s.mu; expired
// sessions are dropped here.
func (s *Server) authorize(r *http.Request, now time.Time) (tokenHash, activeSession, bool) {
	key, ok := bearer(r)
	if !ok {
		return key, activeSession{}, false
	}
	a, live := s.sessions[key]
	if !live || !now.Before(a.expires) {
		if live {
			delete(s.sessions, key)
			delete(s.wallpapers, key)
		}
		return key, activeSession{}, false
	}
	return key, a, true
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	// Browsers announce cross-site calls with Origin; the native client never
	// sends one, so any Origin marks a forged request.
	if r.Header.Get("Origin") != "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || media != "application/json" {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	var req LoginRequest
	if !readAccountJSON(w, r, &req, maxRequest) {
		return
	}
	username, okUser := normalizeUsername(req.Username)
	name, okName := normalizeDeviceName(req.DeviceName)
	if !okUser || !okName || !validPassword(req.Password) || !ValidSecret(req.Installation) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	peer := loginPeer(r.RemoteAddr)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	stored, known := s.data.Users[username]
	if !known || subtle.ConstantTimeCompare(passwordKey(req.Password, stored.Salt), stored.Hash) != 1 {
		// Consume a throttle slot only on failure so correct logins are
		// never locked out by an attacker's attempts.
		if !s.allowLogin(peer, username, now) {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	digest := sha256.Sum256([]byte(req.Installation))
	installKey := hex.EncodeToString(digest[:])
	en := enrollment{username, installKey}
	subject := riskSubject{account: username, device: stored.Devices[installKey].ID, peer: s.riskPeerIP(r)}
	if s.risk.denied(now, subject, true) {
		writeRiskBlocked(w)
		return
	}
	u := stored
	u.Devices = maps.Clone(stored.Devices)
	if u.Devices == nil {
		u.Devices = make(map[string]storedDevice)
	}
	device, enrolled := u.Devices[installKey]
	var victim enrollment
	if enrolled {
		device.Name = name
		device.LastLogin = now.Unix()
	} else {
		if len(u.Devices) >= MaxDevices {
			found := false
			victim, found = s.selectEviction(u.Devices, username, now)
			if !found {
				w.WriteHeader(http.StatusConflict)
				return
			}
			delete(u.Devices, victim.installation)
		}
		id, err := s.newAccountDeviceIDLocked()
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		device = storedDevice{ID: id, Name: name, LastLogin: now.Unix()}
	}
	token := NewSecret()
	key := sha256.Sum256([]byte(token))
	expires := now.UTC().Add(tokenLifetime)
	device.Login = &storedLogin{TokenHash: hex.EncodeToString(key[:]), ExpiresAt: expires}
	u.Devices[installKey] = device
	if err := s.save(s.data.withUser(username, u)); err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if victim.installation != "" {
		s.dropDeviceLoginLocked(victim)
	}
	s.dropDeviceLoginLocked(en)
	s.byDevice[en] = key
	s.sessions[key] = activeSession{device: en, when: now, seen: now, expires: expires}
	writeJSON(w, LoginResult{Token: token, ExpiresAt: expires, Snapshot: s.snapshot(username, device.ID, now)})
}

// selectEviction finds the reclaimable enrollment: no live session, oldest
// LastLogin, ties broken by the smaller device ID. Read-only; the caller
// commits the removal after a successful save.
func (s *Server) selectEviction(devices map[string]storedDevice, username string, now time.Time) (enrollment, bool) {
	var victim enrollment
	var victimDevice storedDevice
	found := false
	for installKey, dev := range devices {
		if s.enrollmentLive(enrollment{username, installKey}, now) {
			continue
		}
		// Oldest LastLogin wins; ties go to the smaller device ID so the
		// choice is deterministic across map iteration order.
		if !found || dev.LastLogin < victimDevice.LastLogin ||
			(dev.LastLogin == victimDevice.LastLogin && dev.ID < victimDevice.ID) {
			victim, victimDevice, found = enrollment{username, installKey}, dev, true
		}
	}
	return victim, found
}

func (s *Server) enrollmentLive(en enrollment, now time.Time) bool {
	key, ok := s.byDevice[en]
	if !ok {
		return false
	}
	a, live := s.sessions[key]
	return live && now.Before(a.expires)
}

// snapshot lists the account's devices that currently hold a live session.
// The caller holds s.mu.
func (s *Server) snapshot(username, selfID string, now time.Time) Snapshot {
	u := s.data.Users[username]
	out := make([]Device, 0, 8)
	for en, key := range s.byDevice {
		if en.username != username {
			continue
		}
		a, live := s.sessions[key]
		if !live || !now.Before(a.expires) {
			continue
		}
		d, known := u.Devices[en.installation]
		if !known {
			continue
		}
		out = append(out, Device{
			ID:             d.ID,
			Name:           d.Name,
			Online:         now.Sub(a.seen) < onlineFor,
			ViewAvailable:  now.Before(a.viewUntil),
			FilesAvailable: now.Before(a.filesUntil),
			WallpaperHash:  s.wallpaperLocked(now, key, a).hash,
		})
	}
	slices.SortFunc(out, func(a, b Device) int { return strings.Compare(a.ID, b.ID) })
	return Snapshot{Username: username, DeviceID: selfID, Devices: out, Wallpapers: true}
}

func (s *Server) handleDevices(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	now := s.now()
	key, a, ok := s.authorize(r, now)
	if !ok {
		s.mu.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	u := s.data.Users[a.device.username]
	d, known := u.Devices[a.device.installation]
	if !known {
		s.mu.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if s.guardRequestLocked(r, now, key, a) {
		s.mu.Unlock()
		writeRiskBlocked(w)
		return
	}
	// HEAD and ambiguous queries must not become IP observations.
	if r.Method == http.MethodGet && r.URL.RawQuery == "" {
		a.seen, a.riskSeen, a.riskPeer = now, now, s.riskPeerIP(r)
		s.sessions[key] = a
	}
	// Inventory is diagnostic: an unchanged/unknown IP is a no-op. If its
	// write fails, preserve the heartbeat and retry on a later real poll.
	if r.Method == http.MethodGet && r.URL.RawQuery == "" {
		if ip := s.profilePeerIP(r); ip != "" && inventoryValue(d.Inventory).LastActiveIP != ip {
			_ = s.updateAccountInventoryLocked(a.device, func(v deviceInventory) (deviceInventory, error) {
				v.LastActiveIP = ip
				return v, nil
			})
		}
	}
	out := s.snapshot(a.device.username, d.ID, now)
	s.mu.Unlock()
	writeJSON(w, out)
}

// handleRemoveDevice remotely signs out another device of the same account.
// The enrollment row itself is kept so the device can sign back in with the
// same stable ID.
func (s *Server) handleRemoveDevice(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.Lock()
	now := s.now()
	_, a, ok := s.authorize(r, now)
	if !ok {
		s.mu.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	u := s.data.Users[a.device.username]
	target := ""
	for installKey, d := range u.Devices {
		if d.ID == id {
			target = installKey
			break
		}
	}
	if target == "" || target == a.device.installation {
		s.mu.Unlock()
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if err := s.revokeDeviceLoginLocked(enrollment{a.device.username, target}); err != nil {
		s.mu.Unlock()
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	now := s.now()
	_, a, ok := s.authorize(r, now)
	if !ok {
		s.mu.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if err := s.revokeDeviceLoginLocked(a.device); err != nil {
		s.mu.Unlock()
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

// adminLogin preserves the JSON bearer contract for non-browser API clients.
// The browser uses the form endpoint, which never returns a token in a body.
func (s *Server) adminLogin(w http.ResponseWriter, r *http.Request) {
	var req AdminLoginRequest
	if !readAccountJSON(w, r, &req, maxRequest) {
		return
	}
	result, status := s.startAdminSession(r, req.Username, req.Password, false)
	if status != http.StatusOK {
		w.WriteHeader(status)
		return
	}
	writeJSON(w, result)
}

func (s *Server) adminLogout(w http.ResponseWriter, r *http.Request) {
	key, ok := adminBearerToken(r.Header.Values("Authorization"))
	if !ok || !s.checkAdminSession(key, false, true) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	w.WriteHeader(http.StatusOK)
}
