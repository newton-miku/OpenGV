// Package webnative is the restricted LAN assistance client for the local Web UI.
// It does not start a receiver, discover peers, access the desktop, or run host tools.
package webnative

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"time"
	"unicode"

	"opengv/internal/proto"
)

var (
	errTarget    = errors.New("请输入单个局域网或回环 IPv4 地址和有效端口")
	errTransport = errors.New("连接已中断或超时，请检查被控端和网络")
	errProtocol  = errors.New("被控端协议不兼容或数据无效")
	errManual    = errors.New("被控端必须要求协助码并在本机手动确认本次连接")
	errBinding   = errors.New("被控端未提供有效的会话媒体绑定")
)

// NormalizeTarget accepts only numeric RFC 1918 or loopback IPv4. No DNS lookup,
// target list, discovery, or public/IPv6 fallback is performed.
func NormalizeTarget(target string) (string, error) {
	target = strings.TrimSpace(target)
	ep, err := netip.ParseAddrPort(target)
	if err != nil {
		ip, err := netip.ParseAddr(target)
		if err != nil {
			return "", errTarget
		}
		ep = netip.AddrPortFrom(ip, proto.PortCtrl)
	}
	ip := ep.Addr()
	if ep.Port() == 0 || !ip.Is4() || !(ip.IsLoopback() || ip.IsPrivate()) {
		return "", errTarget
	}
	return ep.String(), nil
}

// Info contains only the display parameters and a bounded, printable host label.
type Info struct {
	Peer               string
	Width, Height, FPS int
	Kbps               int // encoder target, not measured throughput
}

