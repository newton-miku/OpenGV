package host

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"time"

	"opengv/internal/nat"
	"opengv/internal/proto"
)

// The punched path is opt-in on both ends. Without EnablePunch a receiver never
// advertises a mapping and never answers an offer, so the default session is
// exactly the ICE session that shipped before.
var punchEnabled atomic.Bool

// EnablePunch switches the explicit hole-punch path on or off.
func EnablePunch(on bool) { punchEnabled.Store(on) }

// PunchEnabled reports whether offers are answered.
func PunchEnabled() bool { return punchEnabled.Load() }

const (
	punchDiscover  = 3 * time.Second
	punchInterval  = 200 * time.Millisecond
	punchTimeout   = 6 * time.Second
	punchSession   = 25 * time.Second
	punchKeepalive = 2 * time.Second
	punchIdle      = 8 * time.Second
)

// linkSwapper replaces the transport of a live desktop session; *nat.SwitchLink
// implements it.
type linkSwapper interface {
	Swap(nat.DesktopLink) error
}

// punchOffer is the controller's proposal: the session token, the STUN servers
// it trusts and the endpoints it can be reached at. It travels inside the
// authenticated desktop control channel.
type punchOffer struct {
	token     nat.ProbeKey
	stun      []string
	endpoints []netip.AddrPort
}

// ParsePunchOffer reads the text form produced by FormatPunchOffer.
func ParsePunchOffer(text string) (token nat.ProbeKey, stun []string, endpoints []netip.AddrPort, err error) {
	fields := strings.Fields(text)
	if len(fields) != 4 || fields[0] != "v1" {
		return token, nil, nil, errors.New("打洞报价格式无效")
	}
	raw, decodeErr := hex.DecodeString(fields[1])
	if decodeErr != nil || len(raw) != len(nat.ProbeKey{}) {
		return token, nil, nil, errors.New("打洞报价缺少 32 字节会话令牌")
	}
	copy(token[:], raw)
	if fields[2] != "-" {
		stun = strings.Split(fields[2], ",")
	}
	endpoints = nat.ParsePunchEndpoints(fields[3])
	if len(endpoints) == 0 {
		return token, nil, nil, errors.New("打洞报价没有可用地址")
	}
	return token, stun, endpoints, nil
}

// FormatPunchOffer renders an offer. STUN servers may be absent ("-") when the
// controller only has a local mapping.
func FormatPunchOffer(token nat.ProbeKey, stun []string, endpoints []netip.AddrPort) string {
	servers := "-"
	if len(stun) != 0 {
		servers = strings.Join(stun, ",")
	}
	return fmt.Sprintf("v1 %s %s %s", hex.EncodeToString(token[:]), servers, nat.FormatPunchEndpoints(endpoints))
}

// FormatPunchAnswer renders the receiver's endpoints, or "v1 -" when it could
// not learn a mapping and the session stays on ICE.
func FormatPunchAnswer(endpoints []netip.AddrPort) string {
	text := nat.FormatPunchEndpoints(endpoints)
	if text == "" {
		return "v1 -"
	}
	return "v1 " + text
}

// ParsePunchAnswer reads an answer; a refusal or malformed text yields nil.
func ParsePunchAnswer(text string) []netip.AddrPort {
	fields := strings.Fields(text)
	if len(fields) != 2 || fields[0] != "v1" || fields[1] == "-" {
		return nil
	}
	return nat.ParsePunchEndpoints(fields[1])
}

// punchOffer starts the receiver side of the punch. It returns as soon as the
// work is scheduled; a failure leaves the ICE transport in place.
func (s *session) punchOffer(text string) error {
	if !punchEnabled.Load() {
		return nil
	}
	token, stun, endpoints, err := ParsePunchOffer(text)
	if err != nil {
		return err
	}
	if s.desktop == nil || s.desktop.switcher == nil {
		return errors.New("公网会话没有可切换的传输")
	}
	go s.runPunch(punchOffer{token: token, stun: stun, endpoints: endpoints})
	return nil
}

func (s *session) runPunch(offer punchOffer) {
	ctx, cancel := context.WithTimeout(s.desktop.ctx, punchSession)
	defer cancel()
	mapping, err := nat.DiscoverMapping(ctx, offer.stun, punchDiscover)
	if err != nil {
		log.Printf("打洞：本端 STUN 映射失败，继续使用 ICE：%v", err)
		_ = s.send(proto.CtrlPunchAnswer, proto.Blob([]byte("v1 -")))
		return
	}
	if err := s.send(proto.CtrlPunchAnswer, proto.Blob([]byte(FormatPunchAnswer(mapping.Endpoints())))); err != nil {
		mapping.Close()
		return
	}
	ips, ports := nat.PunchTargets(offer.endpoints)
	result, err := nat.Punch(ctx, nat.PunchOptions{
		Token: offer.token[:], RemoteIPs: ips, Ports: ports,
		Conns: []net.PacketConn{mapping.Conn}, Interval: punchInterval, Timeout: punchTimeout, RequireMutual: true,
	})
	if err != nil {
		mapping.Close()
		log.Printf("打洞：%v，继续使用 ICE", err)
		return
	}
	// The channel must outlive the punch window: it is the session transport now.
	channel, err := nat.OpenDirectChannel(nat.DirectOptions{
		Context: s.desktop.ctx, Result: result, Key: offer.token, Epoch: nat.EpochFromToken(offer.token[:]),
		Controller: false, Keepalive: punchKeepalive, Idle: punchIdle,
	})
	if err != nil {
		mapping.Close()
		log.Printf("打洞：直连通道打开失败，继续使用 ICE：%v", err)
		return
	}
	direct := nat.NewDirectPeer(channel, false, result.Local, result.Remote)
	if err := s.desktop.switcher.Swap(direct); err != nil {
		direct.Close()
		mapping.Close()
		return
	}
	// The punched channel borrows the socket, so it has to outlive the swap.
	s.desktop.holdPunch(mapping)
	log.Printf("打洞成功：%v -> %v，桌面传输已切换到直连", result.Local, result.Remote)
}
