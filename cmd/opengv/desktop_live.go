package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"time"

	"opengv/internal/account"
	"opengv/internal/desktopui"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

// The typed route is separate from LAN negotiation. The authenticated
// invitation, rather than self-reported metadata, supplies the displayed ID.
func playAccountDesktop(ctx context.Context, api *account.Client, token string, grant account.DesktopInvitation, peer *nat.DesktopPeer, p *livePresenter, input *liveInputQueue, probe *sessionDecoderProbe) error {
	setup, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	neg, err := negotiateAccountDesktop(setup, peer)
	if err != nil {
		return &desktopSetupFailure{sessionEndMediaSetupFailed, fmt.Errorf("协商公网桌面：%w", err)}
	}
	cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	neg.peerName = grant.Receiver.Name
	conn := accountDesktopConnection(desktopRouteSnapshot(peer))
	if peer.DirectOnly() {
		conn.ICEPolicy = "仅直连（禁用 TURN）"
	}
	conn.DeviceID = grant.Receiver.ID
	transport := nat.DesktopLink(peer)
	// Wait for a compatible receiver before offering a media-only path.
	var punch *desktopPunch
	if desktopPunchEnabled() {
		switched := nat.NewSwitchLink(peer, true)
		transport = switched
		punch = newDesktopPunch(switched)
	}
	link := &liveLink{desktop: transport, presenter: p, input: input, punch: punch, publicProbe: probe}
	return link.play(ctx, neg, conn, transport.Close, desktopPresenceObserver(api, token, grant),
		transport.ReadVideoFragment, transport.ReadAudioPacket)
}

// A view-only link can report its local route without gaining a control path.
type liveRouteSource interface {
	Route() (nat.ProbeResult, error)
}

// Route observation is independent of admission and media startup. A missing
// snapshot must not hide the first-frame diagnostic or gate an admitted link.
func desktopRouteSnapshot(peer liveRouteSource) nat.ProbeResult {
	route, err := peer.Route()
	if err != nil {
		return nat.ProbeResult{}
	}
	return route
}

func accountDesktopConnection(route nat.ProbeResult) desktopui.SessionConnection {
	conn := desktopui.SessionConnection{Encryption: "DTLS", Encrypted: true}
	setAccountDesktopRoute(&conn, route)
	return conn
}

// Replace only the locally observed path, never peer identity or metadata.
func setAccountDesktopRoute(conn *desktopui.SessionConnection, route nat.ProbeResult) {
	conn.Transport, conn.ICEPair, conn.IPVersion, conn.PathEvidence = desktopui.SessionTransportUnavailable, "", "", ""
	local, remote := route.LocalCandidate, route.RemoteCandidate
	if !knownDesktopCandidate(local) || !knownDesktopCandidate(remote) {
		return
	}
	relay := local == "relay" || remote == "relay"
	switch {
	case route.Route == "relay" && relay:
		conn.Transport, conn.PathEvidence = "UDP relay", "TURN 中继"
	case route.Route == "direct" && !relay:
		hostPair := local == "host" && remote == "host"
		conn.Transport = "UDP P2P"
		if hostPair {
			conn.Transport = "ICE 直连"
		}
		switch route.AddressFamily {
		case "IPv4":
			if hostPair {
				conn.PathEvidence = "IPv4 主机候选直连"
			} else {
				// A selected srflx/prflx is candidate evidence; the UI cannot tell
				// whether the two machines actually use different physical networks.
				conn.PathEvidence = "IPv4 反射候选直连"
			}
		case "IPv6":
			conn.PathEvidence = "IPv6 直连"
		default:
			conn.PathEvidence = "非中继直连"
		}
	default:
		return // No consistent nominated pair to report.
	}
	conn.ICEPair = local + " / " + remote
	switch route.AddressFamily {
	case "IPv4", "IPv6":
		conn.IPVersion = route.AddressFamily
	case "mixed":
		conn.IPVersion = "IPv4 / IPv6"
	}
}

func knownDesktopCandidate(kind string) bool {
	switch kind {
	case "host", "srflx", "prflx", "relay":
		return true
	default:
		return false
	}
}

func negotiateAccountDesktop(ctx context.Context, peer *nat.DesktopPeer) (out sessionNegotiated, err error) {
	expect := func(typ uint32) ([]byte, error) {
		m, err := peer.ReadControl(ctx)
		if err != nil {
			return nil, err
		}
		if m.Type != typ {
			return nil, fmt.Errorf("收到公网消息 %d，预期 %d", m.Type, typ)
		}
		return m.Payload, nil
	}
	if _, err = expect(proto.CtrlHostInfo); err != nil {
		return out, err
	}
	body, err := expect(proto.CtrlDisplayList)
	if err != nil {
		return out, err
	}
	out.displays, err = proto.ParseDisplayList(body)
	if err != nil {
		return out, err
	}
	for i, d := range out.displays {
		if d.Primary != 0 {
			out.displayIndex = i
			break
		}
	}
	if err = peer.WriteControl(ctx, proto.CtrlSelectDisplay, proto.U32(uint32(out.displayIndex))); err != nil {
		return out, err
	}
	body, err = expect(proto.CtrlServerInfo)
	if err != nil {
		return out, err
	}
	out.server, err = proto.ParseServerInfo(body)
	if err != nil {
		return out, err
	}
	s := out.server
	if _, ok := sessionNV12Size(int(s.Width), int(s.Height)); !ok || s.FPS == 0 || s.FPS > 480 {
		return out, fmt.Errorf("不支持的视频参数：%d × %d @ %d fps", s.Width, s.Height, s.FPS)
	}
	_, err = expect(proto.CtrlVideoCodecData)
	return out, err
}

