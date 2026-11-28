package account

import (
	"net/http"
	"net/netip"
	"strings"
)

// TrustProfileLoopbackProxy opts in to X-Real-IP for device profiles only.
// Enable at startup only behind a trusted local proxy that overwrites this header.
func (s *Server) TrustProfileLoopbackProxy(enabled bool) {
	s.trustProfileLoopbackProxy.Store(enabled)
}

// profilePeerIP returns a canonical address or "" if the peer is unknown.
// net/http supplies RemoteAddr as IP:port; never resolve names or trust XFF.
func (s *Server) profilePeerIP(r *http.Request) string {
	if addr := brokerPeerIP(r, s.trustProfileLoopbackProxy.Load()); addr.IsValid() {
		return addr.String()
	}
	return ""
}

func brokerPeerIP(r *http.Request, trustLoopback bool) netip.Addr {
	if r == nil {
		return netip.Addr{}
	}
	remote, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !profileSourceIP(remote.Addr()) {
		return netip.Addr{}
	}
	peer := remote.Addr().Unmap()
	if !trustLoopback || !peer.IsLoopback() {
		return peer
	}

	// A proxy connection is not the client. Accept exactly one plain IP,
	// never a chain or a fallback to the proxy's own loopback address.
	var realIP string
	for name, values := range r.Header {
		if !strings.EqualFold(name, "X-Real-IP") {
			continue
		}
		if realIP != "" || len(values) != 1 || values[0] == "" {
			return netip.Addr{}
		}
		realIP = values[0]
	}
	addr, err := netip.ParseAddr(realIP)
	if err != nil || !profileSourceIP(addr) {
		return netip.Addr{}
	}
	return addr.Unmap()
}

// Reject zones before unmapping, and accept only possible TCP source addresses.
func profileSourceIP(addr netip.Addr) bool {
	if addr.Zone() != "" {
		return false
	}
	addr = addr.Unmap()
	return addr.IsGlobalUnicast() || addr.IsLoopback() || addr.IsLinkLocalUnicast()
}
