package account

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	defaultTURNCredentialTTL = 300
	minTURNCredentialTTL     = 60
	maxTURNCredentialTTL     = 3600
	maxRuntimeConfigSize     = 16 << 10
)

var ErrTURNDisabled = errors.New("TURN 中继已由管理后台停用")

// RuntimeICEConfig is public connection discovery, never a long-lived secret.
// TURN can be disabled without losing its address in the administrator form.
type RuntimeICEConfig struct {
	STUN                 string   `json:"stun"` // Primary, kept for older clients.
	STUNURLs             []string `json:"stunUrls,omitempty"`
	TURN                 string   `json:"turn"`
	TURNEnabled          bool     `json:"turnEnabled"`
	RelayOnly            bool     `json:"relayOnly"`
	CredentialTTLSeconds int      `json:"credentialTTLSeconds"`
}

type ClientConfig struct {
	Revision  uint64           `json:"revision"`
	UpdatedAt time.Time        `json:"updatedAt"`
	ICE       RuntimeICEConfig `json:"ice"`
}

type ClientConfigUpdate struct {
	Revision uint64           `json:"revision"`
	ICE      RuntimeICEConfig `json:"ice"`
}

// adminConfigUpdate accepts both administrator forms: the wrapped
// {"revision","ice"} publication used by scripts and the deploy tooling, and
// the flat form posted by the browser form, where every field is optional and
// an omitted field keeps its published value.
type adminConfigUpdate struct {
	Revision             *uint64           `json:"revision"`
	ICE                  *RuntimeICEConfig `json:"ice"`
	STUN                 *string           `json:"stun"`
	STUNURLs             *[]string         `json:"stunUrls"`
	TURN                 *string           `json:"turn"`
	TURNEnabled          *bool             `json:"turnEnabled"`
	RelayOnly            *bool             `json:"relayOnly"`
	CredentialTTLSeconds *int              `json:"credentialTTLSeconds"`
}

// iceConfig applies the flat form on top of the published block. It never
// drops TURN fields the caller did not mention.
func (u adminConfigUpdate) iceConfig(base RuntimeICEConfig) RuntimeICEConfig {
	out := base
	if u.STUN != nil {
		out.STUN = *u.STUN
	}
	if u.STUNURLs != nil {
		out.STUNURLs = append([]string(nil), (*u.STUNURLs)...)
	}
	if u.TURN != nil {
		out.TURN = *u.TURN
	}
	if u.TURNEnabled != nil {
		out.TURNEnabled = *u.TURNEnabled
	}
	if u.RelayOnly != nil {
		out.RelayOnly = *u.RelayOnly
	}
	if u.CredentialTTLSeconds != nil {
		out.CredentialTTLSeconds = *u.CredentialTTLSeconds
	}
	if out.CredentialTTLSeconds == 0 {
		out.CredentialTTLSeconds = defaultTURNCredentialTTL
	}
	return out
}

type ICECredentials struct {
	Revision   uint64    `json:"revision"`
	TURN       string    `json:"turn"`
	Username   string    `json:"username"`
	Credential string    `json:"credential"`
	ExpiresAt  time.Time `json:"expiresAt"`
}

type adminConfigResponse struct {
	ClientConfig
	TURNCredentials bool `json:"turnCredentials"`
}

type runtimeConfigStore struct {
	path   string
	config ClientConfig
}

func defaultClientConfig() ClientConfig {
	return ClientConfig{ICE: RuntimeICEConfig{CredentialTTLSeconds: defaultTURNCredentialTTL}}
}

func validRuntimeAddress(raw string) bool {
	if raw == "" {
		return true
	}
	if len(raw) > 320 || strings.TrimSpace(raw) != raw || strings.ContainsAny(raw, "\x00\r\n\t []") {
		return false
	}
	host, port, err := net.SplitHostPort(raw)
	if err != nil || host == "" || len(host) > 253 {
		return false
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 || strconv.Itoa(int(n)) != port {
		return false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Zone() == ""
	}
	if strings.Contains(host, ":") {
		return false
	}
	for _, label := range strings.Split(strings.TrimSuffix(host, "."), ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := range len(label) {
			b := label[i]
			if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '-') {
				return false
			}
		}
	}
	return true
}

// ValidSTUNURLs checks administrator-published discovery URLs. No userinfo,
// query, fragment or relay credentials are accepted in this public list.
func ValidSTUNURLs(urls []string) bool {
	if len(urls) > 8 {
		return false
	}
	for _, u := range urls {
		addr, ok := strings.CutPrefix(u, "stun:")
		if !ok || addr == "" || !validRuntimeAddress(addr) {
			return false
		}
	}
	return true
}

func validRuntimeICE(c RuntimeICEConfig) bool {
	if !ValidSTUNURLs(c.STUNURLs) || !validRuntimeAddress(c.STUN) || !validRuntimeAddress(c.TURN) ||
		c.CredentialTTLSeconds < minTURNCredentialTTL || c.CredentialTTLSeconds > maxTURNCredentialTTL {
		return false
	}
	return !c.RelayOnly || c.TURNEnabled && c.TURN != ""
}

func validClientConfig(c ClientConfig) bool {
	if !validRuntimeICE(c.ICE) {
		return false
	}
	if c.Revision == 0 {
		return c.UpdatedAt.IsZero()
	}
	return !c.UpdatedAt.IsZero()
}

func openRuntimeConfig(path string) (runtimeConfigStore, error) {
	store := runtimeConfigStore{path: path, config: defaultClientConfig()}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return store, err
	}
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, maxRuntimeConfigSize+1))
	d.DisallowUnknownFields()
	var cfg ClientConfig
	if err := d.Decode(&cfg); err != nil || d.Decode(new(any)) != io.EOF || !validClientConfig(cfg) {
		return store, errors.New("invalid client runtime configuration; original file was not modified")
	}
	store.config = cfg
	return store, nil
}

