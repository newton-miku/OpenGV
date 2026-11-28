package account

import (
	"context"
	"net/http"
	"time"
)

// ViewGrant is separate from the signaling invitation. The shared role is
// video-only and cannot be exchanged for a desktop control grant.
type ViewGrant struct {
	ViewInvitation
	Sharing bool `json:"sharing"`
	// RelayMaxKbps is broker response metadata for the admitted receiver, in
	// decimal kbit/s. Zero means not announced (including older brokers).
	RelayMaxKbps uint32 `json:"-"`
}

// ConfirmViewSharing is called by the receiver after its local permission
// decision and peer consent handshake. Retrying cannot extend the grant.
func (c *Client) ConfirmViewSharing(ctx context.Context, token, id string) (ViewGrant, error) {
	return c.viewGrant(ctx, http.MethodPost, token, id)
}

// ViewSharing checks the exact login-bound grant. Media consumers must stop
// on error, including when the broker is unreachable.
func (c *Client) ViewSharing(ctx context.Context, token, id string) (ViewGrant, error) {
	return c.viewGrant(ctx, http.MethodGet, token, id)
}

func (c *Client) viewGrant(ctx context.Context, method, token, id string) (ViewGrant, error) {
	var g ViewGrant
	if !ValidSecret(id) {
		return g, ErrViewUnavailable
	}
	if err := c.call(ctx, method, viewInvitations+"/"+id+"/sharing", token, nil, &g); err != nil {
		return ViewGrant{}, err
	}
	if !g.Sharing || g.ID != id || g.State != ViewAccepted || !validViewInvitation(g.ViewInvitation) {
		return ViewGrant{}, ErrService
	}
	return g, nil
}

func (s *Server) viewSharing(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength != 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	s.withViewAuth(w, r, func(now time.Time, key tokenHash, receiver activeSession) viewResponse {
		v := s.viewInvites[r.PathValue("id")]
		if v == nil || v.scope() != scopeView || (key != v.receiver && key != v.viewer) || (r.Method == http.MethodPost && key != v.receiver) {
			return viewStatus(http.StatusNotFound)
		}
		if !v.admitted {
			if r.Method != http.MethodPost || v.invitation.State != ViewAccepted || v.offer == "" || v.answer == "" {
				return viewStatus(http.StatusConflict)
			}
			// One visible incoming role across both viewing and remote control.
			for _, other := range s.viewInvites {
				if other.receiver == key && other.admitted {
					return viewStatus(http.StatusConflict)
				}
			}
			v.admitted = true
			v.invitation.ExpiresAt = desktopAdmittedUntil(now, s.sessions[v.viewer], receiver)
			v.offer, v.answer = "", ""
		}
		return s.receiverGrantResponse(v, key, ViewGrant{ViewInvitation: v.invitation, Sharing: true})
	})
}
