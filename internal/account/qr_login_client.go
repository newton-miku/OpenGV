package account

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"time"
)

// StartQRLogin begins a short-lived sign-in on this client's configured
// server. Pass only ticket.Payload to the local QR encoder.
func (c *Client) StartQRLogin(ctx context.Context, installation, deviceName string) (QRLoginTicket, error) {
	t, _, err := c.StartQRLoginWithDeadline(ctx, installation, deviceName)
	return t, err
}

// StartQRLoginWithDeadline preserves the wire expiry on the ticket and also
// returns a local monotonic deadline for the desktop countdown and submission.
func (c *Client) StartQRLoginWithDeadline(ctx context.Context, installation, deviceName string) (QRLoginTicket, time.Time, error) {
	name, ok := qrDeviceName(deviceName)
	if !ok || !ValidSecret(installation) {
		return QRLoginTicket{}, time.Time{}, ErrQRLoginInvalid
	}
	t := QRLoginTicket{origin: c.origin, name: name}
	var id string
	var serverDate time.Time
	sent := time.Now()
	err := c.qrLoginCallWithDate(ctx, "start", "", map[string]string{
		"installation": installation, "deviceName": name,
	}, map[string]any{"requestId": &id, "accessToken": &t.access, "expiresAt": &t.ExpiresAt}, &serverDate)
	if err != nil {
		return QRLoginTicket{}, time.Time{}, err
	}
	if _, ok := webIDBoxRaw(id, 16); !ok || !ValidSecret(t.access) || t.access == installation || t.ExpiresAt.IsZero() {
		return QRLoginTicket{}, time.Time{}, ErrService
	}
	t.Payload = qrLoginPayloadPrefix + id
	// Charge the full round trip and allow for Date's one-second precision.
	// Only fall back to the local wall clock for a missing or malformed Date.
	base := sent
	if !serverDate.IsZero() {
		base = serverDate.Add(time.Second)
	}
	left := min(qrLoginTTL, max(0, t.ExpiresAt.Sub(base)))
	return t, sent.Add(left), nil
}

func (c *Client) qrDesktop(ctx context.Context, action string, t QRLoginTicket, code string, out map[string]any) error {
	id, ok := qrLoginID(t.Payload)
	if !ok || t.origin != c.origin || !ValidSecret(t.access) {
		return ErrQRLoginInvalid
	}
	body := map[string]string{"requestId": id}
	if action == "redeem" {
		if !validResetCode(code) {
			return ErrQRLoginCode
		}
		body["code"] = code
	}
	return c.qrLoginCall(ctx, action, t.access, body, out)
}

// PollQRLogin reports progress only. Stop polling on approval or rejection.
func (c *Client) PollQRLogin(ctx context.Context, ticket QRLoginTicket) (QRLoginState, error) {
	var state QRLoginState
	if err := c.qrDesktop(ctx, "poll", ticket, "", map[string]any{"state": &state}); err != nil {
		return "", err
	}
	switch state {
	case QRLoginPending, QRLoginApproved, QRLoginRejected:
		return state, nil
	}
	return "", ErrService
}

// RedeemQRLogin takes the six digits displayed on the approving phone, not
// anything from the QR code. Do not automatically retry an ambiguous failure.
func (c *Client) RedeemQRLogin(ctx context.Context, ticket QRLoginTicket, code string) (LoginResult, error) {
	var out LoginResult
	err := c.qrDesktop(ctx, "redeem", ticket, code, map[string]any{
		"token": &out.Token, "expiresAt": &out.ExpiresAt, "snapshot": &out.Snapshot,
	})
	if err != nil {
		return LoginResult{}, err
	}
	if !ValidSecret(out.Token) || out.Token == ticket.access || out.ExpiresAt.IsZero() || !validSnapshot(out.Snapshot) {
		return LoginResult{}, ErrService
	}
	for _, d := range out.Snapshot.Devices {
		if d.ID == out.Snapshot.DeviceID && d.Name == ticket.name {
			return out, nil
		}
	}
	return LoginResult{}, ErrService
}

