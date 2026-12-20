package host

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"time"

	"opengv/internal/ident"
	"opengv/internal/media"
	"opengv/internal/nat"
	"opengv/internal/power"
	"opengv/internal/proto"
	"opengv/internal/winapi"
)

// desktopMediaLink is only installed on a receiver with an already admitted
// typed ICE peer. It has no LAN listener, media ports or auxiliary services.
type desktopMediaLink struct {
	ctx             context.Context
	peer            nat.DesktopLink
	identity        ident.PeerInfo
	approveApps     func(context.Context) bool
	approveTerminal func(context.Context) bool
	relayMaxKbps    uint32    // immutable server policy delivered to the admitted receiver
	punchOnce       sync.Once // one negotiated media path per admitted session
}

// ServerDesktopOptions contains policy from the receiver’s authenticated grant,
// never from controller messages or candidate descriptions. Zero is legacy.
type ServerDesktopOptions struct {
	RelayMaxKbps uint32
	// Nil for headless servers and any role without a local, visible prompt.
	ApproveAppWindows func(context.Context) bool
	ApproveTerminal   func(context.Context) bool
}

// ServeAccountDesktop is entered by the local receiver after it acquires the
// incoming role and both the broker and the peer confirm this exact grant.
// A write to the typed peer must pass the grant gate before native work starts.
func ServeAccountDesktop(ctx context.Context, peer *nat.DesktopPeer, id, name string) error {
	return ServeAccountDesktopWithOptions(ctx, peer, id, name, ServerDesktopOptions{})
}

