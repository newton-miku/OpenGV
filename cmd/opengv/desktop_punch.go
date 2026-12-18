package main

import (
	"context"
	"crypto/rand"
	"errors"
	"log"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"

	"opengv/internal/host"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

// The punched path is opt-in. With -desktop-punch off this file never runs and
// the session is the ICE session that shipped before.
var (
	desktopPunchOn   atomic.Bool
	desktopPunchSTUN atomic.Value // []string
)

// setDesktopPunch turns the explicit punch path on for both roles of this
// process: the controller that offers and the receiver that answers.
func setDesktopPunch(on bool) {
	desktopPunchOn.Store(on)
	host.EnablePunch(on)
}

func desktopPunchEnabled() bool { return desktopPunchOn.Load() }

// setPunchSTUN remembers the STUN servers of the ICE configuration in use. A
// punch needs a STUN answer on the very socket that will carry the probes.
func setPunchSTUN(servers []string) {
	desktopPunchSTUN.Store(append([]string(nil), servers...))
}

// stunServersFrom keeps the STUN URLs of the ICE configuration: a punch that
// guessed its servers would discover a different mapping than the one it probes.
func stunServersFrom(options nat.ProbeOptions) []string {
	var out []string
	for _, server := range options.ICEServers {
		for _, raw := range server.URLs {
			if strings.HasPrefix(raw, "stun:") || strings.HasPrefix(raw, "stuns:") {
				out = append(out, raw)
			}
		}
	}
	return out
}

func punchSTUNServers() []string {
	if v, ok := desktopPunchSTUN.Load().([]string); ok {
		return v
	}
	return nil
}

// A single attempt per admitted connection. Only the ICE reader publishes a
// reply. Discovery, the wait for the reply and UDP I/O all run off that reader.
type desktopPunch struct {
	link *nat.SwitchLink
	once sync.Once

	mu     sync.Mutex
	reply  chan []netip.AddrPort
	status string
}

func newDesktopPunch(link *nat.SwitchLink) *desktopPunch {
	return &desktopPunch{link: link}
}

func (p *desktopPunch) setStatus(text string) {
	p.mu.Lock()
	p.status = text
	p.mu.Unlock()
}

func (p *desktopPunch) Status() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.status
}

func (p *desktopPunch) receive(ctx context.Context, text string, send func(uint32, []byte) error) {
	if text == host.PunchMediaReady {
		p.once.Do(func() { go p.start(ctx, punchSTUNServers(), send) })
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.reply != nil {
		p.reply <- host.ParsePunchAnswer(text) // buffered, consumed exactly once
		p.reply = nil
	}
}

func (p *desktopPunch) start(ctx context.Context, stun []string, send func(uint32, []byte) error) {
	if len(stun) == 0 {
		p.setStatus("打洞：本端 STUN 映射失败，继续使用 ICE")
		return
	}
	var token nat.ProbeKey
	if _, err := rand.Read(token[:]); err != nil {
		p.setStatus("打洞：无法生成会话令牌，继续使用 ICE")
		return
	}
	refused := errors.New("对端未接受")
	sendFailed := errors.New("无法发送报价")
	released, err := p.link.PunchMedia(ctx, stun, token, func(setup context.Context, local []netip.AddrPort) ([]netip.AddrPort, error) {
		reply := make(chan []netip.AddrPort, 1)
		p.mu.Lock()
		p.reply = reply
		p.status = "打洞：等待对端应答"
		p.mu.Unlock()
		defer func() {
			p.mu.Lock()
			p.reply = nil
			p.mu.Unlock()
		}()

		offer := host.FormatPunchOffer(token, stun, local)
		if send(proto.CtrlPunchOffer, proto.Blob([]byte(offer))) != nil {
			return nil, sendFailed
		}
		select {
		case <-setup.Done():
			return nil, setup.Err()
		case remote := <-reply:
			if len(remote) == 0 {
				return nil, refused
			}
			return remote, nil
		}
	})
	switch err {
	case nil:
		p.setStatus("打洞成功：音视频已直连，控制保留在 ICE")
		log.Printf("打洞成功，音视频已直连，控制保留在 ICE")
		<-released
		select {
		case <-p.link.Done():
			p.setStatus("打洞：会话已结束")
		default:
			p.setStatus("打洞：媒体直连已失效，已返回 ICE")
		}
	case nat.ErrMappingUnavailable:
		p.setStatus("打洞：本端 STUN 映射失败，继续使用 ICE")
	case sendFailed, refused:
		p.setStatus("打洞：" + err.Error() + "，继续使用 ICE")
	default:
		p.setStatus("打洞未建立媒体直连，继续使用 ICE")
	}
}
