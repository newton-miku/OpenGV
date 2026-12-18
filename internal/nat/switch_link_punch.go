package nat

import (
	"context"
	"net"
	"net/netip"
	"sync"
	"time"
)

// The channel borrows the socket, including its probe reader. Keep both
// owned by the same media generation, even across a close during installation.
type punchedMedia struct {
	*DirectPeer
	release func()
}

func (m *punchedMedia) Close() {
	m.DirectPeer.Close() // joins channel writes before releasing the socket
	m.release()
}

// Mutual probes can finish on just one side or select different tuples.
// Keep streaming on ICE until the encrypted channel's own keepalive has
// made a round trip. No application control ever goes on this channel.
func waitPunchMedia(ctx context.Context, channel *DirectChannel) error {
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-channel.ctx.Done():
			return context.Cause(channel.ctx)
		case <-tick.C:
			if channel.Stats().RTT > 0 {
				return nil
			}
		}
	}
}

// PunchMedia runs off the ICE control reader. exchange signals local mappings
// and returns the other side's mappings over that authenticated control path.
// The returned channel closes once the installed socket has been released.
func (s *SwitchLink) PunchMedia(ctx context.Context, stun []string, key ProbeKey,
	exchange func(context.Context, []netip.AddrPort) ([]netip.AddrPort, error),
) (<-chan struct{}, error) {
	s.mu.RLock()
	base := s.pumpCtx
	s.mu.RUnlock()
	if base.Err() != nil {
		return nil, ErrDesktopClosed
	}
	setup, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	stop := context.AfterFunc(base, cancel)
	defer stop()

	mapping, err := DiscoverMapping(setup, stun, 3*time.Second)
	if err != nil {
		return nil, err
	}
	// The wildcard used to bind a UDP socket is not a local candidate.
	local := mapping.Endpoints()
	if mapping.Local.Addr().IsUnspecified() {
		local = local[:1] // DiscoverMapping always returns the observed mapping first
	}
	remote, err := exchange(setup, local)
	if err != nil {
		mapping.Close()
		return nil, err
	}
	ips, ports := PunchTargets(remote)
	result, err := Punch(setup, PunchOptions{
		Token: key[:], RemoteIPs: ips, Ports: ports, Conns: []net.PacketConn{mapping.Conn},
		Interval: 200 * time.Millisecond, Timeout: 6 * time.Second, RequireMutual: true,
	})
	if err != nil {
		mapping.Close()
		return nil, err
	}
	// The channel must outlive the bounded setup phase.
	channel, err := OpenDirectChannel(DirectOptions{
		Context: ctx, Result: result, Key: key, Epoch: EpochFromToken(key[:]),
		Controller: s.controller, Keepalive: 2 * time.Second, Idle: 8 * time.Second,
	})
	if err != nil {
		mapping.Close()
		return nil, err
	}
	if err := waitPunchMedia(setup, channel); err != nil {
		_ = channel.Close()
		mapping.Close()
		return nil, err
	}
	released := make(chan struct{})
	media := &punchedMedia{
		DirectPeer: NewDirectPeer(channel, s.controller, result.Local, result.Remote),
		release: sync.OnceFunc(func() {
			mapping.Close()
			close(released)
		}),
	}
	if err := s.swapMedia(media, base); err != nil {
		return nil, err // swapMedia also owns rejected candidates
	}
	return released, nil
}
