package mobiledial

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"unicode"

	"github.com/pion/webrtc/v4"

	"opengv/internal/account"
	"opengv/internal/nat"
)

func published(ctx context.Context, api *account.Client) (account.ClientConfig, error) {
	query, stop := context.WithTimeout(ctx, queryLimit)
	defer stop()
	cfg, err := api.ClientConfig(query)
	if err == nil && cfg.Revision == 0 {
		err = ErrICE
	}
	return cfg, err
}

// resolveICE reads the broker only after a locally bound acceptance. No global
// ICE cache, baked-in public STUN or anonymous TURN credentials are used.
func resolveICE(ctx context.Context, api *account.Client, token string) (nat.ProbeOptions, error) {
	var none nat.ProbeOptions
	cfg, err := published(ctx, api)
	if err != nil {
		return none, err
	}
	for refreshed := false; ; refreshed = true {
		if err := ctx.Err(); err != nil {
			return none, err
		}
		settings := cfg.ICE
		if !usableAddress(settings.STUN) || !usableAddress(settings.TURN) {
			return none, ErrICE
		}
		out := nat.ProbeOptions{RelayOnly: settings.RelayOnly}
		if !settings.RelayOnly {
			var urls []string
			if settings.STUN != "" {
				urls = append(urls, "stun:"+settings.STUN)
			}
			for _, url := range settings.STUNURLs {
				addr, ok := strings.CutPrefix(url, "stun:")
				if !ok || addr == "" || !usableAddress(addr) {
					return none, ErrICE
				}
				if !slices.Contains(urls, url) {
					urls = append(urls, url)
				}
			}
			if len(urls) != 0 {
				out.ICEServers = []webrtc.ICEServer{{URLs: urls}}
			}
		}
		if !settings.TURNEnabled || settings.TURN == "" {
			if settings.RelayOnly {
				return none, ErrICE
			}
			return out, nil
		}
		query, stop := context.WithTimeout(ctx, queryLimit)
		cred, err := api.ICECredentials(query, token)
		stop()
		if err := ctx.Err(); err != nil {
			return none, err
		}
		disabled := errors.Is(err, account.ErrTURNDisabled)
		mismatch := err == nil && (cred.Revision != cfg.Revision || cred.TURN != settings.TURN)
		switch {
		case mismatch || disabled:
			if refreshed {
				return none, ErrICE
			}
			next, err := published(ctx, api)
			if err != nil {
				return none, err
			}
			if next.Revision < max(cfg.Revision, cred.Revision) || (disabled && next.Revision == cfg.Revision) {
				return none, ErrICE
			}
			cfg = next // reconcile once; never combine revisions
		case err != nil:
			if settings.RelayOnly || refreshed || errors.Is(err, account.ErrSession) || errors.Is(err, account.ErrPolicyBlocked) {
				return none, err
			}
			return out, nil // optional relay unavailable; advertised direct path remains valid
		default:
			if strings.IndexFunc(cred.Username, unicode.IsControl) >= 0 {
				return none, ErrICE
			}
			out.ICEServers = append(out.ICEServers, webrtc.ICEServer{
				URLs: []string{"turn:" + cred.TURN + "?transport=udp"}, Username: cred.Username, Credential: cred.Credential,
			})
			return out, nil
		}
	}
}

// The account client has already validated hostname, port and URL syntax.
// As on Windows, additionally reject nonsensical literal discovery addresses.
func usableAddress(addr string) bool {
	if addr == "" {
		return true
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	ip, err := netip.ParseAddr(host)
	return err != nil || (ip.Zone() == "" && (ip.IsLoopback() || ip.IsGlobalUnicast() && !ip.IsLinkLocalUnicast()))
}
