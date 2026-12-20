// Package proto 实现 OpenGV 控制通道协议（与 C++ 版 common/protocol.h 逐字节一致）。
package proto

import (
	"encoding/binary"
	"fmt"
	"io"
)

const (
	PortCtrl     = 47000
	PortVideo    = 47001
	PortAudio    = 47002
	PortDisc     = 47004 // 局域网设备发现（UDP 广播）
	ProtoVersion = 2
)

// DiscMagic 是发现报文前缀，字段用 | 分隔：OGV1|主机名|控制端口|宽x高|显示器数|版本
const DiscMagic = "OGV1"

// DesktopClipboardBytes is the common outgoing UTF-8 budget for account
// control. An ICE control packet has 9 bytes of kind, type and blob length
// before the text. A direct route can fall back to ICE on the next write.
// This limit does not apply to LAN TCP or change the legacy blob format.
const DesktopClipboardBytes = 8192

// 控制通道消息类型
const (
	CtrlHello           = 1
	CtrlServerInfo      = 2
	CtrlSetMouseMode    = 3
	CtrlInputEvent      = 4
	CtrlPing            = 5
	CtrlPong            = 6
	CtrlVideoCodecData  = 7
	CtrlDisplayList     = 8
	CtrlSelectDisplay   = 9
	CtrlDisplayMode     = 10
	CtrlDisplayModeOK   = 11
	CtrlAuthResult      = 20
	CtrlAuthReq         = 21
	CtrlClipText        = 22
	CtrlStats           = 23
	CtrlBitrate         = 24
	CtrlQuality         = 25
	CtrlPrivacy         = 26
	CtrlPrivacyOK       = 27
	CtrlKeyframe        = 28 // client -> host: 请求立即关键帧（丢包后恢复）
	CtrlClipImage       = 29 // 双向: u32 len + PNG 数据（剪贴板图片）
	CtrlHostInfo        = 30 // host -> client: blob UTF-8 主机名（标题栏设备名）
	CtrlClientInfo      = 31 // client -> host: blob JSON ident.PeerInfo（认证后立刻发送）
	CtrlPeerInfo        = 32 // host -> client: blob JSON ident.PeerInfo（编码器就绪后发送，可多次）
	CtrlDisplaySwitch   = 33 // client -> host: negotiated DisplaySwitchRequest
	CtrlDisplaySwitched = 34 // host -> client: DisplaySwitchResult
	CtrlWatchHello      = 35 // client -> host: watch-only session + u32 protocol version
	CtrlWatchReady      = 36 // host -> client: watch scope fixed; authentication follows
	CtrlMediaBinding    = 37 // host -> capable client: fixed-size binding before codec data
	CtrlQualityRequest  = 38 // client -> host: bitrate-only QualityChange
	CtrlQualityResult   = 39 // host -> client: QualityChange after encoder application
	CtrlQualitySettings = 40 // client -> host: QualitySettings (bitrate, frame rate, color)
	CtrlQualityApplied  = 41 // host -> client: QualitySettings after pipeline application
	CtrlSAS             = 42 // client -> host: 发送安全注意序列 Ctrl+Alt+Del（需被控端以系统权限运行）
	CtrlSASResult       = 43 // host -> client: Ctrl+Alt+Del 结果，uint32 1=已执行 0=被控端缺少权限

	// 终端与端口映射（工具通道）。所有消息都以 Blob 负载承载：局域网侧是
	// 4 字节长度前缀，公网桌面侧由数据通道自身分帧，解析后同样交出内层字节。
	CtrlTerminalOpen   = 44 // client -> host: u32 列 + u32 行，打开被控端 shell
	CtrlTerminalInput  = 45 // client -> host: 键盘原始字节（含 \r）
	CtrlTerminalResize = 46 // client -> host: u32 列 + u32 行
	CtrlTerminalClose  = 47 // 双向: 空负载，关闭终端
	CtrlTerminalData   = 48 // host -> client: 终端输出原始字节
	CtrlPortMapOpen    = 49 // client -> host: u32 通道 + "host:port"，请求建立 TCP 转发
	CtrlPortMapData    = 50 // 双向: u32 通道 + 原始字节
	CtrlPortMapClose   = 51 // 双向: u32 通道 + u32 状态（0=正常结束，1=失败）
	CtrlPortMapResult  = 52 // host -> client: u32 通道 + u32 状态（1=已连接）
	CtrlPunchOffer     = 53 // client -> host: 打洞报价（v1 token stun端点 候选端点），仅显式开启时使用
	CtrlPunchAnswer    = 54 // host -> client: 打洞应答（v1 候选端点 或 v1 -），仅显式开启时使用
	CtrlClipFiles      = 55 // client -> host: 剪贴板文件列表，blob JSON ["path1","path2"]（仅公网桌面会话）
	CtrlSvcData        = 56 // 双向: 服务通道（文件传输）字节流分片，blob = svc 帧字节（单帧不超过 8KB）
	CtrlPowerAction    = 57 // client -> host: u32 动作（1=重启，2=关机），仅已认证的控制会话
	CtrlPowerResult    = 58 // host -> client: u32 状态（1=已受理，0=被拒绝或执行失败）
	CtrlTextInput      = 59 // client -> host: blob UTF-8 文本，按 Unicode 码元注入（单条上限 MaxTextInputBytes）
	CtrlVideoRepair    = 64 // client -> host: negotiated LAN missing fragments (VideoRepair)
)