func saveRuntimeConfig(path string, cfg ClientConfig) error {
	body, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	if len(body) > maxRuntimeConfigSize {
		return errors.New("client runtime configuration size limit reached")
	}
	return writePrivateFile(path, body, ".client-config-*.tmp")
}

// ConfigureAdmin explicitly enables the separate administrator. Before the
// first rotation the bootstrap password applies; afterwards the private
// record in the account directory is authoritative. Call before serving HTTP.
func (s *Server) ConfigureAdmin(username, password string, turnSecret []byte) error {
	u, ok := normalizeUsername(username)
	if !ok || u != strings.TrimSpace(username) || !validPassword(password) || len(turnSecret) < 32 || len(turnSecret) > 512 {
		return errors.New("管理用户、12–128 字节密码或 32–512 字节 TURN 密钥无效")
	}
	s.adminPasswordGate.Lock()
	defer s.adminPasswordGate.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return os.ErrClosed
	}
	if err := s.configureAdminPasswordLocked(u, password); err != nil {
		return err
	}
	clear(s.turnSecret)
	s.turnSecret = append([]byte(nil), turnSecret...)
	return nil
}

func (s *Server) adminAuthorized(r *http.Request) bool {
	user, password, ok := r.BasicAuth()
	if !ok {
		return false
	}
	proof, status := s.prepareAdminLogin(r, user, password)
	if status != http.StatusOK {
		return false
	}
	defer clear(proof.key)
	s.mu.RLock()
	defer s.mu.RUnlock()
	return proof.matchesLocked(s)
}

func (s *Server) getClientConfig(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	s.mu.Lock()
	cfg := s.runtime.config
	s.mu.Unlock()
	writeJSON(w, cfg)
}

func (s *Server) adminGetConfig(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	s.mu.Lock()
	out := adminConfigResponse{ClientConfig: s.runtime.config, TURNCredentials: len(s.turnSecret) >= 32}
	s.mu.Unlock()
	writeJSON(w, out)
}

func (s *Server) adminPutConfig(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var update adminConfigUpdate
	if !readAccountJSON(w, r, &update, maxRequest) {
		return
	}
	s.mu.Lock()
	current := s.runtime.config
	s.mu.Unlock()
	// The wrapped form replaces the whole ICE block and uses revision as a
	// compare-and-set guard. The flat form patches the published block and
	// keeps the current revision, so a partial form cannot roll policy back.
	ice := RuntimeICEConfig{}
	revision := current.Revision
	if update.ICE != nil {
		ice = *update.ICE
		if update.Revision != nil {
			revision = *update.Revision
		}
	} else {
		ice = update.iceConfig(current.ICE)
	}
	if !validRuntimeICE(ice) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	if s.runtime.config.Revision != revision || revision == ^uint64(0) {
		s.mu.Unlock()
		w.WriteHeader(http.StatusConflict)
		return
	}
	next := ClientConfig{Revision: revision + 1, UpdatedAt: s.now().UTC(), ICE: ice}
	// A server without a runtime path (embedded test fixture) keeps the
	// publication in memory only.
	if s.runtime.path != "" {
		if err := saveRuntimeConfig(s.runtime.path, next); err != nil {
			s.mu.Unlock()
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
	}
	s.runtime.config = next
	out := adminConfigResponse{ClientConfig: next, TURNCredentials: len(s.turnSecret) >= 32}
	s.mu.Unlock()
	writeJSON(w, out)
}

func (s *Server) issueICECredentials(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	now := s.now()
	key, session, ok := s.authorize(r, now)
	if !ok {
		s.mu.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if s.guardRequestLocked(r, now, key, session) {
		s.mu.Unlock()
		writeRiskBlocked(w)
		return
	}
	cfg := s.runtime.config
	if !cfg.ICE.TURNEnabled || cfg.ICE.TURN == "" {
		s.mu.Unlock()
		w.WriteHeader(http.StatusConflict)
		return
	}
	if cfg.Revision == 0 || len(s.turnSecret) < 32 {
		s.mu.Unlock()
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	u := s.data.Users[session.device.username]
	deviceID := u.Devices[session.device.installation].ID
	if !validDeviceID(deviceID) {
		s.mu.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	session.seen = now
	s.sessions[key] = session
	// TURN REST authentication: timestamp identifies expiry; account, device
	// and login-session labels make each issued credential independently scoped.
	expires := now.Add(time.Duration(cfg.ICE.CredentialTTLSeconds) * time.Second)
	username := fmt.Sprintf("%d:%s:%s:%s", expires.Unix(), session.device.username, deviceID, hex.EncodeToString(key[:6]))
	secret := append([]byte(nil), s.turnSecret...)
	s.mu.Unlock()
	mac := hmac.New(sha1.New, secret)
	_, _ = mac.Write([]byte(username))
	credential := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	clear(secret)
	writeJSON(w, ICECredentials{Revision: cfg.Revision, TURN: cfg.ICE.TURN, Username: username, Credential: credential, ExpiresAt: expires})
}

// TURNEnabled gates new embedded allocations without invalidating active calls.
func (s *Server) TURNEnabled() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ice := s.runtime.config.ICE
	return ice.TURNEnabled && ice.TURN != ""
}

// HandleRelayStats registers a separate authenticated resource before serving.
// Strict v1 clients continue to receive the original system and config shapes.
func (s *Server) HandleRelayStats(h http.Handler) {
	s.hasRelayStats = true
	s.mux.Handle("GET /v1/admin/relay", s.withAdminAuth(h))
}
