package account

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"time"
)

// ReserveGuestDeviceID obtains the public address of this installation without
// opening or changing a receiving lease. It never sends an account token.
func (c *Client) ReserveGuestDeviceID(ctx context.Context, key *ViewKey) (string, error) {
	return c.reserveGuestID(ctx, key, c.http.Do)
}

// StartupGuestDeviceID tolerates a temporarily offline adapter at login. Only
// this idempotent public lookup can retry, never registration of a receiver.
func (c *Client) StartupGuestDeviceID(ctx context.Context, key *ViewKey) (string, error) {
	return c.reserveGuestID(ctx, key, c.sendStartupLookup)
}

func (c *Client) sendStartupLookup(r *http.Request) (*http.Response, error) {
	res, err := c.http.Do(r)
	for _, pause := range []time.Duration{2 * time.Second, 5 * time.Second} {
		if !temporaryLookupFailure(res, err) || r.GetBody == nil {
			break
		}
		if res != nil {
			res.Body.Close()
		}
		select {
		case <-r.Context().Done():
			return nil, r.Context().Err()
		case <-time.After(pause):
		}
		next := r.Clone(r.Context())
		next.Body, err = r.GetBody()
		if err != nil {
			return nil, err
		}
		res, err = c.http.Do(next)
	}
	return res, err
}

func temporaryLookupFailure(res *http.Response, err error) bool {
	if err != nil {
		var op *net.OpError
		var dns *net.DNSError
		return errors.Is(err, io.EOF) || errors.Is(err, context.DeadlineExceeded) || errors.As(err, &op) || errors.As(err, &dns)
	}
	if res == nil || res.Header.Get("Retry-After") != "" {
		return false
	}
	switch res.StatusCode {
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

func (c *Client) reserveGuestID(ctx context.Context, key *ViewKey, send sendRequest) (string, error) {
	public := key.Public()
	if !validViewPublicKey(public) {
		return "", ErrDesktopConflict
	}
	var body json.RawMessage
	if err := c.callWith(ctx, http.MethodPost, guestIdentityPath, "", guestReceiverRequest{IDKey: public}, &body, maxResponse, send); err != nil {
		return "", err
	}
	var id string
	if !decodeRiskFields(body, map[string]any{"deviceId": &id}) || !validDeviceID(id) {
		return "", ErrService
	}
	return id, nil
}

// OpenGuestDesktopReceiver allocates a temporary receive-only address on a
// broker that enables guest desktop. It carries no account credentials: the
// returned token stays on this installation and only covers this lease.
func (c *Client) OpenGuestDesktopReceiver(ctx context.Context, key *ViewKey) (GuestDesktopReceiver, error) {
	var out GuestDesktopReceiver
	if key == nil {
		return out, ErrDesktopConflict
	}
	public := key.Public()
	if !validViewPublicKey(public) {
		return out, ErrDesktopConflict
	}
	if err := c.call(ctx, http.MethodPost, guestReceiverPath, "", guestReceiverRequest{IDKey: public}, &out); err != nil {
		return GuestDesktopReceiver{}, err
	}
	if !validDeviceID(out.DeviceID) || !ValidSecret(out.Token) || out.ExpiresAt.IsZero() {
		return GuestDesktopReceiver{}, ErrService
	}
	return out, nil
}

// RenewGuestDesktopReceiver extends the invitation window of this lease. It
// never extends the absolute guest lifetime.
func (c *Client) RenewGuestDesktopReceiver(ctx context.Context, token string) error {
	return c.call(ctx, http.MethodPut, guestReceiverPath, token, nil, nil)
}

// CloseGuestDesktopReceiver drops the lease and its pending invitations.
func (c *Client) CloseGuestDesktopReceiver(ctx context.Context, token string) error {
	return c.call(ctx, http.MethodDelete, guestReceiverPath, token, nil, nil)
}
