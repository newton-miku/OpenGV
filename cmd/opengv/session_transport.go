package main

import (
	"encoding/binary"
	"fmt"
	"net"
	"time"

	"opengv/internal/host"
	"opengv/internal/proto"
)

type sessionNegotiated struct {
	peerName     string
	displayIndex int
	displays     []proto.DisplayDesc
	server       proto.ServerInfo
	mediaBinding proto.MediaBinding
}

// negotiateSession speaks the existing OpenGV protocol. The caller owns ctrl
// and closes it on cancellation, including during the host's consent prompt.
func negotiateSession(ctrl net.Conn, password string, identity []byte, watchOnly bool, onWait func()) (out sessionNegotiated, err error) {
	if len(password) > maxSessionPassword || len(identity) > 8192 {
		return out, fmt.Errorf("会话凭据或设备信息过长")
	}
	if err := ctrl.SetDeadline(time.Now().Add(12 * time.Second)); err != nil {
		return out, err
	}
	hello := uint32(proto.CtrlHello)
	if watchOnly {
		hello = proto.CtrlWatchHello
	}
	if err := proto.WriteMsg(ctrl, hello, proto.U32(proto.ProtoVersion)); err != nil {
		return out, fmt.Errorf("发送会话请求：%w", err)
	}
	if watchOnly {
		// A legacy host must not receive a password or a control-session
		// fallback when the user chose to view only.
		if err := expectSessionMessage(ctrl, proto.CtrlWatchReady); err != nil {
			return out, fmt.Errorf("对方未确认仅观看模式；请检查连接或更新被控端：%w", err)
		}
	}
	if err := authenticateSession(ctrl, password, onWait); err != nil {
		return out, err
	}
	if err := ctrl.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		return out, err
	}
	if err := proto.WriteMsg(ctrl, proto.CtrlClientInfo, proto.Blob(identity)); err != nil {
		return out, fmt.Errorf("发送设备信息：%w", err)
	}

	typ, err := proto.ReadType(ctrl)
	if err == nil && typ == proto.CtrlHostInfo {
		name, readErr := proto.ReadBlob(ctrl, 256)
		if readErr != nil {
			return out, fmt.Errorf("读取对方设备名：%w", readErr)
		}
		out.peerName = string(name)
		typ, err = proto.ReadType(ctrl)
	}
	if err != nil {
		return out, fmt.Errorf("读取显示屏列表：%w", err)
	}
	if typ != proto.CtrlDisplayList {
		return out, fmt.Errorf("收到意外消息 %d，预期显示屏列表", typ)
	}
	countBytes, err := proto.ReadN(ctrl, 4)
	if err != nil {
		return out, err
	}
	count := binary.LittleEndian.Uint32(countBytes)
	if count == 0 {
		return out, host.ErrNoActiveDisplay
	}
	if count > 32 {
		return out, fmt.Errorf("显示屏数量无效：%d", count)
	}
	body, err := proto.ReadN(ctrl, int(count)*proto.DisplayDescSize)
	if err != nil {
		return out, err
	}
	displays, err := proto.ParseDisplayList(append(countBytes, body...))
	if err != nil {
		return out, err
	}
	out.displays = displays
	if err := proto.WriteMsg(ctrl, proto.CtrlSelectDisplay, proto.U32(uint32(out.displayIndex))); err != nil {
		return out, err
	}
	if err := expectSessionMessage(ctrl, proto.CtrlServerInfo); err != nil {
		return out, err
	}
	raw, err := proto.ReadN(ctrl, proto.ServerInfoSize)
	if err != nil {
		return out, err
	}
	out.server, err = proto.ParseServerInfo(raw)
	if err != nil {
		return out, err
	}
	s := out.server
	if _, ok := sessionNV12Size(int(s.Width), int(s.Height)); !ok || s.FPS == 0 || s.FPS > 480 {
		return out, fmt.Errorf("不支持的视频参数：%d × %d @ %d fps", s.Width, s.Height, s.FPS)
	}
	if !validMediaPort(s.VideoPort) || !validMediaPort(s.AudioPort) || s.VideoPort == s.AudioPort {
		return out, fmt.Errorf("对方公布了无效的媒体端口")
	}
	typ, err = proto.ReadType(ctrl)
	if err == nil && typ == proto.CtrlMediaBinding {
		binding, readErr := proto.ReadN(ctrl, proto.MediaBindingSize)
		if readErr != nil {
			return out, readErr
		}
		out.mediaBinding, err = proto.ParseMediaBinding(binding)
		if err != nil {
			return out, err
		}
		typ, err = proto.ReadType(ctrl)
	}
	if err != nil {
		return out, err
	}
	if typ != proto.CtrlVideoCodecData {
		return out, fmt.Errorf("收到意外控制消息 %d，预期编解码器数据", typ)
	}
	// The OpenGV encoder sends Annex B parameter sets in-band. Consume the
	// codec-data frame even when it is empty to preserve TCP message framing.
	if _, err := proto.ReadBlob(ctrl, 1<<16); err != nil {
		return out, err
	}
	return out, ctrl.SetDeadline(time.Time{})
}

