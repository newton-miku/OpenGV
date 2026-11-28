package account

import (
	"context"
	"net/http"
)

// ReportDesktopPresence refreshes the operational marker for an admitted
// desktop invitation. A false result with no error means the reporter should
// stop: the broker does not support reporting, or the invitation is gone.
func (c *Client) ReportDesktopPresence(ctx context.Context, token, id string) (bool, error) {
	if !ValidSecret(token) {
		return false, ErrSession
	}
	if !ValidSecret(id) {
		return false, ErrDesktopUnavailable
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPut, c.origin+desktopInvitations+"/"+id+"/presence", nil)
	if err != nil {
		return false, ErrService
	}
	r.Header.Set("Authorization", "Bearer "+token)
	res, err := c.http.Do(r)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return false, ctxErr
		}
		return false, ErrService
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusNoContent:
		return true, nil
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		return false, nil
	case http.StatusUnauthorized:
		return false, ErrSession
	case http.StatusConflict:
		return false, ErrDesktopConflict
	case http.StatusTooManyRequests:
		return false, ErrBusy
	default:
		return false, ErrService
	}
}
