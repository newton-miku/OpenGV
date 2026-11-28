package account

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"time"

	"golang.org/x/time/rate"
)

// DesktopIDAsk lets the receiving app confirm the pairing out of band before
// any key material is exchanged, without revealing a device password.
const DesktopIDAsk DesktopAccess = "idAsk"

// idInviteRequest creates a device-ID pairing request. The receiver public key
// is taken from the receiver's current ID lease, never from this request.
type idInviteRequest struct {
	DeviceID  string        `json:"deviceId"`
	PublicKey string        `json:"publicKey"`
	Access    DesktopAccess `json:"access"`
}

// idPasswordProof carries the sealed device password. It is stored verbatim
// and shown only to the receiver while the invitation is pending.
type idPasswordProof struct {
	PasswordBox string `json:"passwordBox"`
}

// createIDInvite handles POST /v1/desktop/id-invitations. Unlike directory
// invitations, the target may live in another account or be a guest receiver;
// the receiver's real device name is never disclosed to the caller.
func (s *Server) createIDInvite(w http.ResponseWriter, r *http.Request) {
	var p idInviteRequest
	if !readAccountJSON(w, r, &p, maxRequest) {
		return
	}
	if !validDeviceID(p.DeviceID) || !validViewPublicKey(p.PublicKey) ||
		(p.Access != DesktopIDAsk && p.Access != DesktopIDPassword) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	s.withViewAuth(w, r, func(now time.Time, key tokenHash, a activeSession) viewResponse {
		// Charged before the target lookup so probes cannot be free.
		if a.idAttempts == nil {
			a.idAttempts = rate.NewLimiter(rate.Every(10*time.Second), 6)
			s.sessions[key] = a
		}
		if !a.idAttempts.AllowN(now, 1) {
			return viewStatus(http.StatusTooManyRequests)
		}
		u := s.data.Users[a.device.username]
		self := u.Devices[a.device.installation]
		var targetKey tokenHash
		var idKey string
		for name, user := range s.data.Users {
			for install, d := range user.Devices {
				if d.ID != p.DeviceID {
					continue
				}
				if b, ok := s.byDevice[enrollment{name, install}]; ok {
					if peer, live := s.sessions[b]; live && now.Before(peer.expires) &&
						peer.desktopMode.receiving() && peer.desktopIDKey != "" && now.Before(peer.desktopUntil) {
						targetKey, idKey = b, peer.desktopIDKey
					}
				}
			}
		}
		if targetKey == (tokenHash{}) && s.lock != nil && s.guests != nil {
			if b, ok := s.guests.byID[p.DeviceID]; ok {
				if g := s.guests.byToken[b]; g != nil && g.active(now) {
					targetKey, idKey = b, g.idKey
				}
			}
		}
		if targetKey == (tokenHash{}) {
			return viewStatus(http.StatusNotFound)
		}
		return s.startPair(now, key, a, ViewDevice{self.ID, self.Name},
			ViewDevice{p.DeviceID, "设备 " + p.DeviceID}, targetKey, p.PublicKey,
			scopeDesktop, DesktopAsk, p.Access, idKey)
	})
}

// putIDPassword handles PUT /v1/desktop/invitations/{id}/device-proof. Only
// the viewer may attach the proof, and only while the request is pending.
func (s *Server) putIDPassword(w http.ResponseWriter, r *http.Request) {
	var p idPasswordProof
	if !readAccountJSON(w, r, &p, maxRequest) {
		return
	}
	if !validViewSignal(p.PasswordBox) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	s.withViewAuth(w, r, func(_ time.Time, key tokenHash, _ activeSession) viewResponse {
		v := s.viewInvites[r.PathValue("id")]
		if v == nil || v.scope() != scopeDesktop || v.access != DesktopIDPassword || v.viewer != key {
			return viewStatus(http.StatusNotFound)
		}
		// While the request is pending the viewer may replace its own proof;
		// once the receiver decided, the sealed box is frozen.
		if v.invitation.State != ViewPending {
			return viewStatus(http.StatusConflict)
		}
		v.passwordBox = p.PasswordBox
		return viewStatus(http.StatusNoContent)
	})
}

const idPasswordDomain = "OpenGV device-ID password / 1|"

func idPasswordInfo(v DesktopInvitation) string {
	return idPasswordDomain + v.ID + "|" + v.Viewer.ID + "|" + v.Receiver.ID + "|" + v.SenderKey + "|" + v.IDKey
}