func ServeAccountDesktopWithOptions(ctx context.Context, peer *nat.DesktopPeer, id, name string, opts ServerDesktopOptions) error {
	if opts.RelayMaxKbps != 0 && !proto.ValidQualityKbps(opts.RelayMaxKbps) {
		return fmt.Errorf("invalid relay bitrate ceiling: %d kbps", opts.RelayMaxKbps)
	}
	if peer == nil {
		return nat.ErrDesktopNotAdmitted
	}
	defer peer.Close()
	stopClose := context.AfterFunc(ctx, peer.Close)
	defer stopClose()
	setup, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	if err := peer.WriteControl(setup, proto.CtrlHostInfo, proto.Blob([]byte(name))); err != nil {
		return err
	}
	if !captureRunning.CompareAndSwap(false, true) {
		return errors.New("本机已有桌面采集会话")
	}
	defer captureRunning.Store(false)
	displays := media.Displays()
	if len(displays) == 0 {
		return ErrNoActiveDisplay
	}
	if len(displays) > 32 {
		return errors.New("显示屏数量超过会话上限")
	}
	descs := make([]proto.DisplayDesc, 0, len(displays))
	for _, d := range displays {
		descs = append(descs, proto.DisplayDesc{ID: d.ID, X: d.X, Y: d.Y, Width: d.Width, Height: d.Height,
			Rotation: d.Rotation, Primary: d.Primary, Name: d.Name})
	}
	if err := peer.WriteControl(setup, proto.CtrlDisplayList, proto.DisplayList(descs)); err != nil {
		return err
	}
	selected, err := peer.ReadControl(setup)
	if err != nil {
		return err
	}
	if selected.Type != proto.CtrlSelectDisplay || len(selected.Payload) != 4 {
		return errors.New("公网会话未收到显示屏选择")
	}
	index := binary.LittleEndian.Uint32(selected.Payload)
	if index >= uint32(len(displays)) {
		return errors.New("公网会话的显示屏选择无效")
	}
	if err := setup.Err(); err != nil {
		return err
	}
	// The first public profile uses a conservative encoder target. The LAN
	// bitrate/FPS and protocol are independent of these choices.
	h := &Host{displays: displays}
	h.fps.Store(30)
	h.bitrate.Store(8000)
	h.maxBitrate.Store(8000)
	disp := displays[index]
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	closeCOM, err := media.OpenCOM()
	if err != nil {
		return err
	}
	defer closeCOM()
	if err := media.StartFoundation(); err != nil {
		return err
	}
	defer media.StopFoundation()
	// A negotiated punch can move media. Control stays on this admitted peer.
	switchLink := nat.NewSwitchLink(peer, false)
	link := &desktopMediaLink{ctx: ctx, peer: switchLink, relayMaxKbps: opts.RelayMaxKbps, approveApps: opts.ApproveAppWindows, approveTerminal: opts.ApproveTerminal, identity: ident.PeerInfo{
		DeviceID: id, DeviceName: name, Version: ident.AppVersion, OS: ident.OSVersion(),
	}}
	tier := uint32(1080) // conservative public start, including viewers without resize controls
	if limit := opts.RelayMaxKbps; limit > 0 && limit < 4000 {
		if route, err := link.peer.Route(); err != nil || !route.ConfirmedDirect() {
			tier = 720
		}
	}
	s := &session{h: h, desktop: link, displays: displays, displaySwitchV1: true, streamTier: tier, smartMouse: true,
		dispCh: make(chan proto.DisplaySwitchRequest, 4), heldKey: make(map[heldKeyID]heldKey), heldBtn: make(map[int]bool),
		inputLocalDone: ctx.Done(), inputPeerDone: switchLink.Done()}
	defer s.closeTools()
	defer s.closePipeline()
	defer s.stopInput()
	defer s.watchInputStop()()
	if err := s.openPipeline(disp.DeviceName); err != nil {
		return fmt.Errorf("开启桌面采集：%w", err)
	}
	if err := setup.Err(); err != nil {
		return err
	}
	s.setActiveDisplay(int(index), disp)
	info := proto.ServerInfo{Width: uint32(s.capW), Height: uint32(s.capH), FPS: uint32(h.fps.Load()), BitrateKbps: uint32(h.bitrate.Load())}
	if err := peer.WriteControl(setup, proto.CtrlServerInfo, info.Marshal()); err != nil {
		return err
	}
	if err := peer.WriteControl(setup, proto.CtrlVideoCodecData, proto.Blob(nil)); err != nil {
		return err
	}
	if s.allowAppWindows(true) && winapi.WindowCaptureSupported() {
		s.apps = newAppWindowHub()
	}
	s.reportEncoder("H.264 · Media Foundation")
	cancel()
	var workers sync.WaitGroup
	if s.initClipboard(&nativeClipboardOps) {
		workers.Go(s.clipLoop)
	}
	workers.Go(s.videoLoop)
	workers.Go(s.audioLoop)
	if s.apps != nil {
		workers.Go(s.serveAppWindows)
	}
	err = s.desktopControlLoop(ctx)
	// Cancel pending approvals and shells before waiting for video teardown.
	s.toolMu.Lock()
	if s.mux != nil {
		s.mux.cancel()
	}
	s.toolMu.Unlock()
	if s.apps != nil {
		close(s.apps.done)
	}
	s.finishStreaming(switchLink.Close, workers.Wait)
	return err
}

