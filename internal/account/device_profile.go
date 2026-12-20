package account

import (
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// DeviceProfile is the client's optional diagnostic snapshot, not proof of
// identity or authority. UUID is independent of all enrollment/session keys.
// Physical memory is total installed/available-to-the-OS memory, in MiB.
type DeviceProfile struct {
	Type        string `json:"type,omitempty"`
	OS          string `json:"os,omitempty"`
	OSVersion   string `json:"osVersion,omitempty"`
	UUID        string `json:"uuid,omitempty"`
	Motherboard string `json:"motherboard,omitempty"`
	CPU         string `json:"cpu,omitempty"`
	GPU         string `json:"gpu,omitempty"`
	NICMAC      string `json:"nicMAC,omitempty"`
	MemoryMiB   uint64 `json:"memoryMiB,omitempty"`
}

var ErrProfileUnavailable = errors.New("当前账户服务尚未支持设备档案")

const (
	profileTextBytes         = 128
	maxProfileRequest        = 4 << 10
	minProfileChangeInterval = 20 * time.Second
)

func (p DeviceProfile) normalized() (DeviceProfile, bool) {
	for _, field := range []*string{&p.Type, &p.OS, &p.OSVersion, &p.Motherboard, &p.CPU, &p.GPU} {
		v := strings.TrimSpace(*field)
		if len(v) > profileTextBytes || !utf8.ValidString(v) || strings.IndexFunc(v, func(r rune) bool {
			return unicode.IsControl(r) || unicode.In(r, unicode.Cf)
		}) >= 0 {
			return DeviceProfile{}, false
		}
		*field = v
	}
	p.Type = strings.ToLower(p.Type)
	switch p.Type {
	case "", "desktop", "laptop", "server", "tablet", "phone", "vm", "other":
	default:
		return DeviceProfile{}, false
	}
	p.UUID = strings.ToLower(strings.TrimSpace(p.UUID))
	if u := p.UUID; u != "" {
		if len(u) != 36 || u[8] != '-' || u[13] != '-' || u[18] != '-' || u[23] != '-' {
			return DeviceProfile{}, false
		}
		b, err := hex.DecodeString(strings.ReplaceAll(u, "-", ""))
		if err != nil || len(b) != 16 || u == "00000000-0000-0000-0000-000000000000" || u == "ffffffff-ffff-ffff-ffff-ffffffffffff" {
			return DeviceProfile{}, false
		}
	}
	p.NICMAC = strings.TrimSpace(p.NICMAC)
	if p.NICMAC != "" {
		mac, err := net.ParseMAC(p.NICMAC)
		if err != nil || len(mac) != 6 || mac[0]&1 != 0 || mac.String() == "00:00:00:00:00:00" {
			return DeviceProfile{}, false
		}
		p.NICMAC = mac.String()
	}
	if p.MemoryMiB > 1<<30 || p == (DeviceProfile{}) { // 1 PiB physical RAM ceiling
		return DeviceProfile{}, false
	}
	return p, true
}

// Stored by value or by immutable pointer owned by one existing enrollment
// or guest binding. Never serialize this record into the directory. Only the
// opted-in account device's separate, allowlisted projection may appear there.
type deviceInventory struct {
	Profile      *DeviceProfile `json:"profile,omitempty"`
	ReportedAt   int64          `json:"reportedAt,omitempty"`   // Unix seconds of last accepted changed snapshot
	LastActiveIP string         `json:"lastActiveIP,omitempty"` // obtained from a real heartbeat, never from JSON
}

func (d deviceInventory) valid() bool {
	if d.LastActiveIP != "" {
		ip, err := netip.ParseAddr(d.LastActiveIP)
		if err != nil || !profileSourceIP(ip) || ip.Unmap().String() != d.LastActiveIP {
			return false
		}
	}
	if d.Profile == nil {
		return d.ReportedAt == 0 && d.LastActiveIP != ""
	}
	p, ok := d.Profile.normalized()
	return ok && p == *d.Profile && d.ReportedAt > 0 && d.ReportedAt <= 253402300799
}

func (d deviceInventory) withProfile(p DeviceProfile, now time.Time) (deviceInventory, error) {
	if d.Profile != nil {
		if *d.Profile == p {
			return d, nil // repeated reports do not rewrite the store
		}
		if now.Unix() >= d.ReportedAt && now.Unix()-d.ReportedAt < int64(minProfileChangeInterval/time.Second) {
			return d, ErrBusy
		}
	}
	d.Profile, d.ReportedAt = &p, now.Unix()
	return d, nil
}

func inventoryValue(p *deviceInventory) deviceInventory {
	if p == nil {
		return deviceInventory{}
	}
	return *p
}
