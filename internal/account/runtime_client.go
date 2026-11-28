package account

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ClientConfig obtains public discovery data. Revision zero means that the
// administrator has not yet published connection settings.
func (c *Client) ClientConfig(ctx context.Context) (ClientConfig, error) {
	var out ClientConfig
	if err := c.call(ctx, http.MethodGet, "/v1/client-config", "", nil, &out); err != nil {
		return ClientConfig{}, err
	}
	if !validClientConfig(out) {
		return ClientConfig{}, ErrService
	}
	return out, nil
}

func (c *Client) ICECredentials(ctx context.Context, token string) (ICECredentials, error) {
	var out ICECredentials
	if err := c.call(ctx, http.MethodPost, "/v1/ice/credentials", token, nil, &out); err != nil {
		return ICECredentials{}, err
	}
	credential, err := base64.StdEncoding.Strict().DecodeString(out.Credential)
	parts := strings.Split(out.Username, ":")
	expiry, expiryErr := strconv.ParseInt(parts[0], 10, 64)
	if out.Revision == 0 || !validRuntimeAddress(out.TURN) || out.TURN == "" || len(parts) != 4 || expiryErr != nil ||
		expiry != out.ExpiresAt.Unix() || !out.ExpiresAt.After(time.Now()) || err != nil || len(credential) != 20 ||
		len(out.Username) > 256 || len(out.Credential) > 64 {
		return ICECredentials{}, ErrService
	}
	return out, nil
}

func IsConfigNotPublished(cfg ClientConfig) bool {
	ice := cfg.ICE
	return cfg.Revision == 0 && cfg.UpdatedAt.IsZero() && ice.STUN == "" && len(ice.STUNURLs) == 0 &&
		ice.TURN == "" && !ice.TURNEnabled && !ice.RelayOnly && ice.CredentialTTLSeconds == defaultTURNCredentialTTL
}

var errConfigRace = errors.New("在线配置已更新，请重试本次连接")
