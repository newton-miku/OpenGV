package desktopcore

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"

	"opengv/internal/proto"
)

// MediaControl belongs to an already admitted peer. Its transport opens the
// mandatory control, video and audio channels before this exchange.
type MediaControl interface {
	ReadControl(context.Context) (uint32, []byte, error)
	WriteControl(context.Context, uint32, []byte) error
}

type MediaSetup struct {
	Displays     []proto.DisplayDesc
	DisplayIndex int
	Server       proto.ServerInfo
	CodecData    []byte // owned, without the wire length prefix; may be empty
}

// NegotiateMedia selects the first primary display (or index zero). HostInfo
// is not an identity assertion; the caller retains its authenticated identity.
func NegotiateMedia(ctx context.Context, peer MediaControl) (out MediaSetup, err error) {
	expect := func(typ uint32) ([]byte, error) {
		got, payload, err := peer.ReadControl(ctx)
		if err != nil {
			return nil, err
		}
		if got != typ {
			return nil, fmt.Errorf("收到公网消息 %d，预期 %d", got, typ)
		}
		return payload, nil
	}
	body, err := expect(proto.CtrlHostInfo)
	if err != nil {
		return out, err
	}
	if !validMediaBlob(body, 256) {
		return out, fmt.Errorf("无效的主机信息")
	}
	body, err = expect(proto.CtrlDisplayList)
	if err != nil {
		return out, err
	}
	if len(body) < 4 {
		return out, fmt.Errorf("proto: short display list")
	}
	n := binary.LittleEndian.Uint32(body)
	if n == 0 || n > 32 || len(body) != 4+int(n)*proto.DisplayDescSize {
		return out, fmt.Errorf("proto: bad display count %d", n)
	}
	out.Displays, err = proto.ParseDisplayList(body)
	if err != nil {
		return out, err
	}
	for i, d := range out.Displays {
		if d.Primary != 0 {
			out.DisplayIndex = i
			break
		}
	}
	if err = peer.WriteControl(ctx, proto.CtrlSelectDisplay, proto.U32(uint32(out.DisplayIndex))); err != nil {
		return out, err
	}
	body, err = expect(proto.CtrlServerInfo)
	if err != nil {
		return out, err
	}
	out.Server, err = proto.ParseServerInfo(body)
	if err != nil {
		return out, err
	}
	s := out.Server
	if len(body) != proto.ServerInfoSize || s.VideoPort != 0 || s.AudioPort != 0 {
		return out, fmt.Errorf("无效的公网媒体参数")
	}
	if !proto.ValidNV12Dimensions(s.Width, s.Height) || s.FPS == 0 || s.FPS > 480 {
		return out, fmt.Errorf("不支持的视频参数：%d × %d @ %d fps", s.Width, s.Height, s.FPS)
	}
	body, err = expect(proto.CtrlVideoCodecData)
	if err != nil {
		return out, err
	}
	if !validMediaBlob(body, 8192) {
		return out, fmt.Errorf("无效的视频编解码数据")
	}
	out.CodecData = bytes.Clone(body[4:])
	return out, nil
}

func validMediaBlob(b []byte, max int) bool {
	return len(b) >= 4 && len(b)-4 <= max && binary.LittleEndian.Uint32(b) == uint32(len(b)-4)
}