// sharedIDSecret derives the proof channel key from an ECDH shared secret.
func (k *ViewKey) sharedIDSecret(peerPublic string, v DesktopInvitation) ([]byte, error) {
	if k == nil || k.private == nil || v.Access != DesktopIDPassword || v.State != ViewPending ||
		v.IDKey == "" || v.SenderKey == "" || !ValidSecret(v.ID) {
		return nil, ErrDesktopConflict
	}
	peer, err := parseViewPublicKey(peerPublic)
	if err != nil {
		return nil, ErrDesktopConflict
	}
	raw, err := k.private.ECDH(peer)
	if err != nil {
		return nil, ErrDesktopConflict
	}
	defer clear(raw)
	secret, err := hkdf.Key(sha256.New, raw, []byte(v.ID), idPasswordInfo(v), 32)
	if err != nil {
		return nil, err
	}
	return secret, nil
}

// SealIDPassword encrypts the device password under the receiver's ID key.
// The box binds the invitation, both device IDs and both public keys.
func (k *ViewKey) SealIDPassword(v DesktopInvitation, password string) (string, error) {
	if len(password) == 0 || len(password) > 256 {
		return "", ErrDesktopConflict
	}
	secret, err := k.sharedIDSecret(v.IDKey, v)
	if err != nil {
		return "", err
	}
	defer clear(secret)
	block, err := aes.NewCipher(secret)
	if err != nil {
		return "", ErrDesktopConflict
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", ErrDesktopConflict
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	box := gcm.Seal(nonce, nonce, []byte(password), []byte(idPasswordInfo(v)))
	return base64.RawURLEncoding.EncodeToString(box), nil
}

// OpenIDPassword opens a sealed device proof with the receiver's ID key.
func (k *ViewKey) OpenIDPassword(v DesktopInvitation) (string, error) {
	if v.PasswordBox == "" {
		return "", ErrDesktopConflict
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(v.PasswordBox)
	if err != nil {
		return "", ErrDesktopConflict
	}
	secret, err := k.sharedIDSecret(v.SenderKey, v)
	if err != nil {
		return "", err
	}
	defer clear(secret)
	block, err := aes.NewCipher(secret)
	if err != nil {
		return "", ErrDesktopConflict
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", ErrDesktopConflict
	}
	if len(raw) < gcm.NonceSize() {
		return "", ErrDesktopConflict
	}
	nonce, box := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	out, err := gcm.Open(nil, nonce, box, []byte(idPasswordInfo(v)))
	if err != nil || len(out) == 0 || len(out) > 256 {
		return "", ErrDesktopConflict
	}
	return string(out), nil
}

// SetDesktopIDReceiver opts this login in as a device-ID desktop receiver with
// the given identity key. Renew at DesktopReceiverHeartbeat.
func (c *Client) SetDesktopIDReceiver(ctx context.Context, token string, mode DesktopMode, key *ViewKey) error {
	if !mode.receiving() {
		return ErrDesktopConflict
	}
	idKey := key.Public()
	if !validViewPublicKey(idKey) {
		return ErrDesktopConflict
	}
	return c.call(ctx, http.MethodPut, desktopPrefix+"id-receiver", token, desktopReceiverRequest{Mode: mode, IDKey: idKey}, nil)
}

// CreateDesktopIDInvitation requests a manual device-ID pairing. A non-empty
// password is sealed to the receiver's ID key and attached as the device
// proof before the invitation becomes visible to the receiver.
func (c *Client) CreateDesktopIDInvitation(ctx context.Context, token, self, deviceID string, key *ViewKey, password string) (*DesktopInvitation, error) {
	if !validDeviceID(deviceID) || !validDeviceID(self) {
		return nil, ErrDesktopUnavailable
	}
	public := key.Public()
	if !validViewPublicKey(public) {
		return nil, ErrDesktopConflict
	}
	access := DesktopIDAsk
	if password != "" {
		access = DesktopIDPassword
	}
	var v DesktopInvitation
	if err := c.call(ctx, http.MethodPost, desktopPrefix+"id-invitations", token,
		idInviteRequest{deviceID, public, access}, &v); err != nil {
		return nil, err
	}
	if !v.valid() || v.State != ViewPending || v.Receiver.ID != deviceID || v.Mode != DesktopAsk ||
		v.Access != access {
		return nil, ErrService
	}
	if access == DesktopIDPassword {
		box, err := key.SealIDPassword(v, password)
		if err != nil {
			return nil, ErrService
		}
		if err := c.call(ctx, http.MethodPut, desktopInvitations+"/"+v.ID+"/device-proof", token,
			idPasswordProof{PasswordBox: box}, nil); err != nil {
			return nil, err
		}
	}
	return &v, nil
}