func authenticateSession(ctrl net.Conn, password string, onWait func()) error {
	sentPassword, waiting := false, false
	for {
		if err := expectSessionMessage(ctrl, proto.CtrlAuthResult); err != nil {
			return fmt.Errorf("读取授权结果：%w", err)
		}
		b, err := proto.ReadN(ctrl, 4)
		if err != nil {
			return err
		}
		switch code := int32(binary.LittleEndian.Uint32(b)); code {
		case proto.AuthOK:
			return nil
		case proto.AuthRequired:
			if sentPassword || waiting || password == "" {
				return fmt.Errorf("对方要求有效的访问密码，请返回首页检查后重试")
			}
			if err := proto.WriteMsg(ctrl, proto.CtrlAuthReq, proto.Blob([]byte(password))); err != nil {
				return err
			}
			sentPassword = true
		case proto.AuthWait:
			if !waiting {
				waiting = true
				// The host's own consent timer is 60s. Repeated Wait messages
				// do not extend the client's deadline.
				if err := ctrl.SetDeadline(time.Now().Add(65 * time.Second)); err != nil {
					return err
				}
				if onWait != nil {
					onWait()
				}
			}
		case proto.AuthBad:
			return fmt.Errorf("访问密码错误")
		case proto.AuthRejected:
			return fmt.Errorf("对方未同意本次连接")
		case proto.AuthLocked:
			return fmt.Errorf("对方已关闭远程访问")
		default:
			return fmt.Errorf("未知授权结果：%d", code)
		}
	}
}

func expectSessionMessage(ctrl net.Conn, want uint32) error {
	typ, err := proto.ReadType(ctrl)
	if err != nil {
		return err
	}
	if typ != want {
		return fmt.Errorf("收到意外控制消息 %d，预期 %d", typ, want)
	}
	return nil
}

func validMediaPort(port uint32) bool { return port > 0 && port <= 65535 }

func sessionMediaAddr(peer net.Addr, port uint32) (*net.UDPAddr, error) {
	a, ok := peer.(*net.TCPAddr)
	if !ok || a.IP == nil || !validMediaPort(port) {
		return nil, fmt.Errorf("无效的媒体端点")
	}
	// Preserve the TCP peer's address (including an IPv6 zone) instead of
	// resolving the user-entered hostname again for UDP.
	return &net.UDPAddr{IP: a.IP, Zone: a.Zone, Port: int(port)}, nil
}

func sessionNV12Size(w, h int) (int, bool) {
	if w <= 0 || h <= 0 || w > 8192 || h > 8192 || !proto.ValidNV12Dimensions(uint32(w), uint32(h)) {
		return 0, false
	}
	return w * h * 3 / 2, true
}
