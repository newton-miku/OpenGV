package account

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"opengv/internal/systemproxy"
)

var ErrService = errors.New("账户服务暂不可用")

type Client struct {
	origin string
	http   *http.Client
	watch  atomic.Pointer[loginWatch]
}

type loginWatch struct {
	key     tokenHash
	recheck chan struct{}
}

// WatchLoginRejections wakes this client's current directory poller when a
// background request for that login returns 401. This is only a hint: a
// receiver lease may have ended without revoking the account. The poller
// must verify with Devices before discarding the login.
func (c *Client) WatchLoginRejections(ctx context.Context, token string) <-chan struct{} {
	w := &loginWatch{key: sha256.Sum256([]byte(token)), recheck: make(chan struct{}, 1)}
	c.watch.Store(w)
	context.AfterFunc(ctx, func() { c.watch.CompareAndSwap(w, nil) })
	return w.recheck
}

// NewClient accepts an origin only. The cleartext exception requires an
// explicit developer flag and a literal loopback IP, never an arbitrary name.
func NewClient(raw string, devHTTP bool) (*Client, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawPath != "" || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("账户服务地址必须是 HTTPS 源地址")
	}
	ip, _ := netip.ParseAddr(u.Hostname())
	if u.Scheme != "https" && !(u.Scheme == "http" && devHTTP && ip.IsLoopback()) {
		return nil, errors.New("账户服务要求 HTTPS；开发 HTTP 仅用于本机回环")
	}
	return &Client{origin: u.Scheme + "://" + u.Host, http: &http.Client{
		Transport:     systemproxy.Transport(),
		Timeout:       8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (c *Client) Login(ctx context.Context, req LoginRequest) (LoginResult, error) {
	var result LoginResult
	u, ok := normalizeUsername(req.Username)
	if !ok || !validPassword(req.Password) {
		return result, ErrCredentials
	}
	name, ok := normalizeDeviceName(req.DeviceName)
	if !ok || !ValidSecret(req.Installation) {
		return result, errors.New("本机设备信息无效")
	}
	req.Username, req.DeviceName = u, name
	if err := c.call(ctx, http.MethodPost, "/v1/login", "", req, &result); err != nil {
		return LoginResult{}, err
	}
	if !ValidSecret(result.Token) || result.ExpiresAt.IsZero() || result.Snapshot.Username != u || !validSnapshot(result.Snapshot) {
		return LoginResult{}, ErrService
	}
	return result, nil
}

func (c *Client) Devices(ctx context.Context, token string) (Snapshot, error) {
	var out Snapshot
	if err := c.call(ctx, http.MethodGet, "/v1/devices", token, nil, &out); err != nil {
		return Snapshot{}, err
	}
	if !validSnapshot(out) {
		return Snapshot{}, ErrService
	}
	return out, nil
}

func (c *Client) RemoveDevice(ctx context.Context, token, id string) error {
	if !validDeviceID(id) {
		return ErrDevice
	}
	return c.call(ctx, http.MethodDelete, "/v1/devices/"+id, token, nil, nil)
}

func (c *Client) Logout(ctx context.Context, token string) error {
	return c.call(ctx, http.MethodPost, "/v1/logout", token, nil, nil)
}

// Register creates a new account when the server has enabled self-registration
// (POST /v1/register). captchaToken is the CaptchaVerifyParam value from the
// Aliyun ESA widget; pass an empty string when captcha is not required.
func (c *Client) Register(ctx context.Context, username, password, captchaToken string) error {
	u, ok := normalizeUsername(username)
	if !ok || !validRegistrationEmail(u) {
		return ErrRegistrationEmail
	}
	if !validAccountPassword(password) {
		return ErrRegistrationPassword
	}
	return c.call(ctx, http.MethodPost, registerPath, "", RegisterRequest{Username: u, Password: password, CaptchaToken: captchaToken}, nil)
}

const registerPath = "/v1/register"

// Registration outcomes shown to the user verbatim.
var (
	ErrRegistrationEmail    = errors.New("请填写常见邮箱（QQ、163、Gmail、Outlook 等）作为账号")
	ErrRegistrationPassword = errors.New("密码需 12–128 位，只能使用英文字母、数字和英文符号，不能包含空格")
	ErrRegistrationInput    = errors.New("请使用常见邮箱作为账号；密码需 12–128 位英文字母、数字或符号")
	ErrRegistrationClosed   = errors.New("此服务器暂未开放自助注册，请联系管理员开通账户")
	ErrRegistrationTaken    = errors.New("该邮箱已注册，请直接登录；若仍无法注册请联系管理员")
)

// RegisterMetaResponse is returned by GET /v1/register/meta.
type RegisterMetaResponse struct {
	Open           bool    `json:"open"`
	CaptchaSceneID *string `json:"captchaSceneId"` // nil when captcha is not required
	PasswordReset  bool    `json:"passwordReset"`  // e-mailed reset codes available
}

// RegisterMeta fetches registration availability and captcha requirements from
// the account server without making any changes.
func (c *Client) RegisterMeta(ctx context.Context) (RegisterMetaResponse, error) {
	var meta RegisterMetaResponse
	err := c.call(ctx, http.MethodGet, "/v1/register/meta", "", nil, &meta)
	return meta, err
}

func validSnapshot(s Snapshot) bool {
	u, ok := normalizeUsername(s.Username)
	if !ok || u != s.Username || !validDeviceID(s.DeviceID) || len(s.Devices) > MaxDevices {
		return false
	}
	seen := make(map[string]struct{}, len(s.Devices))
	for _, d := range s.Devices {
		name, ok := normalizeDeviceName(d.Name)
		if !ok || name != d.Name || !validDeviceID(d.ID) {
			return false
		}
		if d.WallpaperHash != "" && !validWallpaperHash(d.WallpaperHash) {
			return false
		}
		if d.Profile != nil && (s.ProfileSharing == nil || d.ID == s.DeviceID || d.SharedProfile() == nil) {
			return false
		}
		if _, dup := seen[d.ID]; dup {
			return false
		}
		seen[d.ID] = struct{}{}
	}
	_, ok = seen[s.DeviceID]
	return ok
}

// publicPath lists the routes a client may call without a session token.
func publicPath(path string) bool {
	switch path {
	case "/v1/login", "/v1/client-config", "/v1/register", "/v1/register/meta", forgotPath, resetPath,
		webIDPrefix + "request", webIDPrefix + "status", webIDPrefix + "cancel":
		return true
	}
	return false
}

func (c *Client) call(ctx context.Context, method, path, token string, input, output any) error {
	return c.callBounded(ctx, method, path, token, input, output, maxResponse)
}

func (c *Client) callBounded(ctx context.Context, method, path, token string, input, output any, limit int64) error {
	return c.callWith(ctx, method, path, token, input, output, limit, c.http.Do)
}

type sendRequest func(*http.Request) (*http.Response, error)

func (c *Client) callWith(ctx context.Context, method, path, token string, input, output any, limit int64, send sendRequest) error {
	var body io.Reader
	if input != nil {
		b, err := json.Marshal(input)
		if err != nil {
			return ErrService
		}
		body = bytes.NewReader(b)
	}
	publicGuestRegistration := method == http.MethodPost && (path == guestReceiverPath || path == guestIdentityPath) && token == ""
	if !publicPath(path) && !publicGuestRegistration && !ValidSecret(token) {
		return ErrSession
	}
	r, err := http.NewRequestWithContext(ctx, method, c.origin+path, body)
	if err != nil {
		return ErrService
	}
	r.Header.Set("Accept", "application/json")
	if input != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := send(r)
	if err != nil {
		// Preserve the caller's cancellation without exposing transport details.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return ErrService
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusForbidden && res.Header.Get(riskPolicyHeader) == "blocked" {
		return ErrPolicyBlocked
	}
	if (path == deviceProfilePath || path == guestProfileKeyPath || path == profileSharingPath) && (res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusMethodNotAllowed) {
		return ErrProfileUnavailable
	}
	if path == profileSharingPath && res.StatusCode == http.StatusConflict {
		return ErrProfileChanged
	}
	if path == registerPath {
		switch res.StatusCode {
		case http.StatusCreated:
			return nil
		case http.StatusNotFound, http.StatusMethodNotAllowed:
			return ErrRegistrationClosed
		case http.StatusConflict:
			return ErrRegistrationTaken
		case http.StatusUnprocessableEntity:
			return ErrRegistrationInput
		}
	}
	if path == forgotPath || path == resetPath {
		switch res.StatusCode {
		case http.StatusAccepted, http.StatusNoContent:
			return nil
		case http.StatusNotFound, http.StatusMethodNotAllowed:
			return ErrPasswordResetUnavailable
		case http.StatusBadRequest:
			return ErrResetCode
		case http.StatusUnprocessableEntity:
			if path == forgotPath {
				return ErrRegistrationEmail
			}
			return ErrRegistrationPassword
		}
	}
	switch res.StatusCode {
	case http.StatusUnauthorized:
		if path == "/v1/login" {
			return ErrCredentials
		}
		if w := c.watch.Load(); w != nil && path != "/v1/devices" && w.key == sha256.Sum256([]byte(token)) {
			select {
			case w.recheck <- struct{}{}:
			default: // recheck already pending; never block signaling
			}
		}
		return ErrSession
	case http.StatusTooManyRequests:
		return ErrBusy
	case http.StatusNotFound:
		if strings.HasPrefix(path, filePrefix) {
			return ErrFileUnavailable
		}
		if strings.HasPrefix(path, desktopPrefix) || strings.HasPrefix(path, webIDPrefix) {
			return ErrDesktopUnavailable
		}
		if strings.HasPrefix(path, viewPrefix) {
			return ErrViewUnavailable
		}
		if method == http.MethodDelete {
			return ErrDevice
		}
	case http.StatusConflict:
		if strings.HasPrefix(path, filePrefix) {
			return ErrFileConflict
		}
		if path == "/v1/ice/credentials" {
			return ErrTURNDisabled
		}
		if strings.HasPrefix(path, desktopPrefix) || strings.HasPrefix(path, webIDPrefix) {
			return ErrDesktopConflict
		}
		if strings.HasPrefix(path, viewPrefix) {
			return ErrViewConflict
		}
		if path == "/v1/login" {
			return ErrDeviceLimit
		}
	}
	if output == nil && res.StatusCode == http.StatusNoContent {
		return nil
	}
	accepted := res.StatusCode == http.StatusAccepted && path == webIDPrefix+"request"
	if output != nil && (res.StatusCode == http.StatusOK || accepted) {
		b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
		} else if int64(len(b)) <= limit && json.Unmarshal(b, output) == nil {
			return readRelayGrantHeader(res.Header, output)
		}
	}
	return fmt.Errorf("%w（HTTP %d）", ErrService, res.StatusCode)
}