func (s *session) desktopControlLoop(ctx context.Context) error {
	s.announcePunchMedia()
	for {
		m, err := s.desktop.peer.ReadControl(ctx)
		if err != nil {
			return err
		}
		switch m.Type {
		case proto.CtrlPing:
			if err := s.send(proto.CtrlPong, nil); err != nil {
				return err
			}
		case proto.CtrlClientInfo:
			// Optional, independent replies after setup. Never renegotiate identity or access.
			if !s.watchOnly && bytes.Equal(m.Payload, proto.Blob([]byte(`{"gameLayoutV1":true}`))) {
				s.gameLayout.Store(true)
			} else {
				s.acceptPublicVideo(m.Payload)
			}
		case proto.CtrlVideoAVC:
			s.requestPublicAVC()
		case proto.CtrlKeyframe:
			s.requestIDR.fromPeer()
		case proto.CtrlAppWindowRequest:
			if s.apps == nil || s.watchOnly || len(m.Payload) < 4 || binary.LittleEndian.Uint32(m.Payload) != uint32(len(m.Payload)-4) {
				return errors.New("当前会话不支持独立窗口")
			}
			q, err := proto.ParseAppWindowRequest(m.Payload[4:])
			if err != nil || !s.apps.enqueue(q) {
				return errors.New("独立窗口请求无效或队列已满")
			}
		case proto.CtrlDisplaySwitch, proto.CtrlStreamSize:
			parse := proto.ParseDisplaySwitchRequest
			if m.Type == proto.CtrlStreamSize {
				if !s.supportsStreamSize() {
					return errors.New("当前会话不支持传输分辨率调节")
				}
				parse = proto.ParseStreamSizeRequest
			}
			req, err := parse(m.Payload)
			if err != nil {
				return err
			}
			select {
			case s.dispCh <- req:
			default:
				return errors.New("公网会话收到过多切屏请求")
			}
		case proto.CtrlQualityRequest:
			if err := s.queueQuality(m.Payload); err != nil {
				return err
			}
		case proto.CtrlQualitySettings:
			if err := s.queueQualitySettings(m.Payload); err != nil {
				return err
			}
		case proto.CtrlInputEvent:
			e, err := proto.ParseInputEvent(m.Payload)
			if err != nil || !validDesktopInput(e) {
				return errors.New("公网会话收到无效键鼠事件")
			}
			s.applyInput(e)
		case proto.CtrlTextInput:
			if len(m.Payload) < 4 || len(m.Payload) > 4+proto.MaxTextInputBytes ||
				binary.LittleEndian.Uint32(m.Payload) != uint32(len(m.Payload)-4) ||
				!proto.ValidTextInput(m.Payload[4:]) {
				return errors.New("公网会话收到无效文本输入")
			}
			s.typeText(string(m.Payload[4:]))
		case proto.CtrlClipText:
			if len(m.Payload) < 4 || len(m.Payload) > 4+clipMaxText {
				return errors.New("公网会话收到无效剪贴板消息")
			}
			s.applyClipboard(clipData{text: string(m.Payload[4:])})
		case proto.CtrlSetMouseMode:
			if len(m.Payload) != 4 {
				return errors.New("公网会话收到无效鼠标模式")
			}
			s.setMouseRelative(binary.LittleEndian.Uint32(m.Payload) == proto.MouseRelative)
		case proto.CtrlPrivacy:
			if len(m.Payload) != 4 {
				return errors.New("公网会话收到无效隐私模式")
			}
			on := binary.LittleEndian.Uint32(m.Payload) != 0
			winapi.MonitorPower(!on)
			pl := make([]byte, 8)
			if on {
				binary.LittleEndian.PutUint32(pl[4:], 1)
			}
			if err := s.send(proto.CtrlPrivacyOK, pl); err != nil {
				return err
			}
		case proto.CtrlSAS:
			if len(m.Payload) != 4 {
				return errors.New("公网会话收到无效安全按键请求")
			}
			ok := winapi.SendSAS()
			pl := make([]byte, 4)
			if ok {
				binary.LittleEndian.PutUint32(pl, 1)
			}
			if err := s.send(proto.CtrlSASResult, pl); err != nil {
				return err
			}
		case proto.CtrlPowerAction:
			if len(m.Payload) != 4 {
				return errors.New("公网会话收到无效电源请求")
			}
			pl := make([]byte, 4)
			// A viewer may watch this machine but never power it down; the check is
			// explicit here because this loop is shared by both scopes.
			if action, ok := power.Parse(binary.LittleEndian.Uint32(m.Payload)); ok && !s.watchOnly {
				if err := power.Request(action); err != nil {
					log.Printf("电源请求执行失败：%v", err)
				} else {
					binary.LittleEndian.PutUint32(pl, 1)
					log.Printf("电源请求已受理：%s（%s）", action.Label(), power.AbortHint)
				}
			}
			if err := s.send(proto.CtrlPowerResult, pl); err != nil {
				return err
			}
		case proto.CtrlPunchOffer:
			if len(m.Payload) < 4 {
				return errors.New("公网会话收到截断的打洞报价")
			}
			// A rejected optional proposal must not end the ICE session.
			_ = s.punchOffer(string(m.Payload[4:]))
		case proto.CtrlTerminalMux, proto.CtrlTerminalOpen, proto.CtrlTerminalInput, proto.CtrlTerminalResize,
			proto.CtrlTerminalClose, proto.CtrlPortMapOpen, proto.CtrlPortMapData, proto.CtrlPortMapClose,
			proto.CtrlSvcData:
			// The typed transport validates the blob prefix; toolControl takes the
			// inner body so both transports share one parser.
			if len(m.Payload) < 4 {
				return errors.New("公网会话收到截断的工具消息")
			}
			if _, err := s.toolControl(m.Type, m.Payload[4:]); err != nil {
				if m.Type == proto.CtrlSvcData {
					// 文件传输失败只影响传输本身，公网会话继续。
					log.Printf("文件传输分片被丢弃：%v", err)
					continue
				}
				return err
			}
		default:
			// The typed transport additionally enforces message directions and
			// lengths; initial negotiation messages are not valid here.
			return fmt.Errorf("公网会话收到意外控制消息 %d", m.Type)
		}
	}
}

