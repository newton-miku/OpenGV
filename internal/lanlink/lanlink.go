// Package lanlink carries the phone-side LAN direct connection: one
// password-authenticated TCP control connection plus the two UDP media sockets
// whose ports the host announced. It speaks exactly the protocol implemented in
// cmd/opengv/session_transport.go, packaged so the mobile client can own its
// own transport instead of the desktop UI.
//
// A Link is a controller: it reads video fragments and audio packets and writes
// control messages. It never sends media, forwards ports, or transfers files.
package lanlink

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"opengv/internal/desktopcore"
	"opengv/internal/proto"
)

const (
	// MaxPasswordLen and MaxIdentityLen bound what one handshake may send.
	MaxPasswordLen = 63
	MaxIdentityLen = 8192

	dialTimeout    = 8 * time.Second
	helloTimeout   = 12 * time.Second
	sessionTimeout = 20 * time.Second
	consentTimeout = 65 * time.Second

	mediaReadBuffer = 8 << 20
	maxDatagram     = 65536
)

// Sentinel errors. The mobile client picks its own wording with errors.Is; every
// Dial failure wraps exactly one of them, except a cancelled context, which is
// reported as the cancellation itself.
var (
	// ErrAuth reports a wrong or unusable access password.
	ErrAuth = errors.New("lanlink: 访问密码错误或认证被拒绝")
	// ErrUnreachable reports an address or network that answered nothing.
	ErrUnreachable = errors.New("lanlink: 无法连接到局域网地址")
	// ErrRefused reports a host that declined or cancelled this connection.
	ErrRefused = errors.New("lanlink: 对方拒绝或取消了本次连接")
	// ErrIncompatible reports a peer this client cannot talk to or display.
	ErrIncompatible = errors.New("lanlink: 对方协议或媒体参数不兼容")
	// ErrNoDisplay is the specific incompatible host: it has nothing to show.
	ErrNoDisplay = fmt.Errorf("%w: 对方没有可用的显示屏", ErrIncompatible)
)

// Options configures one direct LAN connection.
type Options struct {
	// Addr is the host endpoint: "192.168.1.5", "192.168.1.5:47000" or
	// "[fe80::1]:47000". A missing port becomes proto.PortCtrl.
	Addr string
	// Password is the host's access password; empty only works when the host
	// does not require one.
	Password string
	// Identity is the controller's JSON peer description. An empty value still
	// sends CtrlClientInfo with an empty body, because the host reads this
	// message as part of its fixed framing.
	Identity []byte
	// WatchOnly asks for a view-only session: no input, clipboard or tools.
	WatchOnly bool
	// OnWait is called once when the host asks for manual consent.
	OnWait func()
}

// ParseAddr normalizes a LAN endpoint. A missing port becomes the control port
// every host listens on, so a user may type just the address.
func ParseAddr(raw string) (string, error) {
	addr := strings.TrimSpace(raw)
	if addr == "" {
		return "", fmt.Errorf("%w: 请输入局域网地址", ErrUnreachable)
	}
	if strings.ContainsAny(addr, " \t\r\n") {
		return "", fmt.Errorf("%w: 地址不能包含空白：%q", ErrUnreachable, addr)
	}
	if strings.ContainsAny(addr, "/?#@") {
		return "", fmt.Errorf("%w: 地址格式无效：%q", ErrUnreachable, addr)
	}
	if host, port, err := net.SplitHostPort(addr); err == nil {
		if err := checkHost(host); err != nil {
			return "", err
		}
		if port == "" {
			return "", fmt.Errorf("%w: 地址缺少端口：%q", ErrUnreachable, addr)
		}
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("%w: 端口无效：%q", ErrUnreachable, port)
		}
		return net.JoinHostPort(host, port), nil
	}
	// No port was parsed. Brackets are optional around a bare IPv6 literal.
	host := strings.TrimSuffix(strings.TrimPrefix(addr, "["), "]")
	if err := checkHost(host); err != nil {
		return "", err
	}
	return net.JoinHostPort(host, strconv.Itoa(proto.PortCtrl)), nil
}

