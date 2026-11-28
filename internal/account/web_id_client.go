package account

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
)

const webIDPrefix = "/v1/web-id/"

// RequestWebID queues an anonymous browser-style request for deviceID. The
// returned ticket is the only capability needed to poll for the answer.
func (c *Client) RequestWebID(ctx context.Context, deviceID string, viewer *ecdh.PublicKey) (WebIDTicket, error) {
	if viewer == nil || !validDeviceID(deviceID) {
		return WebIDTicket{}, ErrDesktopUnavailable
	}
	var out WebIDTicket
	key := base64.RawURLEncoding.EncodeToString(viewer.Bytes())
	if err := c.call(ctx, http.MethodPost, webIDPrefix+"request", "", webIDCreateRequest{ViewerKey: key, DeviceID: deviceID}, &out); err != nil {
		return WebIDTicket{}, err
	}
	if _, ok := webIDBoxRaw(out.RequestID, 16); !ok || !ValidSecret(out.AccessToken) {
		return WebIDTicket{}, ErrService
	}
	return out, nil
}

// WebIDStatus polls one request. A ready envelope is returned exactly once.
func (c *Client) WebIDStatus(ctx context.Context, t WebIDTicket) (WebIDPollResult, error) {
	var out webIDStatusWire
	if err := c.call(ctx, http.MethodPost, webIDPrefix+"status", t.AccessToken, webIDRef{RequestID: t.RequestID}, &out); err != nil {
		return WebIDPollResult{}, err
	}
	bare := out.HostKey == "" && out.IV == "" && out.Box == ""
	switch out.State {
	case WebIDWaiting, WebIDUnavailable:
		if bare {
			return WebIDPollResult{State: out.State}, nil
		}
	case WebIDReady:
		if e := (WebIDEnvelope{HostKey: out.HostKey, IV: out.IV, Box: out.Box}); validWebIDEnvelope(e) {
			return WebIDPollResult{State: WebIDReady, Envelope: &e}, nil
		}
	}
	return WebIDPollResult{}, ErrService
}

// CancelWebID withdraws a request. Unknown IDs are not an error.
func (c *Client) CancelWebID(ctx context.Context, t WebIDTicket) error {
	return c.call(ctx, http.MethodPost, webIDPrefix+"cancel", t.AccessToken, webIDRef{RequestID: t.RequestID}, nil)
}

// PendingWebIDs lists undecided browser requests addressed to this receiver.
// token is an enrolled login with a live ID receiver lease, or a guest lease.
func (c *Client) PendingWebIDs(ctx context.Context, token string) ([]WebIDHostEntry, error) {
	var out []WebIDHostEntry
	if err := c.call(ctx, http.MethodGet, webIDPrefix+"host/poll", token, nil, &out); err != nil {
		return nil, err
	}
	if len(out) > webIDMaxPerDevice {
		return nil, ErrService
	}
	for _, e := range out {
		_, idOK := webIDBoxRaw(e.RequestID, 16)
		_, keyOK := webIDBoxRaw(e.ViewerKey, 65)
		if !idOK || !keyOK {
			return nil, ErrService
		}
	}
	return out, nil
}

// DeliverWebID seals a live invite fragment to the requesting browser and
// hands only the ciphertext to the directory. Call it after local consent.
func (c *Client) DeliverWebID(ctx context.Context, token, selfID string, e WebIDHostEntry, fragment string) error {
	box, err := SealWebIDFragment(WebIDRequest{RequestID: e.RequestID, ViewerKey: e.ViewerKey, DeviceID: selfID}, fragment)
	if err != nil {
		return err
	}
	return c.call(ctx, http.MethodPost, webIDPrefix+"host/deliver", token, webIDDeliverRequest{RequestID: e.RequestID, Envelope: box}, nil)
}

// DeclineWebID refuses one request without telling the browser why.
func (c *Client) DeclineWebID(ctx context.Context, token, requestID string) error {
	return c.call(ctx, http.MethodPost, webIDPrefix+"host/decline", token, webIDRef{RequestID: requestID}, nil)
}

// OpenWebIDEnvelope is the reference decryption the browser performs. It
// returns the invite fragment only if every binding matches.
func OpenWebIDEnvelope(viewer *ecdh.PrivateKey, deviceID, requestID string, e WebIDEnvelope) (string, error) {
	salt, ok := webIDBoxRaw(requestID, 16)
	hostRaw, hostOK := webIDBoxRaw(e.HostKey, 65)
	iv, ivOK := webIDBoxRaw(e.IV, 12)
	box, err := base64.RawURLEncoding.Strict().DecodeString(e.Box)
	if viewer == nil || !ok || !hostOK || !ivOK || err != nil || !validDeviceID(deviceID) {
		return "", errWebIDBox
	}
	host, err := ecdh.P256().NewPublicKey(hostRaw)
	if err != nil {
		return "", errWebIDBox
	}
	shared, err := viewer.ECDH(host)
	if err != nil {
		return "", errWebIDBox
	}
	defer clear(shared)
	key, err := hkdf.Key(sha256.New, shared, salt, webIDBoxKeyInfo, 32)
	if err != nil {
		return "", errWebIDBox
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", errWebIDBox
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", errWebIDBox
	}
	aad := []byte(webIDBoxAADPrefix + deviceID + "\n" + requestID + "\n" + e.HostKey)
	plain, err := gcm.Open(nil, iv, box, aad)
	if err != nil || !webIDBoxFragmentOK(string(plain)) {
		return "", errWebIDBox
	}
	return string(plain), nil
}