// CancelQRLogin invalidates an outstanding ticket, including after approval.
func (c *Client) CancelQRLogin(ctx context.Context, ticket QRLoginTicket) error {
	return c.qrDesktop(ctx, "cancel", ticket, "", nil)
}

// InspectQRLogin treats the scanner input as opaque text. It can never
// choose a destination for the phone's authenticated request.
func (c *Client) InspectQRLogin(ctx context.Context, token, payload string) (QRLoginPreview, error) {
	id, ok := qrLoginID(payload)
	if !ok {
		return QRLoginPreview{}, ErrQRLoginInvalid
	}
	p := QRLoginPreview{origin: c.origin, id: id}
	err := c.qrLoginCall(ctx, "inspect", token, map[string]string{"requestId": id}, map[string]any{
		"deviceName": &p.DeviceName, "expiresAt": &p.ExpiresAt, "reviewToken": &p.reviewToken,
	})
	if err != nil {
		return QRLoginPreview{}, err
	}
	name, ok := qrDeviceName(p.DeviceName)
	if !ok || name != p.DeviceName || p.ExpiresAt.IsZero() || !ValidSecret(p.reviewToken) || p.reviewToken == token {
		return QRLoginPreview{}, ErrService
	}
	return p, nil
}

func (c *Client) qrDecision(ctx context.Context, action, token string, p QRLoginPreview, out map[string]any) error {
	if p.origin != c.origin || !ValidSecret(p.reviewToken) {
		return ErrQRLoginInvalid
	}
	return c.qrLoginCall(ctx, action, token, map[string]string{"requestId": p.id, "reviewToken": p.reviewToken}, out)
}

// ApproveQRLogin requires explicit user consent after inspection. Show the
// returned digits on the phone only; preserve leading zeroes.
func (c *Client) ApproveQRLogin(ctx context.Context, token string, preview QRLoginPreview) (string, error) {
	var code string
	if err := c.qrDecision(ctx, "approve", token, preview, map[string]any{"code": &code}); err != nil {
		return "", err
	}
	if !validResetCode(code) {
		return "", ErrService
	}
	return code, nil
}

func (c *Client) RejectQRLogin(ctx context.Context, token string, preview QRLoginPreview) error {
	return c.qrDecision(ctx, "reject", token, preview, nil)
}

// This is deliberately separate from publicPath/callWith: a desktop ticket
// isn't an account session. Never propagate URL, response or transport text.
func (c *Client) qrLoginCall(ctx context.Context, action, token string, body map[string]string, out map[string]any) error {
	return c.qrLoginCallWithDate(ctx, action, token, body, out, nil)
}

func (c *Client) qrLoginCallWithDate(ctx context.Context, action, token string, body map[string]string, out map[string]any, serverDate *time.Time) error {
	if action != "start" && !ValidSecret(token) {
		return ErrSession
	}
	b, err := json.Marshal(body)
	if err != nil {
		return ErrService
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.origin+qrLoginPrefix+action, bytes.NewReader(b))
	if err != nil {
		return ErrService
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cache-Control", "no-store")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrService
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		return ErrQRLoginUnavailable
	case http.StatusBadRequest:
		return ErrQRLoginInvalid
	case http.StatusUnauthorized:
		return ErrSession
	case http.StatusForbidden:
		return ErrPolicyBlocked
	case http.StatusTooManyRequests:
		return ErrBusy
	case http.StatusConflict:
		return ErrDeviceLimit
	case http.StatusGone:
		return ErrQRLoginGone
	case http.StatusUnprocessableEntity:
		return ErrQRLoginCode
	case http.StatusNoContent:
		if out == nil {
			return nil
		}
	case http.StatusOK:
		media, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
		if out == nil || err != nil || media != "application/json" || res.ContentLength > maxResponse {
			return ErrService
		}
		raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
		if err == nil && len(raw) <= maxResponse && decodeRiskFields(raw, out) && len(out) == 0 {
			if serverDate != nil {
				*serverDate, _ = http.ParseTime(res.Header.Get("Date"))
			}
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return ErrService
}
