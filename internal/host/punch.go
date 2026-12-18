package host

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync/atomic"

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

// v1 switches the entire session, including ordered control. A v1 receiver
// even treats an unfamiliar offer as a fatal control error. Advertise support
// after setup using the existing answer blob, which v1 ignores as a refusal.
// A new controller sends no offer until this exact announcement arrives.
const punchVersion = "v2"
const PunchMediaReady = punchVersion + " media-only"

func (s *session) announcePunchMedia() {
	if !PunchEnabled() {
		return
	}
	if _, ok := s.desktop.peer.(*nat.SwitchLink); ok {
		_ = s.send(proto.CtrlPunchAnswer, proto.Blob([]byte(PunchMediaReady)))
	}
}

// ParsePunchOffer accepts only the media-only protocol.
func ParsePunchOffer(text string) (token nat.ProbeKey, stun []string, endpoints []netip.AddrPort, err error) {
	fields := strings.Fields(text)
	if len(fields) != 4 || fields[0] != punchVersion {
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

// FormatPunchOffer renders the controller's offer for authenticated ICE control.
func FormatPunchOffer(token nat.ProbeKey, stun []string, endpoints []netip.AddrPort) string {
	servers := "-"
	if len(stun) != 0 {
		servers = strings.Join(stun, ",")
	}
	return fmt.Sprintf("%s %s %s %s", punchVersion, hex.EncodeToString(token[:]), servers, nat.FormatPunchEndpoints(endpoints))
}

// FormatPunchAnswer renders the receiver's mappings or a refusal.
func FormatPunchAnswer(endpoints []netip.AddrPort) string {
	text := nat.FormatPunchEndpoints(endpoints)
	if text == "" {
		text = "-"
	}
	return punchVersion + " " + text
}

// ParsePunchAnswer rejects v1 even if its mappings are usable.
func ParsePunchAnswer(text string) []netip.AddrPort {
	fields := strings.Fields(text)
	if len(fields) != 2 || fields[0] != punchVersion || fields[1] == "-" {
		return nil
	}
	endpoints := nat.ParsePunchEndpoints(fields[1])
	if len(endpoints) == 0 {
		return nil
	}
	return endpoints
}

func (s *session) punchOffer(text string) error {
	if !PunchEnabled() || strings.HasPrefix(text, "v1 ") {
		// No mapping, socket or positive answer for a legacy whole-link swap.
		return nil
	}
	token, stun, remote, err := ParsePunchOffer(text)
	if err != nil {
		return err
	}
	if s.desktop == nil {
		return errors.New("公网会话没有可切换的传输")
	}
	link, ok := s.desktop.peer.(*nat.SwitchLink)
	if !ok {
		return errors.New("公网会话没有可切换的传输")
	}
	s.desktop.punchOnce.Do(func() {
		go func() {
			answer := func(local []netip.AddrPort) error {
				return s.send(proto.CtrlPunchAnswer, proto.Blob([]byte(FormatPunchAnswer(local))))
			}
			_, err := link.PunchMedia(s.desktop.ctx, stun, token, func(_ context.Context, local []netip.AddrPort) ([]netip.AddrPort, error) {
				return remote, answer(local)
			})
			if errors.Is(err, nat.ErrMappingUnavailable) {
				_ = answer(nil)
			}
			if err != nil {
				log.Printf("打洞未建立媒体直连，继续使用 ICE")
				return
			}
			log.Printf("打洞成功，音视频已直连，控制保留在 ICE")
		}()
	})
	return nil
}
