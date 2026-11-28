package account

import (
	"context"
	"net/http"
)

const (
	viewPrefix      = "/v1/view/"
	viewInvitations = viewPrefix + "invitations"
)

// SetViewReceiver is an explicit opt-in. While it is enabled, renew it at
// ViewReceiverHeartbeat. The lease and outstanding invitations are bound to
// the current login. The lease does not start a desktop listener.
func (c *Client) SetViewReceiver(ctx context.Context, token string, enabled bool) error {
	method := http.MethodDelete
	if enabled {
		method = http.MethodPut
	}
	return c.call(ctx, method, viewPrefix+"receiver", token, nil, nil)
}

func (c *Client) CreateViewInvitation(ctx context.Context, token, deviceID string, key *ViewKey) (ViewInvitation, error) {
	var v ViewInvitation
	if !validDeviceID(deviceID) {
		return v, ErrViewUnavailable
	}
	public := key.Public()
	if !validViewPublicKey(public) {
		return v, ErrViewConflict
	}
	if err := c.call(ctx, http.MethodPost, viewInvitations, token, viewInviteRequest{deviceID, public}, &v); err != nil {
		return ViewInvitation{}, err
	}
	if !validViewInvitation(v) || v.State != ViewPending || v.Receiver.ID != deviceID {
		return ViewInvitation{}, ErrService
	}
	return v, nil
}

func (c *Client) IncomingViewInvitations(ctx context.Context, token string) ([]ViewInvitation, error) {
	var out []ViewInvitation
	if err := c.call(ctx, http.MethodGet, viewInvitations, token, nil, &out); err != nil {
		return nil, err
	}
	if out == nil || len(out) > maxViewInvitesPerDevice {
		return nil, ErrService
	}
	seen := make(map[string]struct{}, len(out))
	for _, v := range out {
		if !validViewInvitation(v) || v.State != ViewPending {
			return nil, ErrService
		}
		if _, exists := seen[v.ID]; exists {
			return nil, ErrService
		}
		seen[v.ID] = struct{}{}
	}
	return out, nil
}

func (c *Client) ViewInvitation(ctx context.Context, token, id string) (ViewInvitation, error) {
	return c.readViewInvitation(ctx, http.MethodGet, token, id, "", nil)
}

// DecideViewInvitation records the receiving app's explicit local decision.
// For acceptance supply a new key and retain it to protect the peer exchange.
// Declining requires no key. A separate peer-side grant is required for media.
func (c *Client) DecideViewInvitation(ctx context.Context, token, id string, accept bool, key *ViewKey) (ViewInvitation, error) {
	p := viewDecisionRequest{Decision: "decline", PublicKey: key.Public()}
	state := ViewDeclined
	if accept {
		p.Decision, state = "accept", ViewAccepted
		if !validViewPublicKey(p.PublicKey) {
			return ViewInvitation{}, ErrViewConflict
		}
	} else if p.PublicKey != "" {
		return ViewInvitation{}, ErrViewConflict
	}
	v, err := c.readViewInvitation(ctx, http.MethodPost, token, id, "/decision", p)
	if err != nil {
		return ViewInvitation{}, err
	}
	if v.State != state || v.ReceiverKey != p.PublicKey {
		return ViewInvitation{}, ErrService
	}
	return v, nil
}

func (c *Client) readViewInvitation(ctx context.Context, method, token, id, suffix string, input any) (ViewInvitation, error) {
	var v ViewInvitation
	if !ValidSecret(id) {
		return v, ErrViewUnavailable
	}
	if err := c.call(ctx, method, viewInvitations+"/"+id+suffix, token, input, &v); err != nil {
		return ViewInvitation{}, err
	}
	if !validViewInvitation(v) || v.ID != id {
		return ViewInvitation{}, ErrService
	}
	return v, nil
}

func (c *Client) CancelViewInvitation(ctx context.Context, token, id string) error {
	if !ValidSecret(id) {
		return ErrViewUnavailable
	}
	return c.call(ctx, http.MethodDelete, viewInvitations+"/"+id, token, nil, nil)
}

// PublishViewSignal stores one opaque envelope after the invitation is accepted.
// The viewer publishes the offer; the receiving device publishes the answer.
func (c *Client) PublishViewSignal(ctx context.Context, token, id string, kind ViewSignalKind, blob string) error {
	if !ValidSecret(id) {
		return ErrViewUnavailable
	}
	if !kind.valid() || !validViewSignal(blob) {
		return ErrViewConflict
	}
	return c.call(ctx, http.MethodPut, viewInvitations+"/"+id+"/signal/"+string(kind), token, viewSignalBody{Blob: blob}, nil)
}

// ViewSignal returns an empty string with no error when the other participant
// has not published its envelope yet.
func (c *Client) ViewSignal(ctx context.Context, token, id string, kind ViewSignalKind) (string, error) {
	if !ValidSecret(id) {
		return "", ErrViewUnavailable
	}
	if !kind.valid() {
		return "", ErrViewConflict
	}
	var body viewSignalBody
	if err := c.callBounded(ctx, http.MethodGet, viewInvitations+"/"+id+"/signal/"+string(kind), token, nil, &body, maxViewSignalJSON); err != nil {
		return "", err
	}
	if body.Blob != "" && !validViewSignal(body.Blob) {
		return "", ErrService
	}
	return body.Blob, nil
}
