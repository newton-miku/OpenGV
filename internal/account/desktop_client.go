package account

import (
	"context"
	"net/http"
)

const (
	desktopPrefix      = "/v1/desktop/"
	desktopInvitations = desktopPrefix + "invitations"
)

// SetDesktopReceiver updates an explicit local receiving policy for this login.
// Renew enabled policies at DesktopReceiverHeartbeat. Changing modes revokes
// old invitations and active grants; a lease cannot start a desktop itself.
func (c *Client) SetDesktopReceiver(ctx context.Context, token string, mode DesktopMode) error {
	if mode == DesktopOff {
		return c.call(ctx, http.MethodDelete, desktopPrefix+"receiver", token, nil, nil)
	}
	if !mode.receiving() {
		return ErrDesktopConflict
	}
	return c.call(ctx, http.MethodPut, desktopPrefix+"receiver", token, desktopReceiverRequest{Mode: mode}, nil)
}

func (c *Client) CreateDesktopInvitation(ctx context.Context, token, deviceID string, key *ViewKey) (DesktopInvitation, error) {
	var v DesktopInvitation
	if !validDeviceID(deviceID) {
		return v, ErrDesktopUnavailable
	}
	public := key.Public()
	if !validViewPublicKey(public) {
		return v, ErrDesktopConflict
	}
	if err := c.call(ctx, http.MethodPost, desktopInvitations, token, viewInviteRequest{deviceID, public}, &v); err != nil {
		return DesktopInvitation{}, err
	}
	if !v.valid() || v.State != ViewPending || v.Receiver.ID != deviceID {
		return DesktopInvitation{}, ErrService
	}
	return v, nil
}

func (c *Client) IncomingDesktopInvitations(ctx context.Context, token string) ([]DesktopInvitation, error) {
	var out []DesktopInvitation
	if err := c.call(ctx, http.MethodGet, desktopInvitations, token, nil, &out); err != nil {
		return nil, err
	}
	if out == nil || len(out) > maxViewInvitesPerDevice {
		return nil, ErrService
	}
	seen := make(map[string]struct{}, len(out))
	for _, v := range out {
		if !v.valid() || v.State != ViewPending {
			return nil, ErrService
		}
		if _, exists := seen[v.ID]; exists {
			return nil, ErrService
		}
		seen[v.ID] = struct{}{}
	}
	return out, nil
}

func (c *Client) DesktopInvitation(ctx context.Context, token, id string) (DesktopInvitation, error) {
	return c.readDesktopInvitation(ctx, http.MethodGet, token, id, "", nil)
}

func (c *Client) DecideDesktopInvitation(ctx context.Context, token, id string, accept bool, key *ViewKey) (DesktopInvitation, error) {
	p := viewDecisionRequest{Decision: "decline", PublicKey: key.Public()}
	state := ViewDeclined
	if accept {
		p.Decision, state = "accept", ViewAccepted
		if !validViewPublicKey(p.PublicKey) {
			return DesktopInvitation{}, ErrDesktopConflict
		}
	} else if p.PublicKey != "" {
		return DesktopInvitation{}, ErrDesktopConflict
	}
	v, err := c.readDesktopInvitation(ctx, http.MethodPost, token, id, "/decision", p)
	if err != nil {
		return DesktopInvitation{}, err
	}
	if v.State != state || v.ReceiverKey != p.PublicKey {
		return DesktopInvitation{}, ErrService
	}
	return v, nil
}

func (c *Client) AdmitDesktopInvitation(ctx context.Context, token, id string) (DesktopInvitation, error) {
	v, err := c.readDesktopInvitation(ctx, http.MethodPost, token, id, "/admit", nil)
	if err == nil && !v.Admitted {
		return DesktopInvitation{}, ErrService
	}
	return v, err
}

func (c *Client) readDesktopInvitation(ctx context.Context, method, token, id, suffix string, input any) (DesktopInvitation, error) {
	var v DesktopInvitation
	if !ValidSecret(id) {
		return v, ErrDesktopUnavailable
	}
	if err := c.call(ctx, method, desktopInvitations+"/"+id+suffix, token, input, &v); err != nil {
		return DesktopInvitation{}, err
	}
	if !v.valid() || v.ID != id {
		return DesktopInvitation{}, ErrService
	}
	return v, nil
}

func (c *Client) CancelDesktopInvitation(ctx context.Context, token, id string) error {
	if !ValidSecret(id) {
		return ErrDesktopUnavailable
	}
	return c.call(ctx, http.MethodDelete, desktopInvitations+"/"+id, token, nil, nil)
}

func (c *Client) PublishDesktopSignal(ctx context.Context, token, id string, kind ViewSignalKind, blob string) error {
	if !ValidSecret(id) {
		return ErrDesktopUnavailable
	}
	if !kind.valid() || !validViewSignal(blob) {
		return ErrDesktopConflict
	}
	return c.call(ctx, http.MethodPut, desktopInvitations+"/"+id+"/signal/"+string(kind), token, viewSignalBody{Blob: blob}, nil)
}

func (c *Client) DesktopSignal(ctx context.Context, token, id string, kind ViewSignalKind) (string, error) {
	if !ValidSecret(id) {
		return "", ErrDesktopUnavailable
	}
	if !kind.valid() {
		return "", ErrDesktopConflict
	}
	var body viewSignalBody
	if err := c.callBounded(ctx, http.MethodGet, desktopInvitations+"/"+id+"/signal/"+string(kind), token, nil, &body, maxViewSignalJSON); err != nil {
		return "", err
	}
	if body.Blob != "" && !validViewSignal(body.Blob) {
		return "", ErrService
	}
	return body.Blob, nil
}
