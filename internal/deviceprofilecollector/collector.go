// Package deviceprofilecollector samples the local machine only for an explicit
// profile-sharing request. No probe runs at startup, login or lease renewal.
package deviceprofilecollector

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"opengv/internal/account"
)

const collectionLimit = 2 * time.Second

// Each probe owns its output fields. At most one native call per source can
// remain outstanding, even if a driver or redirected config directory hangs.
type sample func(*account.DeviceProfile)
type probe struct {
	read func(context.Context) sample
	busy atomic.Bool
}

var localProbes = append(platformProbes(),
	&probe{read: func(ctx context.Context) sample {
		interfaces, _ := net.Interfaces()
		mac := firstMAC(interfaces)
		return func(p *account.DeviceProfile) { p.NICMAC = mac }
	}},
	&probe{read: func(ctx context.Context) sample {
		var id string
		if dir, err := os.UserConfigDir(); err == nil && dir != "" {
			id = profileUUID(ctx, filepath.Join(dir, "OpenGV"))
		}
		return func(p *account.DeviceProfile) { p.UUID = id }
	}},
)

// Collect returns completed facts only. A timed-out probe produces no guessed
// value. A caller cancelling the *share* must also skip sending the result.
func Collect(ctx context.Context) account.DeviceProfile {
	ctx, cancel := context.WithTimeout(ctx, collectionLimit)
	defer cancel()
	return collect(ctx, runtime.GOOS, localProbes)
}

func collect(ctx context.Context, osName string, probes []*probe) account.DeviceProfile {
	var p account.DeviceProfile
	if ctx.Err() != nil {
		return p
	}
	p.OS = description(osName)
	ready := make(chan sample, len(probes))
	pending := 0
	for _, s := range probes {
		if !s.busy.CompareAndSwap(false, true) {
			continue
		}
		pending++
		go func() {
			var result sample
			if ctx.Err() == nil {
				result = s.read(ctx)
			}
			s.busy.Store(false)
			ready <- result // buffered; returning a partial snapshot never strands a sender
		}()
	}
	for pending > 0 {
		select {
		case result := <-ready:
			if result != nil {
				result(&p)
			}
			pending--
		case <-ctx.Done():
			// Include results that were already ready at the deadline.
			for {
				select {
				case result := <-ready:
					if result != nil {
						result(&p)
					}
				default:
					return p
				}
			}
		}
	}
	return p
}

func description(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, " "))
	s = strings.Join(strings.Fields(s), " ")
	const maxBytes = 128
	if len(s) > maxBytes {
		n := maxBytes
		for !utf8.RuneStart(s[n]) {
			n--
		}
		s = strings.TrimSpace(s[:n])
	}
	return s
}

// Prefer an up Ethernet-style broadcast adapter, then the lowest index. Do
// not publish addresses, interface names, multiple MACs or loopback/tunnels.
func firstMAC(interfaces []net.Interface) string {
	var chosen *net.Interface
	for i := range interfaces {
		it := &interfaces[i]
		mac := it.HardwareAddr
		if it.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 || it.Flags&net.FlagBroadcast == 0 ||
			len(mac) != 6 || mac[0]&1 != 0 || (mac[0]|mac[1]|mac[2]|mac[3]|mac[4]|mac[5]) == 0 {
			continue
		}
		if chosen == nil || (it.Flags&net.FlagUp) > (chosen.Flags&net.FlagUp) ||
			(it.Flags&net.FlagUp == chosen.Flags&net.FlagUp && it.Index < chosen.Index) {
			chosen = it
		}
	}
	if chosen == nil {
		return ""
	}
	return chosen.HardwareAddr.String()
}