func validDesktopInput(e proto.InputEvent) bool {
	bit := func(n int32) bool { return n == 0 || n == 1 }
	switch e.Type {
	case proto.InMouseAbs:
		return e.P1 >= 0 && e.P1 <= 65535 && e.P2 >= 0 && e.P2 <= 65535 && e.P3 == 0 && e.P4 == 0
	case proto.InMouseBtn:
		return e.P1 >= 1 && e.P1 <= 3 && bit(e.P2) && e.P3 == 0 && e.P4 == 0
	case proto.InMouseRel:
		return e.P1 >= -32767 && e.P1 <= 32767 && e.P2 >= -32767 && e.P2 <= 32767 && e.P3 == 0 && e.P4 == 0
	case proto.InMouseWheel:
		return e.P1 >= -12000 && e.P1 <= 12000 && e.P2 == 0 && e.P3 == 0 && e.P4 == 0
	case proto.InKey:
		return e.P1 >= 0 && e.P1 <= 255 && e.P2 >= 0 && e.P2 <= 255 && (e.P1 != 0 || e.P2 != 0) && bit(e.P3) && bit(e.P4)
	}
	return false
}

func (l *desktopMediaLink) sendVideo(s *session, nal []byte) bool {
	// A punch can fall back between the route check and the first fragment.
	sw, _ := l.peer.(*nat.SwitchLink)
	var generation uint64
	if sw != nil {
		generation = sw.Swaps()
	}
	// Capture/encode can block while ICE is reselected. Drop an AU from the
	// high-rate direct encoder; the next video iteration reopens at the cap.
	if l.relayMaxKbps > 0 && s.h.bitrate.Load() > int32(l.relayMaxKbps) && s.relayLimit() > 0 {
		s.requestIDR.fromTransport()
		return false
	}
	id := s.frameID
	s.frameID++
	var kbps, fps int32
	if s.h != nil {
		kbps, fps = s.h.bitrate.Load(), s.h.fps.Load()
	}
	var err error
	if sw != nil {
		err = sw.WriteVideoAt(l.ctx, generation, id, nal, kbps, fps)
	} else {
		err = nat.WriteProfileVideo(l.peer, l.ctx, id, nal, kbps, fps)
	}
	if err != nil {
		if errors.Is(err, nat.ErrDesktopBackpressure) {
			s.requestIDR.fromTransport()
		} else {
			l.peer.Close()
		}
		return false
	}
	return true
}

func (l *desktopMediaLink) sendAudio(packet []byte) {
	if err := l.peer.WriteAudioPacket(l.ctx, packet); err != nil && !errors.Is(err, nat.ErrDesktopBackpressure) {
		l.peer.Close()
	}
}
