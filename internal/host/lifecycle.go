package host

import (
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"opengv/internal/media"
)

// Listener ownership is separate from the native capture and encoder, which
// are process-wide even when an idle LAN receiver and an ICE peer coexist.
var hostRunning, captureRunning atomic.Bool

// ReserveViewCapture shares the exclusive native pipeline with LAN and account
// desktop sessions. Reserving it does not open a display or acquire pixels.
func ReserveViewCapture() (func(), bool) {
	if !captureRunning.CompareAndSwap(false, true) {
		return nil, false
	}
	return sync.OnceFunc(func() { captureRunning.Store(false) }), true
}

// StartLANAssistance is the OpenGV receiver. A fresh password and a local
// decision are required for every session. It never enables auxiliary services.
// The developer form binds only literal loopback on OS-assigned ports.
// acquire is called after local consent and before AuthOK; the lease must live
// until all capture and input work for that session has stopped. deviceID is
// an optional, concurrency-safe display label obtained after admission.
func StartLANAssistance(loopback bool, acquire func() (func(), error), deviceID func() string) (*Host, error) {
	o := Options{Confirm: true, acquireAssistance: acquire, assistanceDeviceID: deviceID}
	if loopback {
		o.Bitrate, o.Fps = 25000, 60
		return startHost(o, netip.MustParseAddr("127.0.0.1"), true)
	}
	o.defaults()
	return startHost(o, netip.IPv4Unspecified(), true)
}

// StartWebInviteAssistance creates a private, credentialed receiver for one
// OpenGV browser invitation. Reuse the local consent and role checks with a
// bounded, video-only stream. No pixels are acquired at listener startup.
func StartWebInviteAssistance(acquire func() (func(), error)) (*Host, error) {
	if acquire == nil {
		return nil, fmt.Errorf("web invitation requires a local assistance role")
	}
	o := Options{Confirm: true, acquireAssistance: acquire, webInvite: true, Bitrate: webInviteKbps, Fps: webInviteFPS}
	return startHost(o, netip.MustParseAddr("127.0.0.1"), true)
}

func (h *Host) AssistanceAddress() string { return h.assistAddress }

// AssistanceSession identifies one admitted connection. The display fields are
// immutable, and a stale view can disconnect only the original connection.
type AssistanceSession struct {
	Peer      string
	WatchOnly bool
	Started   time.Time
	conn      net.Conn
	done      chan struct{}
	stop      sync.Once
}

func (s *AssistanceSession) Disconnect() {
	s.stop.Do(func() {
		close(s.done)
		_ = s.conn.Close()
	})
}

func (h *Host) ActiveAssistance() *AssistanceSession { return h.activeAssist.Load() }

func lanPrefixes() []netip.Prefix {
	addrs, _ := net.InterfaceAddrs()
	var prefixes []netip.Prefix
	for _, a := range addrs {
		if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Is4() && p.Addr().IsPrivate() {
			prefixes = append(prefixes, p)
		}
	}
	slices.SortFunc(prefixes, func(a, b netip.Prefix) int { return a.Addr().Compare(b.Addr()) })
	return prefixes
}

func lanAssistancePeer(local, peer netip.Addr, prefixes []netip.Prefix) bool {
	local, peer = local.Unmap(), peer.Unmap()
	if !local.Is4() || !peer.Is4() {
		return false
	}
	if local.IsLoopback() {
		return peer.IsLoopback()
	}
	if !local.IsPrivate() || !peer.IsPrivate() {
		return false
	}
	for _, p := range prefixes {
		if p.Addr() == local && p.Contains(peer) {
			return true
		}
	}
	return false
}

func (h *Host) permitsPeer(c *net.TCPConn) bool {
	if !h.localAssistance {
		return true
	}
	local := c.LocalAddr().(*net.TCPAddr).AddrPort().Addr()
	peer := c.RemoteAddr().(*net.TCPAddr).AddrPort().Addr()
	return lanAssistancePeer(local, peer, h.assistPrefixes)
}

func (h *Host) listen(bind netip.Addr, o Options) (err error) {
	for _, port := range []int{o.PortCtrl, o.PortVideo, o.PortAudio} {
		if port < 0 || port > 65535 {
			return fmt.Errorf("invalid port %d", port)
		}
	}
	tcp, udp := "tcp", "udp"
	var ip net.IP
	if bind.IsValid() {
		tcp, udp, ip = "tcp4", "udp4", bind.AsSlice()
	}
	if h.ctrlLn, err = net.ListenTCP(tcp, &net.TCPAddr{IP: ip, Port: o.PortCtrl}); err != nil {
		return fmt.Errorf("bind control:%d: %w", o.PortCtrl, err)
	}
	if h.vid, err = net.ListenUDP(udp, &net.UDPAddr{IP: ip, Port: o.PortVideo}); err != nil {
		return fmt.Errorf("bind video:%d: %w", o.PortVideo, err)
	}
	if h.aud, err = net.ListenUDP(udp, &net.UDPAddr{IP: ip, Port: o.PortAudio}); err != nil {
		return fmt.Errorf("bind audio:%d: %w", o.PortAudio, err)
	}
	if h.localAssistance {
		addr := "127.0.0.1"
		if !bind.IsLoopback() && len(h.assistPrefixes) != 0 {
			addr = h.assistPrefixes[0].Addr().String()
		}
		h.assistAddress = net.JoinHostPort(addr, strconv.Itoa(h.ctrlLn.Addr().(*net.TCPAddr).Port))
	}
	return nil
}

func (h *Host) closeListeners() {
	if h.ctrlLn != nil {
		_ = h.ctrlLn.Close()
	}
	if h.vid != nil {
		_ = h.vid.Close()
	}
	if h.aud != nil {
		_ = h.aud.Close()
	}
}

func (h *Host) track(c *net.TCPConn) bool {
	h.connMu.Lock()
	defer h.connMu.Unlock()
	if h.closing.Load() {
		return false
	}
	h.conns[c] = struct{}{}
	return true
}

func (h *Host) release(c *net.TCPConn) {
	_ = c.Close()
	h.connMu.Lock()
	delete(h.conns, c)
	h.connMu.Unlock()
}

// Close stops admission, closes the current connection and releases the media
// ports. It joins the desktop handler before releasing Media Foundation. Call
// it from a worker rather than blocking the UI thread.
func (h *Host) Close() {
	h.closeOnce.Do(func() {
		h.closing.Store(true)
		h.SetEnabled(false)
		close(h.done)
		h.closeListeners()
		h.connMu.Lock()
		for c := range h.conns {
			_ = c.Close()
		}
		h.connMu.Unlock()
		h.workers.Wait()
		media.StopFoundation()
		hostRunning.Store(false)
	})
}