// The host only accepts the first reply. Do not fix an entire public session
// to AVC because ICE connected faster than the local driver could start.
// Both the control reader and AVC playback continue while we wait.
func (l *liveLink) answerPublicOffer(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-l.publicOffer:
	}
	return l.publicProbe.connect(ctx, l.replyPublicVideo)
}

func (l *liveLink) applyDesktopPeerInfo(b []byte) error {
	if !l.applyPeerInfo(b) || l.publicVideo.Load() != 0 {
		return nil
	}
	if l.publicOffer != nil {
		select {
		case l.publicOffer <- struct{}{}:
		default: // duplicate report while probing
		}
		return nil
	}
	return l.replyPublicVideo(l.codecMask)
}

func (l *liveLink) replyPublicVideo(mask byte) error {
	mask &= proto.HEVC | proto.AV1
	// Publish opt-in under the writer lock so an immediate decoder failure
	// cannot put CtrlVideoAVC ahead of our reply. No presenter lock during IO.
	return l.sendWhen(proto.CtrlClientInfo, proto.PublicVideoReply(mask), func() bool {
		p := l.presenter
		p.mu.Lock()
		defer p.mu.Unlock()
		return !p.closed && !p.model.ended && p.model.quality.authorized &&
			l.desktopCtx != nil && l.desktopCtx.Err() == nil &&
			l.publicVideo.CompareAndSwap(0, 1+uint32(mask))
	})
}

func (l *liveLink) negotiatedCodecs() byte {
	if l.desktop == nil {
		return l.codecMask
	}
	if reply := l.publicVideo.Load(); reply != 0 {
		return byte(reply - 1)
	}
	return 0
}

func (l *liveLink) readDesktopControl(ctx context.Context) error {
	var apps proto.AppWindowAssembler
	for {
		m, err := l.desktop.ReadControl(ctx)
		if err != nil {
			return fmt.Errorf("公网控制链路已断开：%w", err)
		}
		switch m.Type {
		case proto.CtrlPong:
			l.pong(time.Now())
		case proto.CtrlPeerInfo:
			if err := l.applyDesktopPeerInfo(m.Payload[4:]); err != nil { // validated by the typed peer
				return err
			}
		case proto.CtrlQualityResult:
			if err := l.applyQualityResult(m.Payload); err != nil {
				return err
			}
		case proto.CtrlQualityApplied:
			if err := l.applySettingsResult(m.Payload); err != nil {
				return err
			}
		case proto.CtrlAppWindowPart:
			if l.presenter.apps == nil || l.watchOnly || l.videoOnly {
				return fmt.Errorf("当前会话不支持独立窗口")
			}
			typ, data, err := apps.Push(m.Payload)
			if err != nil {
				return err
			}
			if data != nil {
				if err := l.presenter.apps.deliverReply(typ, data); err != nil {
					return err
				}
			}
		case proto.CtrlDisplaySwitched:
			if err := l.applyDisplayResult(m.Payload); err != nil {
				return err
			}
		case proto.CtrlClipText:
			// The typed transport keeps the 4-byte blob prefix on both paths.
			if len(m.Payload) < 4 {
				return fmt.Errorf("公网会话收到截断的剪贴板消息")
			}
			l.remoteClipboard(string(m.Payload[4:]))
		case proto.CtrlPrivacyOK:
			if len(m.Payload) != 8 {
				return fmt.Errorf("公网会话收到无效隐私确认")
			}
			on := binary.LittleEndian.Uint32(m.Payload[4:]) != 0
			l.presenter.update(func(mm *liveSessionModel) { mm.privacy = on })
		case proto.CtrlSASResult:
			if len(m.Payload) != 4 {
				return fmt.Errorf("公网会话收到无效安全按键结果")
			}
			l.sasNotice(binary.LittleEndian.Uint32(m.Payload) != 0)
		case proto.CtrlPowerResult:
			if len(m.Payload) != 4 {
				return fmt.Errorf("公网会话收到无效电源结果")
			}
			l.powerNotice(binary.LittleEndian.Uint32(m.Payload) != 0)
		case proto.CtrlPunchAnswer:
			if len(m.Payload) < 4 {
				return fmt.Errorf("公网会话收到截断的打洞应答")
			}
			if l.punch != nil {
				l.punch.receive(ctx, string(m.Payload[4:]), l.send)
			}
		case proto.CtrlTerminalMux, proto.CtrlTerminalData, proto.CtrlTerminalClose, proto.CtrlPortMapData,
			proto.CtrlPortMapClose, proto.CtrlPortMapResult, proto.CtrlSvcData:
			if len(m.Payload) < 4 {
				return fmt.Errorf("公网会话收到截断的工具消息 %d", m.Type)
			}
			if err := l.handleTool(m.Type, m.Payload[4:]); err != nil {
				return err
			}
		default:
			return fmt.Errorf("公网会话收到意外控制消息：%d", m.Type)
		}
	}
}
