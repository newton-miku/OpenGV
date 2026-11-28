package main

import (
	"context"
	"crypto/rand"
	"log"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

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

// desktopPunch is the controller half of the explicit punch. It keeps the
// mapping socket because the punched channel borrows it for the whole session.
type desktopPunch struct {
	mu      sync.Mutex
	link    *nat.SwitchLink
	mapping *nat.Mapping
	token   nat.ProbeKey
	status  string
}

func newDesktopPunch(link *nat.SwitchLink) *desktopPunch {
	return &desktopPunch{link: link}
}

func (p *desktopPunch) setStatus(text string) {
	p.mu.Lock()
	p.status = text
	p.mu.Unlock()
}

// Status reports the last punch decision; the session and the tests read it.
func (p *desktopPunch) Status() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.status
}

// start discovers this side's mapping and offers it. Any failure leaves the ICE
// transport in place, which is the whole point of making this optional.
func (p *desktopPunch) start(ctx context.Context, stun []string, send func(uint32, []byte) error) {
	var token nat.ProbeKey
	if _, err := rand.Read(token[:]); err != nil {
		p.setStatus("打洞：无法生成会话令牌")
		return
	}
	mapping, err := nat.DiscoverMapping(ctx, stun, 3*time.Second)
	if err != nil {
		p.setStatus("打洞：本端 STUN 映射失败，继续使用 ICE")
		log.Printf("打洞：本端 STUN 映射失败，继续使用 ICE：%v", err)
		return
	}
	p.mu.Lock()
	p.mapping, p.token = mapping, token
	p.mu.Unlock()
	// The channel borrows the socket, so it lives as long as the session.
	go func() {
		<-p.link.Done()
		mapping.Close()
	}()
	offer := host.FormatPunchOffer(token, stun, mapping.Endpoints())
	if err := send(proto.CtrlPunchOffer, proto.Blob([]byte(offer))); err != nil {
		p.setStatus("打洞：无法发送报价，继续使用 ICE")
		log.Printf("打洞：无法发送报价：%v", err)
		return
	}
	p.setStatus("打洞：已发送报价，等待对端地址")
}

// answer runs the controller side once the receiver publishes its endpoints.
func (p *desktopPunch) answer(ctx context.Context, text string) {
	endpoints := host.ParsePunchAnswer(text)
	if len(endpoints) == 0 {
		p.setStatus("打洞：对端未接受，继续使用 ICE")
		return
	}
	p.mu.Lock()
	mapping, token := p.mapping, p.token
	p.mu.Unlock()
	if mapping == nil {
		p.setStatus("打洞：本端没有可用映射，继续使用 ICE")
		return
	}
	ips, ports := nat.PunchTargets(endpoints)
	punchCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	result, err := nat.Punch(punchCtx, nat.PunchOptions{
		Token: token[:], RemoteIPs: ips, Ports: ports,
		Conns: []net.PacketConn{mapping.Conn}, Interval: 200 * time.Millisecond, Timeout: 6 * time.Second, RequireMutual: true,
	})
	if err != nil {
		p.setStatus("打洞未找到直连路径，继续使用 ICE")
		log.Printf("打洞：%v，继续使用 ICE", err)
		return
	}
	channel, err := nat.OpenDirectChannel(nat.DirectOptions{
		Context: ctx, Result: result, Key: token, Epoch: nat.EpochFromToken(token[:]),
		Controller: true, Keepalive: 2 * time.Second, Idle: 8 * time.Second,
	})
	if err != nil {
		p.setStatus("打洞：直连通道打开失败，继续使用 ICE")
		log.Printf("打洞：直连通道打开失败：%v", err)
		return
	}
	direct := nat.NewDirectPeer(channel, true, result.Local, result.Remote)
	if err := p.link.Swap(direct); err != nil {
		direct.Close()
		p.setStatus("打洞：会话已结束，未能切换")
		return
	}
	p.setStatus("打洞成功：桌面传输已切换到直连")
	log.Printf("打洞成功：%v -> %v，桌面传输已切换到直连", result.Local, result.Remote)
}