// checkHost accepts a hostname, an IPv4 literal or an IPv6 literal. A colon only
// survives in a well-formed IPv6 literal, so "host:port:junk" cannot slip
// through the missing-port fallback.
func checkHost(host string) error {
	if host == "" {
		return fmt.Errorf("%w: 地址缺少主机名", ErrUnreachable)
	}
	if strings.Contains(host, ":") {
		if ip := net.ParseIP(host); ip == nil || ip.To4() != nil {
			return fmt.Errorf("%w: 地址格式无效：%q", ErrUnreachable, host)
		}
		return nil
	}
	for _, r := range host {
		ok := r == '.' || r == '-' || r == '_' ||
			(r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		if !ok {
			return fmt.Errorf("%w: 地址格式无效：%q", ErrUnreachable, host)
		}
	}
	return nil
}

// negotiated is what the handshake learned. It becomes the link's immutable
// setup, exactly as the desktop client keeps its own negotiation result.
type negotiated struct {
	peerName     string
	displayIndex int
	displays     []proto.DisplayDesc
	server       proto.ServerInfo
	mediaBinding proto.MediaBinding
	codecData    []byte
}

// Dial establishes the control connection, authenticates, negotiates media and
// opens the two media sockets. The returned link owns every socket and must be
// closed by the caller.
func Dial(ctx context.Context, opts Options) (*Link, error) {
	if ctx == nil {
		return nil, fmt.Errorf("%w: 缺少连接上下文", ErrUnreachable)
	}
	addr, err := ParseAddr(opts.Addr)
	if err != nil {
		return nil, err
	}
	if len(opts.Password) > MaxPasswordLen || len(opts.Identity) > MaxIdentityLen {
		return nil, fmt.Errorf("%w: 会话凭据或设备信息过长", ErrIncompatible)
	}
	conn, err := (&net.Dialer{Timeout: dialTimeout}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("%w: 连接设备 %s：%v", ErrUnreachable, addr, err)
	}
	life, cancel := context.WithCancelCause(context.Background())
	l := &Link{
		addr:      addr,
		ctrl:      conn,
		ctx:       life,
		cancel:    cancel,
		done:      make(chan struct{}),
		first:     make(chan struct{}),
		watchOnly: opts.WatchOnly,
	}
	// ctx governs the handshake only. The link itself lives until Close, because
	// the caller may hand it to a session that outlives this setup context.
	stopWatch := context.AfterFunc(ctx, func() { _ = conn.Close() })
	neg, err := l.negotiate(opts)
	stopWatch()
	if err != nil {
		l.Close()
		return nil, err
	}
	video, err := dialMedia(conn.RemoteAddr(), neg.server.VideoPort)
	if err != nil {
		l.Close()
		return nil, fmt.Errorf("%w: 打开视频通道：%v", ErrUnreachable, err)
	}
	audio, err := dialMedia(conn.RemoteAddr(), neg.server.AudioPort)
	if err != nil {
		_ = video.Close()
		l.Close()
		return nil, fmt.Errorf("%w: 打开音频通道：%v", ErrUnreachable, err)
	}
	l.video, l.audio = video, audio
	l.setup = desktopcore.MediaSetup{
		Displays:     neg.displays,
		DisplayIndex: neg.displayIndex,
		Server:       neg.server,
		CodecData:    neg.codecData,
	}
	l.peerName = neg.peerName
	go l.punch(neg.mediaBinding)
	return l, nil
}

// dialMedia opens one UDP socket toward the address the control connection
// already reached, so a hostname is never resolved twice.
func dialMedia(peer net.Addr, port uint32) (*net.UDPConn, error) {
	addr, err := mediaAddr(peer, port)
	if err != nil {
		return nil, err
	}
	conn, err := net.DialUDP("udp", nil, addr)
	if err != nil {
		return nil, err
	}
	_ = conn.SetReadBuffer(mediaReadBuffer)
	return conn, nil
}

// mediaAddr reuses the control connection's peer address, including an IPv6
// zone, and only replaces the port.
func mediaAddr(peer net.Addr, port uint32) (*net.UDPAddr, error) {
	a, ok := peer.(*net.TCPAddr)
	if !ok || a.IP == nil || port == 0 || port > 65535 {
		return nil, fmt.Errorf("%w: 无效的媒体端点", ErrIncompatible)
	}
	return &net.UDPAddr{IP: a.IP, Zone: a.Zone, Port: int(port)}, nil
}

// negotiate runs the desktop handshake in its original order: hello, optional
// watch confirmation, authentication, device information, display selection,
// media parameters, optional binding, codec data.
func (l *Link) negotiate(opts Options) (negotiated, error) {
	var out negotiated
	ctrl := l.ctrl
	if err := ctrl.SetDeadline(time.Now().Add(helloTimeout)); err != nil {
		return out, l.failure("设置握手超时", err)
	}
	hello := uint32(proto.CtrlHello)
	if opts.WatchOnly {
		hello = proto.CtrlWatchHello
	}
	if err := proto.WriteMsg(ctrl, hello, proto.U32(proto.ProtoVersion)); err != nil {
		return out, l.failure("发送会话请求", err)
	}
	if opts.WatchOnly {
		// A host that never learned watch mode must not receive a password or a
		// control-session fallback when the user chose to view only.
		typ, err := proto.ReadType(ctrl)
		if err != nil {
			return out, l.failure("读取仅观看确认", err)
		}
		if typ != proto.CtrlWatchReady {
			return out, fmt.Errorf("%w: 对方未确认仅观看模式；请检查连接或更新被控端：收到控制消息 %d", ErrIncompatible, typ)
		}
	}
	if err := l.authenticate(opts.Password, opts.OnWait); err != nil {
		return out, err
	}
	if err := ctrl.SetDeadline(time.Now().Add(sessionTimeout)); err != nil {
		return out, l.failure("设置会话超时", err)
	}
	if err := proto.WriteMsg(ctrl, proto.CtrlClientInfo, proto.Blob(opts.Identity)); err != nil {
		return out, l.failure("发送设备信息", err)
	}
	typ, err := proto.ReadType(ctrl)
	if err == nil && typ == proto.CtrlHostInfo {
		name, readErr := proto.ReadBlob(ctrl, 256)
		if readErr != nil {
			return out, l.failure("读取对方设备名", readErr)
		}
		out.peerName = string(name)
		typ, err = proto.ReadType(ctrl)
	}
	if err != nil {
		return out, l.failure("读取显示屏列表", err)
	}
	if typ != proto.CtrlDisplayList {
		return out, fmt.Errorf("%w: 收到意外消息 %d，预期显示屏列表", ErrIncompatible, typ)
	}
	countBytes, err := proto.ReadN(ctrl, 4)
	if err != nil {
		return out, l.failure("读取显示屏数量", err)
	}
	count := binary.LittleEndian.Uint32(countBytes)
	if count == 0 {
		return out, ErrNoDisplay
	}
	if count > 32 {
		return out, fmt.Errorf("%w: 显示屏数量无效：%d", ErrIncompatible, count)
	}
	body, err := proto.ReadN(ctrl, int(count)*proto.DisplayDescSize)
	if err != nil {
		return out, l.failure("读取显示屏列表", err)
	}
	out.displays, err = proto.ParseDisplayList(append(countBytes, body...))
	if err != nil {
		return out, fmt.Errorf("%w: %v", ErrIncompatible, err)
	}
	// The controller always asks for the first display, as the desktop client does.
	if err := proto.WriteMsg(ctrl, proto.CtrlSelectDisplay, proto.U32(uint32(out.displayIndex))); err != nil {
		return out, l.failure("选择显示屏", err)
	}
	typ, err = proto.ReadType(ctrl)
	if err != nil {
		return out, l.failure("读取媒体参数", err)
	}
	if typ != proto.CtrlServerInfo {
		return out, fmt.Errorf("%w: 收到意外消息 %d，预期媒体参数", ErrIncompatible, typ)
	}
	raw, err := proto.ReadN(ctrl, proto.ServerInfoSize)
	if err != nil {
		return out, l.failure("读取媒体参数", err)
	}
	out.server, err = proto.ParseServerInfo(raw)
	if err != nil {
		return out, fmt.Errorf("%w: %v", ErrIncompatible, err)
	}
	s := out.server
	if !proto.ValidNV12Dimensions(s.Width, s.Height) || s.FPS == 0 || s.FPS > 480 {
		return out, fmt.Errorf("%w: 不支持的视频参数：%d × %d @ %d fps", ErrIncompatible, s.Width, s.Height, s.FPS)
	}
	if s.VideoPort == 0 || s.VideoPort > 65535 || s.AudioPort == 0 || s.AudioPort > 65535 || s.VideoPort == s.AudioPort {
		return out, fmt.Errorf("%w: 对方公布了无效的媒体端口", ErrIncompatible)
	}
	typ, err = proto.ReadType(ctrl)
	if err != nil {
		return out, l.failure("读取媒体绑定", err)
	}
	if typ == proto.CtrlMediaBinding {
		raw, err := proto.ReadN(ctrl, proto.MediaBindingSize)
		if err != nil {
			return out, l.failure("读取媒体绑定", err)
		}
		out.mediaBinding, err = proto.ParseMediaBinding(raw)
		if err != nil {
			return out, fmt.Errorf("%w: %v", ErrIncompatible, err)
		}
		typ, err = proto.ReadType(ctrl)
		if err != nil {
			return out, l.failure("读取编解码数据", err)
		}
	}
	if typ != proto.CtrlVideoCodecData {
		return out, fmt.Errorf("%w: 收到意外控制消息 %d，预期编解码器数据", ErrIncompatible, typ)
	}
	// The encoder also sends Annex B parameter sets in-band. Consume the frame
	// even when it is empty to keep TCP framing aligned, and keep it as CSD
	// when present so the decoder can be seeded before the first key frame.
	codecData, err := proto.ReadBlob(ctrl, 1<<16)
	if err != nil {
		return out, l.failure("读取编解码数据", err)
	}
	out.codecData = codecData
	if err := ctrl.SetDeadline(time.Time{}); err != nil {
		return out, l.failure("清除握手超时", err)
	}
	return out, nil
}

// authenticate follows the host's authorization messages until it answers.
func (l *Link) authenticate(password string, onWait func()) error {
	sentPassword, waiting := false, false
	for {
		typ, err := proto.ReadType(l.ctrl)
		if err != nil {
			return l.failure("读取授权结果", err)
		}
		if typ != proto.CtrlAuthResult {
			return fmt.Errorf("%w: 收到意外控制消息 %d，预期授权结果", ErrIncompatible, typ)
		}
		b, err := proto.ReadN(l.ctrl, 4)
		if err != nil {
			return l.failure("读取授权结果", err)
		}
		switch code := int32(binary.LittleEndian.Uint32(b)); code {
		case proto.AuthOK:
			return nil
		case proto.AuthRequired:
			if sentPassword || waiting || password == "" {
				return fmt.Errorf("%w: 对方要求有效的访问密码，请返回首页检查后重试", ErrAuth)
			}
			if err := proto.WriteMsg(l.ctrl, proto.CtrlAuthReq, proto.Blob([]byte(password))); err != nil {
				return l.failure("发送访问密码", err)
			}
			sentPassword = true
		case proto.AuthWait:
			if !waiting {
				waiting = true
				// The host's own consent timer is 60s; repeated Wait messages must
				// not extend this client's deadline.
				if err := l.ctrl.SetDeadline(time.Now().Add(consentTimeout)); err != nil {
					return l.failure("设置等待授权超时", err)
				}
				if onWait != nil {
					onWait()
				}
			}
		case proto.AuthBad:
			return fmt.Errorf("%w: 访问密码错误", ErrAuth)
		case proto.AuthRejected:
			return fmt.Errorf("%w: 对方未同意本次连接", ErrRefused)
		case proto.AuthLocked:
			return fmt.Errorf("%w: 对方已关闭远程访问", ErrRefused)
		default:
			return fmt.Errorf("%w: 未知授权结果：%d", ErrIncompatible, code)
		}
	}
}

// failure classifies a transport error. A cancelled or expired context wins over
// the socket error it caused, so the caller sees the real reason.
func (l *Link) failure(action string, err error) error {
	if cause := context.Cause(l.ctx); cause != nil {
		return cause
	}
	return fmt.Errorf("%w: %s：%v", ErrUnreachable, action, err)
}