// MaxTextInputBytes bounds one text-input message. A longer message is rejected
// whole instead of being truncated: half a word or half a surrogate pair would
// type the wrong thing on the host.
const MaxTextInputBytes = 4096

// 电源动作码。被控端在本机执行，控制端只会拿到「已受理」或「被拒绝」：
// 被控端一旦关机就再也回不了任何消息。
const (
	PowerRestart  = 1
	PowerShutdown = 2
)

// ToolClientControl reports the client->host tool messages. They are only valid
// on a session that already passed authentication and are never part of a
// watch-only scope.
func ToolClientControl(typ uint32) bool {
	switch typ {
	case CtrlTerminalOpen, CtrlTerminalInput, CtrlTerminalResize, CtrlTerminalClose, CtrlTerminalMux,
		CtrlPortMapOpen, CtrlPortMapData, CtrlPortMapClose, CtrlSvcData:
		return true
	default:
		return false
	}
}

// ToolHostControl reports the host->client tool messages.
func ToolHostControl(typ uint32) bool {
	switch typ {
	case CtrlTerminalData, CtrlTerminalClose, CtrlTerminalMux, CtrlPortMapData, CtrlPortMapClose, CtrlPortMapResult, CtrlSvcData:
		return true
	default:
		return false
	}
}

// WatchClientControl reports the controls accepted after a watch-only session
// starts. Selecting the capture source does not change the host display mode.
func WatchClientControl(typ uint32) bool {
	switch typ {
	case CtrlPing, CtrlKeyframe, CtrlDisplaySwitch, CtrlPunchOffer, CtrlClipFiles:
		return true
	default:
		return false
	}
}

// WatchHostControl reports the host replies valid after watch media starts.
func WatchHostControl(typ uint32) bool {
	switch typ {
	case CtrlPong, CtrlPeerInfo, CtrlDisplaySwitched, CtrlPunchAnswer:
		return true
	default:
		return false
	}
}

// 鉴权结果码
const (
	AuthOK       = 0
	AuthBad      = 1
	AuthRequired = 2
	AuthLocked   = 3
	AuthWait     = 4 // 等待被控端手动同意（远程协助）
	AuthRejected = 5 // 被控端拒绝本次协助
)

const (
	MouseAbsolute = 0
	MouseRelative = 1
)

// 输入事件类型
const (
	InMouseAbs   = 1
	InMouseRel   = 2
	InMouseBtn   = 3
	InMouseWheel = 4
	InKey        = 5
	InTouch      = 6
)

const (
	TouchDown = 1
	TouchMove = 2
	TouchUp   = 3
)

const (
	VideoMagic         = 0x564F
	AudioMagic         = 0x414F
	VideoMTU           = 1400
	AudioChannels      = 2
	AudioRate          = 48000
	AudioMsPerPkt      = 10
	AudioSamplesPerPkt = AudioRate / 1000 * AudioMsPerPkt
	AudioPayload       = AudioSamplesPerPkt * AudioChannels * 2
)

const (
	PunchVideo = 'V'
	PunchAudio = 'A'
)

// 控制通道的帧格式是「4 字节 type + 负载」，负载长度由消息类型决定
// （变长消息自带 u32 长度前缀）。这与 C++ 版 ogv_common.hpp 的写法一致。
func ReadType(r io.Reader) (uint32, error) {
	var h [4]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(h[:]), nil
}

