package account

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"mime"
	"net/http"

	"opengv/internal/wallpaper"
)

const (
	wallpaperPath     = "/v1/device/wallpaper"
	wallpaperMedia    = "image/jpeg"
	maxWallpaperBytes = 48 << 10
)

var ErrWallpaperUnavailable = errors.New("设备壁纸暂不可用")

func deviceWallpaperPath(id string) string { return "/v1/devices/" + id + "/wallpaper" }

func validWallpaperHash(hash string) bool {
	if len(hash) != 2*sha256.Size {
		return false
	}
	for _, c := range []byte(hash) {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// Only these two endpoints transfer raw JPEGs. Bound the actual bytes even
// when the transport has no length or advertises a misleading one.
func readWallpaper(h http.Header, body io.Reader, size int64) ([]byte, int) {
	if size > maxWallpaperBytes {
		return nil, http.StatusRequestEntityTooLarge
	}
	media, _, err := mime.ParseMediaType(h.Get("Content-Type"))
	if err != nil || media != wallpaperMedia || len(h.Values("Content-Type")) != 1 || len(h.Values("Content-Encoding")) != 0 {
		return nil, http.StatusUnsupportedMediaType
	}
	limit := int64(maxWallpaperBytes)
	if size >= 0 {
		limit = size
	}
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if len(data) > maxWallpaperBytes {
		return nil, http.StatusRequestEntityTooLarge
	}
	if err != nil || (size >= 0 && int64(len(data)) != size) {
		return nil, http.StatusBadRequest
	}
	if len(data) != 0 {
		if _, err := wallpaper.DecodeJPEG(data); err != nil {
			return nil, http.StatusBadRequest
		}
	}
	return data, http.StatusOK
}

// PutWallpaper updates only the current login's device. An empty JPEG clears
// its preview. Callers should first check Snapshot.Wallpapers.
func (c *Client) PutWallpaper(ctx context.Context, token string, jpeg []byte) error {
	if !ValidSecret(token) {
		return ErrSession
	}
	if len(jpeg) != 0 {
		if _, err := wallpaper.DecodeJPEG(jpeg); err != nil {
			return err
		}
	}
	_, err := c.wallpaperRequest(ctx, token, http.MethodPut, wallpaperPath, bytes.NewReader(jpeg))
	return err
}

// Wallpaper fetches a private preview for a device in the caller's directory.
func (c *Client) Wallpaper(ctx context.Context, token, deviceID string) ([]byte, error) {
	if !ValidSecret(token) {
		return nil, ErrSession
	}
	if !validDeviceID(deviceID) {
		return nil, ErrDevice
	}
	return c.wallpaperRequest(ctx, token, http.MethodGet, deviceWallpaperPath(deviceID), nil)
}

func (c *Client) wallpaperRequest(ctx context.Context, token, method, path string, body io.Reader) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.origin+path, body)
	if err != nil {
		return nil, ErrService
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", wallpaperMedia)
	req.Header.Set("Accept-Encoding", "identity")
	if method == http.MethodPut {
		req.Header.Set("Content-Type", wallpaperMedia)
	}
	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrService
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusUnauthorized:
		return nil, ErrSession
	case http.StatusForbidden:
		if res.Header.Get(riskPolicyHeader) == "blocked" {
			return nil, ErrPolicyBlocked
		}
	case http.StatusTooManyRequests:
		return nil, ErrBusy
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		return nil, ErrWallpaperUnavailable
	case http.StatusNoContent:
		if method == http.MethodPut {
			return nil, nil
		}
	case http.StatusOK:
		if method == http.MethodGet {
			data, status := readWallpaper(res.Header, res.Body, res.ContentLength)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if status == http.StatusOK && len(data) != 0 {
				return data, nil
			}
		}
	}
	return nil, ErrService
}