// Dial admits exactly one password- and consent-gated control connection.
// ctx covers dialing and negotiation (including the remote consent prompt).
// After Dial succeeds the caller owns the Session and must Pump or Close it.
func Dial(ctx context.Context, target string, password string, wait func()) (*Session, error) {
	s, err := dialApproved(ctx, target, password, wait)
	if err != nil {
		return nil, err
	}
	if err = s.startVideo(ctx, proto.Invite720p30); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// InviteSession has passed AuthWait and AuthOK, but has not selected a display
// or requested any pixels. Its single owner must call StartVideo once or Close.
type InviteSession struct {
	*Session
	started bool
}

func DialInvite(ctx context.Context, target, password string, wait func()) (*InviteSession, error) {
	s, err := dialApproved(ctx, target, password, wait)
	if err != nil {
		return nil, err
	}
	return &InviteSession{Session: s}, nil
}

func (s *InviteSession) StartVideo(ctx context.Context, tier proto.InviteVideoTier) error {
	if s.started || tier != proto.Invite720p30 && tier != proto.Invite1080p60 {
		return errProtocol
	}
	s.started = true
	return s.startVideo(ctx, tier)
}

func dialApproved(ctx context.Context, target, password string, wait func()) (*Session, error) {
	address, err := NormalizeTarget(target)
	if err != nil {
		return nil, err
	}
	if len(password) == 0 || len(password) > 63 {
		return nil, errors.New("请输入有效的协助码（最多 63 个字节）")
	}
	d := net.Dialer{Timeout: 8 * time.Second}
	ctrl, err := d.DialContext(ctx, "tcp4", address)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("无法连接被控端，请检查地址、端口及远程协助开关")
	}
	stop := context.AfterFunc(ctx, func() { _ = ctrl.Close() })
	s := &Session{ctrl: ctrl, done: make(chan struct{})}
	s.info.Peer = ctrl.RemoteAddr().(*net.TCPAddr).IP.String()
	err = authenticate(ctrl, password, wait)
	if !stop() || ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// The host's consent timeout is 60s. Never send any additional bytes while it
// waits, and never retry a password or fall back to an automatic-admission mode.
func authenticate(c net.Conn, password string, wait func()) error {
	if err := c.SetDeadline(time.Now().Add(12 * time.Second)); err != nil {
		return errTransport
	}
	if err := proto.WriteMsg(c, proto.CtrlHello, proto.U32(proto.ProtoVersion)); err != nil {
		return errTransport
	}
	for _, want := range [...]uint32{proto.AuthRequired, proto.AuthWait, proto.AuthOK} {
		if err := expectType(c, proto.CtrlAuthResult); err != nil {
			return err
		}
		code, err := proto.ReadType(c) // the result payload is one little-endian word
		if err != nil {
			return errTransport
		}
		if code != want {
			switch code {
			case proto.AuthBad:
				return errors.New("协助码错误")
			case proto.AuthLocked:
				return errors.New("被控端已关闭远程协助或正忙")
			case proto.AuthRejected:
				return errors.New("对方未同意本次连接")
			case proto.AuthRequired, proto.AuthWait, proto.AuthOK:
				return errManual
			default:
				return errProtocol
			}
		}
		switch code {
		case proto.AuthRequired:
			payload := proto.Blob([]byte(password))
			err := proto.WriteMsg(c, proto.CtrlAuthReq, payload)
			clear(payload)
			if err != nil {
				return errTransport
			}
		case proto.AuthWait:
			if err := c.SetDeadline(time.Now().Add(65 * time.Second)); err != nil {
				return errTransport
			}
			if wait != nil {
				wait()
			}
		}
	}
	return nil
}

func expectType(r io.Reader, want uint32) error {
	got, err := proto.ReadType(r)
	if err != nil {
		return errTransport
	}
	if got != want {
		return errProtocol
	}
	return nil
}

// Limit untrusted length words before allocation, preserving the distinction
// between an incompatible peer and an interrupted transport.
func limitedBlob(r io.Reader, limit uint32) ([]byte, error) {
	n, err := proto.ReadType(r)
	if err != nil {
		return nil, errTransport
	}
	if n > limit {
		return nil, errProtocol
	}
	b, err := proto.ReadN(r, int(n))
	if err != nil {
		return nil, errTransport
	}
	return b, nil
}

func (s *Session) startVideo(ctx context.Context, tier proto.InviteVideoTier) error {
	stop := context.AfterFunc(ctx, func() { _ = s.ctrl.Close() })
	err := s.negotiateVideo(tier)
	if !stop() || ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (s *Session) negotiateVideo(tier proto.InviteVideoTier) error {
	c := s.ctrl
	if err := c.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		return errTransport
	}
	// No persisted device ID, account, or optional native control capability.
	identity := []byte(`{"deviceName":"OpenGV Web","mediaBindingV1":true}`)
	if tier == proto.Invite1080p60 {
		identity = []byte(`{"deviceName":"OpenGV Web","mediaBindingV1":true,"invite1080p60":true}`)
	}
	if err := proto.WriteMsg(c, proto.CtrlClientInfo, proto.Blob(identity)); err != nil {
		return errTransport
	}
	typ, err := proto.ReadType(c)
	if err == nil && typ == proto.CtrlHostInfo {
		b, err := limitedBlob(c, 256)
		if err != nil {
			return err
		}
		if name := peerLabel(b); name != "" {
			s.info.Peer = name
		}
		typ, err = proto.ReadType(c)
		if err != nil {
			return errTransport
		}
	}
	if err != nil {
		return errTransport
	}
	if typ != proto.CtrlDisplayList {
		return errProtocol
	}
	count, err := proto.ReadType(c)
	if err != nil {
		return errTransport
	}
	if count == 0 {
		return errors.New("被控端没有可捕获的显示屏")
	}
	if count > 32 {
		return errProtocol
	}
	if _, err = io.CopyN(io.Discard, c, int64(count)*proto.DisplayDescSize); err != nil {
		return errTransport
	}
	if err := proto.WriteMsg(c, proto.CtrlSelectDisplay, proto.U32(0)); err != nil {
		return errTransport
	}
	if err := expectType(c, proto.CtrlServerInfo); err != nil {
		return err
	}
	raw, err := proto.ReadN(c, proto.ServerInfoSize)
	if err != nil {
		return errTransport
	}
	sv, err := proto.ParseServerInfo(raw)
	if err != nil || !proto.ValidNV12Dimensions(sv.Width, sv.Height) || sv.FPS == 0 || sv.FPS > 480 ||
		sv.VideoPort == 0 || sv.VideoPort > 65535 || sv.AudioPort == 0 || sv.AudioPort > 65535 || sv.VideoPort == sv.AudioPort {
		return errProtocol
	}
	s.info.Width, s.info.Height, s.info.FPS = int(sv.Width), int(sv.Height), int(sv.FPS)
	s.info.Kbps = int(sv.BitrateKbps)
	if err := expectType(c, proto.CtrlMediaBinding); err != nil {
		if errors.Is(err, errProtocol) {
			return errBinding
		}
		return err
	}
	b, err := proto.ReadN(c, proto.MediaBindingSize)
	if err != nil {
		return errTransport
	}
	s.binding, err = proto.ParseMediaBinding(b)
	if err != nil {
		return errBinding
	}
	if err := expectType(c, proto.CtrlVideoCodecData); err != nil {
		return err
	}
	config, err := limitedBlob(c, maxConfigBytes)
	if err != nil {
		return err
	}
	if !s.codec.configure(config) {
		return errProtocol
	}
	// Use the same local and remote interfaces as the admitted TCP connection.
	local := &net.UDPAddr{IP: c.LocalAddr().(*net.TCPAddr).IP}
	peer := c.RemoteAddr().(*net.TCPAddr).IP
	s.video, err = net.DialUDP("udp4", local, &net.UDPAddr{IP: peer, Port: int(sv.VideoPort)})
	if err != nil {
		return errTransport
	}
	s.audio, err = net.DialUDP("udp4", local, &net.UDPAddr{IP: peer, Port: int(sv.AudioPort)})
	if err != nil {
		return errTransport
	}
	_ = s.video.SetReadBuffer(4 << 20)
	// Only the registration is needed. Audio stays in the bounded OS socket buffer;
	// the Web controller never reads, decodes, stores or forwards audio samples.
	_ = s.audio.SetReadBuffer(32 << 10)
	if err := s.punch(); err != nil {
		return err
	}
	if err := c.SetDeadline(time.Time{}); err != nil {
		return errTransport
	}
	return nil
}

func peerLabel(b []byte) string {
	var name []rune
	for _, r := range string(b) {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || strings.ContainsRune(" .-_", r) {
			name = append(name, r)
			if len(name) == 64 {
				break
			}
		}
	}
	return strings.TrimSpace(string(name))
}
