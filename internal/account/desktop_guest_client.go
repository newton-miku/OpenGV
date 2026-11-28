package account

import (
	"context"
	"net/http"
)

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