func WriteMsg(w io.Writer, typ uint32, payload []byte) error {
	var h [4]byte
	binary.LittleEndian.PutUint32(h[:], typ)
	if _, err := w.Write(h[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := w.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

// ReadN 精确读取 n 字节。
func ReadN(r io.Reader, n int) ([]byte, error) {
	if n <= 0 {
		return nil, nil
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, err
	}
	return b, nil
}

func blobLength(r io.Reader, max int) (int, error) {
	h, err := ReadN(r, 4)
	if err != nil {
		return 0, err
	}
	n := int(binary.LittleEndian.Uint32(h))
	if n < 0 || n > max {
		return 0, fmt.Errorf("proto: blob too large: %d", n)
	}
	return n, nil
}

// DiscardBlob consumes an unsupported legacy message without allocating
// its payload. Apply exactly the same framing limit as ReadBlob.
func DiscardBlob(r io.Reader, max int) error {
	n, err := blobLength(r, max)
	if err != nil {
		return err
	}
	_, err = io.CopyN(io.Discard, r, int64(n))
	return err
}

// ReadBlob 读取 u32 长度 + 内容（CTRL_AUTH_REQ / CTRL_CLIP_TEXT / CTRL_VIDEO_CODEC_DATA）。
func ReadBlob(r io.Reader, max int) ([]byte, error) {
	n, err := blobLength(r, max)
	if err != nil {
		return nil, err
	}
	return ReadN(r, n)
}

func Blob(b []byte) []byte {
	out := make([]byte, 4+len(b))
	binary.LittleEndian.PutUint32(out[:4], uint32(len(b)))
	copy(out[4:], b)
	return out
}

func U32(v uint32) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, v)
	return b
}

func I32(v int32) []byte { return U32(uint32(v)) }

// DisplayList 序列化：u32 count + count * DisplayDesc(60B)
func DisplayList(list []DisplayDesc) []byte {
	b := make([]byte, 4+len(list)*DisplayDescSize)
	binary.LittleEndian.PutUint32(b[0:4], uint32(len(list)))
	for i, d := range list {
		o := 4 + i*DisplayDescSize
		binary.LittleEndian.PutUint32(b[o:], d.ID)
		binary.LittleEndian.PutUint32(b[o+4:], uint32(d.X))
		binary.LittleEndian.PutUint32(b[o+8:], uint32(d.Y))
		binary.LittleEndian.PutUint32(b[o+12:], d.Width)
		binary.LittleEndian.PutUint32(b[o+16:], d.Height)
		binary.LittleEndian.PutUint32(b[o+20:], d.Rotation)
		binary.LittleEndian.PutUint32(b[o+24:], d.Primary)
		copy(b[o+28:o+60], d.Name)
	}
	return b
}

// ServerInfo 24 字节
const ServerInfoSize = 24

type ServerInfo struct {
	VideoPort, AudioPort, Width, Height, FPS, BitrateKbps uint32
}

func (s ServerInfo) Marshal() []byte {
	b := make([]byte, 24)
	binary.LittleEndian.PutUint32(b[0:], s.VideoPort)
	binary.LittleEndian.PutUint32(b[4:], s.AudioPort)
	binary.LittleEndian.PutUint32(b[8:], s.Width)
	binary.LittleEndian.PutUint32(b[12:], s.Height)
	binary.LittleEndian.PutUint32(b[16:], s.FPS)
	binary.LittleEndian.PutUint32(b[20:], s.BitrateKbps)
	return b
}

func ParseServerInfo(b []byte) (ServerInfo, error) {
	if len(b) < 24 {
		return ServerInfo{}, fmt.Errorf("proto: short ServerInfo %d", len(b))
	}
	return ServerInfo{
		binary.LittleEndian.Uint32(b[0:]), binary.LittleEndian.Uint32(b[4:]),
		binary.LittleEndian.Uint32(b[8:]), binary.LittleEndian.Uint32(b[12:]),
		binary.LittleEndian.Uint32(b[16:]), binary.LittleEndian.Uint32(b[20:]),
	}, nil
}

// DisplayDesc 56 字节
type DisplayDesc struct {
	ID, Width, Height, Rotation, Primary uint32
	X, Y                                 int32
	Name                                 string
}

const DisplayDescSize = 60

func ParseDisplayList(b []byte) ([]DisplayDesc, error) {
	if len(b) < 4 {
		return nil, fmt.Errorf("proto: short display list")
	}
	n := int(binary.LittleEndian.Uint32(b[0:4]))
	if n < 0 || 4+n*DisplayDescSize > len(b) {
		return nil, fmt.Errorf("proto: bad display count %d", n)
	}
	out := make([]DisplayDesc, 0, n)
	for i := 0; i < n; i++ {
		d := b[4+i*DisplayDescSize:]
		name := d[28:60]
		end := 0
		for end < len(name) && name[end] != 0 {
			end++
		}
		out = append(out, DisplayDesc{
			ID:       binary.LittleEndian.Uint32(d[0:]),
			X:        int32(binary.LittleEndian.Uint32(d[4:])),
			Y:        int32(binary.LittleEndian.Uint32(d[8:])),
			Width:    binary.LittleEndian.Uint32(d[12:]),
			Height:   binary.LittleEndian.Uint32(d[16:]),
			Rotation: binary.LittleEndian.Uint32(d[20:]),
			Primary:  binary.LittleEndian.Uint32(d[24:]),
			Name:     string(name[:end]),
		})
	}
	return out, nil
}

// InputEvent 20 字节
type InputEvent struct {
	Type           uint32
	P1, P2, P3, P4 int32
}

func (e InputEvent) Marshal() []byte {
	b := make([]byte, 20)
	binary.LittleEndian.PutUint32(b[0:], e.Type)
	binary.LittleEndian.PutUint32(b[4:], uint32(e.P1))
	binary.LittleEndian.PutUint32(b[8:], uint32(e.P2))
	binary.LittleEndian.PutUint32(b[12:], uint32(e.P3))
	binary.LittleEndian.PutUint32(b[16:], uint32(e.P4))
	return b
}

func ParseInputEvent(b []byte) (InputEvent, error) {
	if len(b) < 20 {
		return InputEvent{}, fmt.Errorf("proto: short InputEvent %d", len(b))
	}
	return InputEvent{
		Type: binary.LittleEndian.Uint32(b[0:]),
		P1:   int32(binary.LittleEndian.Uint32(b[4:])),
		P2:   int32(binary.LittleEndian.Uint32(b[8:])),
		P3:   int32(binary.LittleEndian.Uint32(b[12:])),
		P4:   int32(binary.LittleEndian.Uint32(b[16:])),
	}, nil
}

// StatsReport 20 字节
type StatsReport struct {
	LossMilliPercent, RTTMs, DecodeQueue, RecvKbps, FPSx10 uint32
}

func (s StatsReport) Marshal() []byte {
	b := make([]byte, 20)
	binary.LittleEndian.PutUint32(b[0:], s.LossMilliPercent)
	binary.LittleEndian.PutUint32(b[4:], s.RTTMs)
	binary.LittleEndian.PutUint32(b[8:], s.DecodeQueue)
	binary.LittleEndian.PutUint32(b[12:], s.RecvKbps)
	binary.LittleEndian.PutUint32(b[16:], s.FPSx10)
	return b
}

func ParseStats(b []byte) (StatsReport, error) {
	if len(b) < 20 {
		return StatsReport{}, fmt.Errorf("proto: short Stats %d", len(b))
	}
	return StatsReport{
		binary.LittleEndian.Uint32(b[0:]), binary.LittleEndian.Uint32(b[4:]),
		binary.LittleEndian.Uint32(b[8:]), binary.LittleEndian.Uint32(b[12:]),
		binary.LittleEndian.Uint32(b[16:]),
	}, nil
}

// VideoFragHdr 10 字节
type VideoFragHdr struct {
	FrameID, FragIdx, FragCount, PayloadLen uint16
}

func ParseVideoFrag(b []byte) (VideoFragHdr, bool) {
	if len(b) < 10 {
		return VideoFragHdr{}, false
	}
	if binary.LittleEndian.Uint16(b[0:]) != VideoMagic {
		return VideoFragHdr{}, false
	}
	return VideoFragHdr{
		binary.LittleEndian.Uint16(b[2:]), binary.LittleEndian.Uint16(b[4:]),
		binary.LittleEndian.Uint16(b[6:]), binary.LittleEndian.Uint16(b[8:]),
	}, true
}

func (h VideoFragHdr) Marshal() []byte {
	b := make([]byte, 10)
	binary.LittleEndian.PutUint16(b[0:], VideoMagic)
	binary.LittleEndian.PutUint16(b[2:], h.FrameID)
	binary.LittleEndian.PutUint16(b[4:], h.FragIdx)
	binary.LittleEndian.PutUint16(b[6:], h.FragCount)
	binary.LittleEndian.PutUint16(b[8:], h.PayloadLen)
	return b
}
