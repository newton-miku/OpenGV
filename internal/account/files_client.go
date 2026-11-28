package account

import (
	"context"
	"net/http"
)

// SetFileReceiver advertises this enrolled login's file invitation inbox, not
// a shared directory. Disable it when the receiving UI is no longer available.
func (c *Client) SetFileReceiver(ctx context.Context, token string, enabled bool) error {
	method := http.MethodDelete
	if enabled {
		method = http.MethodPut
	}
	return c.call(ctx, method, filePrefix+"receiver", token, nil, nil)
}

func (c *Client) CreateFileInvitation(ctx context.Context, token, deviceID string, key *ViewKey) (FileInvitation, error) {
	if !validDeviceID(deviceID) {
		return FileInvitation{}, ErrFileUnavailable
	}
	public := key.Public()
	if !validViewPublicKey(public) {
		return FileInvitation{}, ErrFileConflict
	}
	var f FileInvitation
	if err := c.call(ctx, http.MethodPost, fileInvitations, token, viewInviteRequest{DeviceID: deviceID, PublicKey: public}, &f); err != nil {
		return FileInvitation{}, err
	}
	if !f.valid() || f.State != ViewPending || f.Receiver.ID != deviceID {
		return FileInvitation{}, ErrService
	}
	return f, nil
}

func (c *Client) IncomingFileInvitations(ctx context.Context, token string) ([]FileInvitation, error) {
	var rows []FileInvitation
	if err := c.call(ctx, http.MethodGet, fileInvitations, token, nil, &rows); err != nil {
		return nil, err
	}
	if rows == nil || len(rows) > maxViewInvitesPerDevice {
		return nil, ErrService
	}
	seen := make(map[string]bool, len(rows))
	for _, f := range rows {
		if !f.valid() || f.State != ViewPending || seen[f.ID] {
			return nil, ErrService
		}
		seen[f.ID] = true
	}
	return rows, nil
}

func (c *Client) readFileInvitation(ctx context.Context, method, token, id, suffix string, input any) (FileInvitation, error) {
	if !ValidSecret(id) {
		return FileInvitation{}, ErrFileUnavailable
	}
	var f FileInvitation
	if err := c.call(ctx, method, fileInvitations+"/"+id+suffix, token, input, &f); err != nil {
		return FileInvitation{}, err
	}
	if !f.valid() || f.ID != id {
		return FileInvitation{}, ErrService
	}
	return f, nil
}

func (c *Client) FileInvitation(ctx context.Context, token, id string) (FileInvitation, error) {
	return c.readFileInvitation(ctx, http.MethodGet, token, id, "", nil)
}

// DecideFileInvitation records this receiver's decision for this request only.
// A new key is required on accept; a decline has no key. Even acceptance is
// signaling consent, not a grant to enumerate or open files.
func (c *Client) DecideFileInvitation(ctx context.Context, token, id string, accept bool, key *ViewKey) (FileInvitation, error) {
	p := viewDecisionRequest{Decision: "decline", PublicKey: key.Public()}
	state := ViewDeclined
	if accept {
		if !validViewPublicKey(p.PublicKey) {
			return FileInvitation{}, ErrFileConflict
		}
		p.Decision, state = "accept", ViewAccepted
	} else if p.PublicKey != "" {
		return FileInvitation{}, ErrFileConflict
	}
	f, err := c.readFileInvitation(ctx, http.MethodPost, token, id, "/decision", p)
	if err != nil {
		return FileInvitation{}, err
	}
	if f.State != state || f.ReceiverKey != p.PublicKey {
		return FileInvitation{}, ErrService
	}
	return f, nil
}

func (c *Client) CancelFileInvitation(ctx context.Context, token, id string) error {
	if !ValidSecret(id) {
		return ErrFileUnavailable
	}
	return c.call(ctx, http.MethodDelete, fileInvitations+"/"+id, token, nil, nil)
}

func (c *Client) PublishFileSignal(ctx context.Context, token, id string, kind ViewSignalKind, blob string) error {
	if !ValidSecret(id) {
		return ErrFileUnavailable
	}
	if !kind.valid() || !validViewSignal(blob) {
		return ErrFileConflict
	}
	return c.call(ctx, http.MethodPut, fileInvitations+"/"+id+"/signal/"+string(kind), token, viewSignalBody{Blob: blob}, nil)
}

func (c *Client) FileSignal(ctx context.Context, token, id string, kind ViewSignalKind) (string, error) {
	if !ValidSecret(id) {
		return "", ErrFileUnavailable
	}
	if !kind.valid() {
		return "", ErrFileConflict
	}
	var p viewSignalBody
	if err := c.callBounded(ctx, http.MethodGet, fileInvitations+"/"+id+"/signal/"+string(kind), token, nil, &p, maxViewSignalJSON); err != nil {
		return "", err
	}
	if p.Blob != "" && !validViewSignal(p.Blob) {
		return "", ErrService
	}
	return p.Blob, nil
}
