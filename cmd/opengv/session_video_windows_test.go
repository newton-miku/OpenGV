package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"opengv/internal/ident"
	"opengv/internal/media"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

const (
	fixtureWidth                        = 640
	fixtureHeight                       = 480
	fixtureFPS                          = 30
	fixtureNextWidth, fixtureNextHeight = 1280, 720
	fixtureDisplayName                  = "Synthetic display"
	fixtureNextName                     = "Synthetic alternate"
)

// TestMyGoVideoLoopback exercises the production child process on an interactive
// Windows desktop. The fixture feeds generated pixels, never a captured desktop.
func TestMyGoVideoLoopback(t *testing.T) { runMyGoVideoLoopback(t, false, false, false, false) }

func TestMyGoDisplaySwitchLoopback(t *testing.T) { runMyGoVideoLoopback(t, true, false, false, true) }

func TestMyGoWatchLoopback(t *testing.T) { runMyGoVideoLoopback(t, true, true, false, true) }

func TestMyGoRetainedWatchLoopback(t *testing.T) {
	exe := os.Getenv("OGV_RETAINED_TEST_CLIENT")
	if exe == "" {
		t.Skip("set OGV_RETAINED_TEST_CLIENT to a -RetainedViewer build")
	}
	t.Setenv("OGV_MYGO_TEST_CLIENT", exe)
	runMyGoVideoLoopback(t, false, true, false, true)
}

func TestMyGoInputLoopback(t *testing.T) { runMyGoVideoLoopback(t, false, false, true, true) }

func runMyGoVideoLoopback(t *testing.T, switchDisplays, watchOnly, probeInput, bindMedia bool) {
	t.Helper()
	runMyGoPlayback(t, switchDisplays, watchOnly, probeInput, bindMedia, nil)
}

func runMyGoPlayback(t *testing.T, switchDisplays, watchOnly, probeInput, bindMedia bool, apps *appLoopback, tagged ...[]byte) {
	t.Helper()
	runMyGoSource(t, switchDisplays, watchOnly, probeInput, bindMedia, apps, nil, tagged...)
}

func runMyGoSource(t *testing.T, switchDisplays, watchOnly, probeInput, bindMedia bool, apps *appLoopback, uhd *uhdSource, tagged ...[]byte) {
	t.Helper()
	exe := os.Getenv("OGV_MYGO_TEST_CLIENT")
	if exe == "" {
		t.Skip("set OGV_MYGO_TEST_CLIENT to the built OpenGV.exe")
	}
	exe, err := filepath.Abs(exe)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(exe); err != nil {
		t.Fatal(err)
	}
	width, height, fps, kbps := fixtureWidth, fixtureHeight, fixtureFPS, 1000
	var idr, alternateIDR []byte
	switch {
	case uhd != nil:
		width, height, fps, kbps = uhdWidth, uhdHeight, uhd.fps, uhd.fps*uhdBitsPerFrame
		idr = uhd.gop[0]
	case len(tagged) > 0:
		idr = tagged[0]
	case switchDisplays:
		frames := encodeMyGoIDRs(t,
			mygoFixturePicture{width, height, false},
			mygoFixturePicture{fixtureNextWidth, fixtureNextHeight, false})
		idr, alternateIDR = frames[0], frames[1]
	default:
		idr = encodeMyGoFixture(t, width, height)
	}
	if switchDisplays && alternateIDR == nil {
		alternateIDR = encodeMyGoFixture(t, fixtureNextWidth, fixtureNextHeight)
	}

	loopback := net.IPv4(127, 0, 0, 1)
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: loopback})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	openUDP := func() *net.UDPConn {
		t.Helper()
		c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: loopback})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	video, audio := openUDP(), openUDP()
	deadline := time.Now().Add(27 * time.Second)
	if uhd != nil && uhd.samples > uhdMinSamples {
		deadline = deadline.Add(time.Duration(uhd.samples-uhdMinSamples) * time.Second)
	}
	if err := ln.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	const samplePassword = " 测试口令 & "
	var cmd *exec.Cmd
	if watchOnly {
		cmd, err = newWatchCommand(exe, ln.Addr().String(), samplePassword)
	} else {
		cmd, err = newSessionProcessCommand(exe, ln.Addr().String(), samplePassword, false)
	}
	if err != nil {
		t.Fatal(err)
	}
	if !watchOnly {
		cmd.Args = append(cmd.Args, reportSessionStateFlag)
	}
	profile := t.TempDir()
	cmd.Dir = profile
	cmd.Env = append(cmd.Environ(), "APPDATA="+profile, "LOCALAPPDATA="+profile)
	var output mygoFixtureLog
	if uhd != nil {
		cmd.Env = append(cmd.Env, "OGV_LOOPBACK_METRICS=1")
		output.start = time.Now()
	}
	cmd.Stdout, cmd.Stderr = &output, &output
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var exitErr error
	go func() {
		exitErr = cmd.Wait()
		close(done)
		_ = ln.Close() // unblock AcceptTCP also when child startup failed
	}()
	defer func() {
		select {
		case <-done:
		default:
			_ = cmd.Process.Kill()
			<-done
		}
		if strings.Contains(output.String(), "cannot create the window controls") {
			t.Error("Windows rejected the MyGo caption; verify the embedded compatibility manifest")
		}
		if t.Failed() {
			t.Logf("MyGo child output:\n%s", output.String())
		}
	}()

	ctrl, err := ln.AcceptTCP()
	if err != nil {
		t.Fatalf("accept session: %v", err)
	}
	defer ctrl.Close()
	if err := ctrl.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	server := proto.ServerInfo{
		VideoPort: uint32(video.LocalAddr().(*net.UDPAddr).Port),
		AudioPort: uint32(audio.LocalAddr().(*net.UDPAddr).Port),
		Width:     uint32(width), Height: uint32(height), FPS: uint32(fps), BitrateKbps: uint32(kbps),
	}
	display := proto.DisplayDesc{Name: fixtureDisplayName, Width: uint32(width), Height: uint32(height)}
	alternate := proto.DisplayDesc{Name: fixtureNextName, Width: fixtureNextWidth, Height: fixtureNextHeight}
	var binding proto.MediaBinding
	if bindMedia {
		binding, err = proto.NewMediaBinding()
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := serveConsentFixture(ctrl, samplePassword, nil, watchOnly, binding, display, server, alternate); err != nil {
		t.Fatalf("negotiate test session: %v", err)
	}
	peer := ident.PeerInfo{
		DeviceID: "00000000-0000-4000-8000-000000000001", DeviceName: "Loopback Fixture",
		Version: "0.0.1-test", OS: "Windows fixture", Encoder: "H.264 · Media Foundation",
		DisplaySwitchV1: switchDisplays, AppWindowsV1: apps != nil, LimitedAssist: true, SmartMouseV1: apps != nil,
		VideoRepairV1: uhd != nil && uhd.repair != nil,
	}
	if uhd != nil && uhd.encoder != "" {
		peer.Encoder = uhd.encoder
	}
	modeTest := switchDisplays && !watchOnly && apps == nil && os.Getenv("OGV_TEST_SOURCE_HZ") == "1"
	if modeTest {
		peer.QualityControlV1, peer.QualitySettingsV1 = true, true
		peer.Encoder, peer.DisplayRefreshHz = "H.264 · NVENC", 60
		peer.ActiveVideoFPS, peer.ActiveVideoKbps = 60, 3750
	}
	peerJSON, err := json.Marshal(peer)
	if err != nil {
		t.Fatal(err)
	}
	if err := proto.WriteMsg(ctrl, proto.CtrlPeerInfo, proto.Blob(peerJSON)); err != nil {
		t.Fatal(err)
	}
	vaddr, err := readMyGoFixturePunch(video, binding, proto.PunchVideo, deadline)
	if err != nil {
		t.Fatalf("video channel: %v", err)
	}
	if _, err := readMyGoFixturePunch(audio, binding, proto.PunchAudio, deadline); err != nil {
		t.Fatalf("audio channel: %v", err)
	}

	if event, ok := output.sessionEvent("ready"); ok {
		t.Fatalf("ready before any video: %+v", event)
	}
	ctx, cancel := context.WithCancel(context.Background())
	feedDone := make(chan struct{})
	var nextID uint16
	var feedErr error
	go func() {
		if uhd != nil {
			feedErr = uhd.play(ctx, video, vaddr)
		} else {
			nextID, feedErr = streamMyGoFixture(ctx, video, vaddr, idr)
		}
		close(feedDone)
	}()
	defer func() {
		cancel()
		<-feedDone
		if feedErr != nil && !t.Failed() {
			t.Errorf("send fixture video: %v", feedErr)
		}
	}()
	switches := &mygoFixtureSwitch{
		video: video, dst: vaddr, initial: idr, alternate: alternateIDR,
		stopInitial: func() (uint16, error) { cancel(); <-feedDone; return nextID, feedErr },
	}
	if uhd != nil {
		switches.onKeyframe = uhd.keyframe
		switches.repair = uhd.repair
	}
	if modeTest {
		source := peer
		switches.source = &source
	}
	statsReady, controlDone := make(chan struct{}), make(chan struct{})
	var inputEvents chan proto.InputEvent
	if probeInput || apps != nil {
		inputEvents = make(chan proto.InputEvent, 128)
	}
	var controlErr error
	go func() {
		controlErr = serveMyGoFixtureControl(ctrl, statsReady, switches, watchOnly, inputEvents, apps)
		close(controlDone)
	}()
	defer func() {
		_ = ctrl.Close()
		<-controlDone
		if t.Failed() {
			t.Logf("fixture control: %v; switch requests=%d", controlErr, switches.requests)
		}
	}()
	if !watchOnly {
		select {
		case <-statsReady:
		case <-controlDone:
			t.Fatalf("control channel ended before delivering decode statistics: %v", controlErr)
		case <-done:
			t.Fatalf("MyGo exited before delivering decode statistics: %v", exitErr)
		case <-time.After(time.Until(deadline)):
			t.Fatal("timed out waiting for measured decode rate")
		}
	}
	retained := watchOnly && !switchDisplays && os.Getenv("OGV_RETAINED_TEST_CLIENT") != ""
	if retained {
		// One image proves only the initial mount. Require the asynchronous
		// texture path to have refreshed the same element at least twice.
		for {
			log := output.String()
			if strings.Contains(log, "OpenGV watch: 640 × 480") && strings.Contains(log, "watch frame updates confirmed") {
				if os.Getenv("OGV_TEST_SHARED") == "1" && (!strings.Contains(log, "OpenGV shared D3D11 video") || !strings.Contains(log, "OpenGV DXGI video presented")) {
					t.Fatal("missing retained GPU path")
				}
				if os.Getenv("OGV_DISABLE_SHARED_VIDEO") == "1" && strings.Contains(log, "OpenGV shared D3D11 video") {
					t.Fatal("fallback forced but shared path still active")
				}
				t.Log(log)
				break
			}
			select {
			case <-done:
				t.Fatal("retained viewer exited without video")
			case <-time.After(20 * time.Millisecond):
			}
			if time.Now().After(deadline) {
				t.Fatal("retained viewer did not refresh")
			}
		}
	} else if err := waitForMyGoPresentationSize(&output, done, deadline, width, height); err != nil {
		t.Fatal(err)
	}
	var hwnd uintptr
	if !watchOnly {
		for {
			if event, ok := output.sessionEvent("ready"); ok {
				if event.HWND == 0 || sessionWindowPID(event.HWND) != cmd.Process.Pid {
					t.Fatalf("bad ready event: %+v", event)
				}
				hwnd = event.HWND
				break
			}
			select {
			case <-done:
				t.Fatal("child exited without its ready event")
			case <-time.After(20 * time.Millisecond):
			}
			if time.Now().After(deadline) {
				t.Fatal("no ready event after video")
			}
		}
	}
	// Keep answering pings during UI Automation. Stopping after the first
	// sample makes the viewer time out even when video is still flowing.
	if err := ctrl.SetDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	t.Log("TCP authorization, UDP media handshake, video decode and first image observed")
	if os.Getenv("OGV_TEST_COMPACT") == "1" && !probeInput && !watchOnly && apps == nil && uhd == nil && !switchDisplays && len(tagged) == 0 {
		resizeMyGoFixture(t, cmd.Process.Pid, hwnd)
	}
	if os.Getenv("OGV_TEST_VIDEO_PIXELS") == "1" && !probeInput && !watchOnly && apps == nil && uhd == nil && !switchDisplays && len(tagged) == 0 {
		verifyComposedFixture(t, cmd.Process.Pid, hwnd)
	}
	if probeInput {
		checkMyGoWindowInput(t, hwnd, cmd.Process.Pid, inputEvents)
	}
	if retained {
		// Close only the newly created test process, with no global input.
		out, err := exec.Command("pwsh", "-NoProfile", "-NonInteractive", "-Command",
			fmt.Sprintf("(Get-Process -Id %d -ErrorAction Stop).MainWindowHandle", cmd.Process.Pid)).Output()
		h, parseErr := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64)
		if err != nil || parseErr != nil || h == 0 || sessionWindowPID(uintptr(h)) != cmd.Process.Pid {
			t.Fatal("missing retained viewer window")
		}
		if err := closeSessionWindow(uintptr(h)); err != nil {
			t.Fatal(err)
		}
	} else if uhd != nil {
		checkUHDPresentation(t, &output, done, deadline, uhd)
		if sessionWindowPID(hwnd) != cmd.Process.Pid {
			t.Fatal("lost UHD session window")
		}
		if err := closeSessionWindow(hwnd); err != nil {
			t.Fatal(err)
		}
		output.mu.Lock()
		t.Logf("UHD: process start to first DXGI %v; first shared surface %v", output.dxgi.Round(time.Millisecond), output.shared.Round(time.Millisecond))
		output.mu.Unlock()
		if !strings.Contains(output.String(), "OpenGV DXGI video presented") {
			t.Fatal("no successful DXGI output")
		}
		if os.Getenv("OGV_TEST_UI_STALL") == "1" {
			if err := checkUIStall(output.String()); err != nil {
				t.Fatal(err)
			}
			for _, line := range strings.Split(output.String(), "\n") {
				if strings.Contains(line, "OpenGV test UI stall") {
					t.Log(line)
				}
			}
		}
		if err := checkUHDPathLog(output.String(), uhd.pressure, os.Getenv("OGV_DISABLE_SHARED_VIDEO") == "1"); err != nil {
			t.Fatal(err)
		}
	} else if apps != nil {
		checkDesktopKeys(t, cmd.Process.Pid, hwnd, inputEvents)
		apps.probe(t, cmd.Process.Pid, hwnd)
		if !strings.Contains(output.String(), "OpenGV display 2 presented: 1280 × 720") || !strings.Contains(output.String(), "OpenGV display 1 presented: 640 × 480") {
			t.Fatal("both tab switches must reach the renderer")
		}
		t.Log("display tabs switched 640×480 → 1280×720 → 640×480")
	} else if len(tagged) > 0 {
		if os.Getenv("OGV_TEST_SHARED") == "1" && (!strings.Contains(output.String(), "OpenGV shared D3D11 video") || !strings.Contains(output.String(), "OpenGV DXGI video presented")) {
			t.Fatal("missing shared texture")
		}

		if err := closeSessionWindow(hwnd); err != nil {
			t.Fatal(err)
		}
	} else {
		probeOutput, err := runMyGoWindowProbe(cmd.Process.Pid, peer, switchDisplays, watchOnly)
		if err != nil {
			t.Fatalf("live MyGo window probe: %v\n%s", err, probeOutput)
		}
		t.Logf("Live MyGo window probe:\n%s", probeOutput)
		// A visible stats label is not evidence that the child actually
		// displayed a shared texture. Check the renderer as well as UIA.
		if !watchOnly && !switchDisplays && !probeInput {
			log := output.String()
			shared := strings.Contains(log, "OpenGV shared D3D11 video")
			if os.Getenv("OGV_TEST_SHARED") == "1" && (!shared || !strings.Contains(log, "OpenGV DXGI video presented")) {
				t.Fatal("missing shared D3D11 texture or DXGI presentation")
			}
			if os.Getenv("OGV_DISABLE_SHARED_VIDEO") == "1" && shared {
				t.Fatal("forced readback displayed a shared texture")
			}
		}
	}
	cancel()
	select {
	case <-done:
		if exitErr != nil {
			t.Fatalf("close session window: %v", exitErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("session process did not exit after closing its window")
	}
	if _, ok := output.sessionEvent("ended"); ok == watchOnly {
		t.Fatalf("ended event present = %t in watch mode = %t", ok, watchOnly)
	}
	select {
	case <-controlDone:
		const wsaConnectionReset = syscall.Errno(10054)
		if !errors.Is(controlErr, io.EOF) && !errors.Is(controlErr, wsaConnectionReset) {
			t.Fatalf("unexpected control channel termination: %v", controlErr)
		}
		if switchDisplays && (switches.requests != 4 || !switches.retried) {
			t.Fatalf("switch requests = %d, keyframe retry = %v", switches.requests, switches.retried)
		}
		if modeTest && !switches.sourceAdjusted {
			t.Fatal("no confirmed adjustment to the new monitor")
		}
		if !switchDisplays && switches.requests != 0 {
			t.Fatal("viewer sent a new switch message to a legacy peer")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("control connection remained open after closing the session window")
	}
}

type mygoFixturePicture struct {
	width, height int
	gray          bool
}

func encodeMyGoFixture(t *testing.T, width, height int) []byte {
	t.Helper()
	return encodeMyGoIDRs(t, mygoFixturePicture{width, height, false})[0]
}

func encodeMyGoLiveStill(t *testing.T) ([]byte, []byte) {
	t.Helper()
	frames := encodeMyGoIDRs(t,
		mygoFixturePicture{fixtureWidth, fixtureHeight, false},
		mygoFixturePicture{fixtureWidth, fixtureHeight, true})
	return frames[0], frames[1]
}

// Each batch owns one COM apartment and MF reference, including any
// decoding of those pictures. Defer the returned teardown on this same
// goroutine, after closing the transforms; don't shut down global capture.
func openMyGoFixtureMedia(t *testing.T) func() {
	t.Helper()
	runtime.LockOSThread()
	pid := os.Getpid()
	t.Logf("fixture pid=%d OpenCOM", pid)
	uninit, err := media.OpenCOM()
	if err != nil {
		runtime.UnlockOSThread()
		t.Fatal(err)
	}
	t.Logf("fixture pid=%d StartFoundation", pid)
	if err := media.StartFoundation(); err != nil {
		uninit()
		runtime.UnlockOSThread()
		t.Fatal(err)
	}
	return func() {
		t.Logf("fixture pid=%d StopFoundation", pid)
		media.StopFoundation()
		t.Logf("fixture pid=%d CoUninitialize", pid)
		uninit()
		runtime.UnlockOSThread()
		t.Logf("fixture pid=%d COM released", pid)
	}
}

// The native encoder is a singleton. Close it before opening the next.
func encodeMyGoIDRs(t *testing.T, pictures ...mygoFixturePicture) [][]byte {
	t.Helper()
	defer openMyGoFixtureMedia(t)()
	frames := make([][]byte, len(pictures))
	for i, picture := range pictures {
		frames[i] = picture.encode(t)
	}
	return frames
}

func (p mygoFixturePicture) encode(t *testing.T) []byte {
	t.Helper()
	width, height := p.width, p.height
	label := fmt.Sprintf("fixture pid=%d %dx%d gray=%t", os.Getpid(), width, height, p.gray)
	t.Logf("%s OpenEncoder", label)
	enc, err := media.OpenEncoder(width, height, fixtureFPS, 1000)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		t.Logf("%s closing encoder", label)
		enc.Close()
		t.Logf("%s encoder closed", label)
	}()

	t.Logf("%s encoding hwMFT=%t", label, enc.HardwareMFT())
	ySize := width * height
	nv12 := bytes.Repeat([]byte{128}, ySize*3/2)
	if !p.gray {
		for i := range ySize {
			if i%width < width/2 {
				nv12[i] = 64
			} else {
				nv12[i] = 192
			}
		}
	}
	if !enc.ForceKeyFrame() {
		t.Logf("%s ForceKeyFrame declined; waiting for an IDR", label)
	}
	until := time.Now().Add(4 * time.Second)
	for time.Now().Before(until) {
		if au, _ := enc.EncodeNV12(unsafe.Pointer(&nv12[0]), len(nv12)); sessionHasIDR(au) {
			t.Logf("%s IDR bytes=%d", label, len(au))
			return au
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s: Media Foundation did not encode a synthetic Annex B IDR", label)
	return nil
}

func readMyGoFixturePunch(c *net.UDPConn, binding proto.MediaBinding, marker byte, deadline time.Time) (*net.UDPAddr, error) {
	if err := c.SetReadDeadline(deadline); err != nil {
		return nil, err
	}
	var b [64]byte
	for {
		n, from, err := c.ReadFromUDP(b[:])
		if err != nil {
			return nil, err
		}
		if !from.IP.IsLoopback() {
			continue
		}
		if !bytes.Equal(b[:n], binding.Punch(marker)) {
			return nil, fmt.Errorf("unexpected loopback media registration for marker %d (length %d)", marker, n)
		}
		return from, nil
	}
}

func streamMyGoFixture(ctx context.Context, c *net.UDPConn, dst *net.UDPAddr, au []byte) (uint16, error) {
	period := time.NewTicker(time.Second / fixtureFPS)
	defer period.Stop()
	id := uint16(1)
	for ctx.Err() == nil {
		if err := sendMyGoFixtureAU(c, dst, id, au); err != nil {
			return id, err
		}
		id++
		select {
		case <-ctx.Done():
		case <-period.C:
		}
	}
	return id, nil
}

func sendMyGoFixtureAU(c *net.UDPConn, dst *net.UDPAddr, id uint16, au []byte) error {
	const payload = 256
	count := (len(au) + payload - 1) / payload
	if count == 0 || count > sessionMaxFragments {
		return fmt.Errorf("invalid fixture access unit: %d bytes", len(au))
	}
	if err := c.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
		return err
	}
	// Send in reverse order to exercise assembly over actual UDP sockets.
	for i := count - 1; i >= 0; i-- {
		body := au[i*payload : min((i+1)*payload, len(au))]
		h := proto.VideoFragHdr{FrameID: id, FragIdx: uint16(i), FragCount: uint16(count), PayloadLen: uint16(len(body))}
		if _, err := c.WriteToUDP(append(h.Marshal(), body...), dst); err != nil {
			return err
		}
	}
	return nil
}

func serveMyGoFixtureControl(c net.Conn, statsReady chan<- struct{}, switches *mygoFixtureSwitch, watchOnly bool, input chan<- proto.InputEvent, apps *appLoopback) error {
	for {
		typ, err := proto.ReadType(c)
		if err != nil {
			return err
		}
		if watchOnly && !proto.WatchClientControl(typ) {
			return fmt.Errorf("unexpected watch client control message %d", typ)
		}
		switch typ {
		case proto.CtrlPing:
			if err := proto.WriteMsg(c, proto.CtrlPong, nil); err != nil {
				return err
			}
			if switches != nil && switches.onHeartbeat != nil {
				if err := switches.onHeartbeat(c); err != nil {
					return err
				}
			}
		case proto.CtrlKeyframe:
			if err := switches.keyframe(); err != nil {
				return err
			}
		case proto.CtrlVideoRepair:
			if switches == nil || switches.repair == nil {
				return errors.New("video repair request without negotiated capability")
			}
			if err := switches.repair.respond(c, func(packet []byte) error {
				_, err := switches.video.WriteToUDP(packet, switches.dst)
				return err
			}); err != nil {
				return err
			}
		case proto.CtrlAppWindowRequest:
			if apps == nil {
				return errors.New("app request without capability")
			}
			if err := apps.respond(c); err != nil {
				return err
			}
		case proto.CtrlQualitySettings:
			if err := switches.applyMode(c); err != nil {
				return err
			}
		case proto.CtrlDisplaySwitch:
			b, err := proto.ReadN(c, proto.DisplaySwitchRequestSize)
			if err != nil {
				return err
			}
			req, err := proto.ParseDisplaySwitchRequest(b)
			if err != nil {
				return err
			}
			if err := switches.respond(c, req); err != nil {
				return err
			}
			if err := switches.reportMode(c, req); err != nil {
				return err
			}
			if apps != nil && switches.requests == 3 {
				// The display switch disarmed the surface. A hint for the new
				// display may show a prompt, never move or capture the mouse.
				hint, _ := json.Marshal(ident.PeerInfo{DisplaySwitchV1: true, AppWindowsV1: true, LimitedAssist: true, SmartMouseV1: true, RelativeDisplay: 2})
				if err := proto.WriteMsg(c, proto.CtrlPeerInfo, proto.Blob(hint)); err != nil {
					return err
				}
			}
		case proto.CtrlInputEvent:
			if input == nil {
				return fmt.Errorf("unexpected input in playback fixture")
			}
			b, err := proto.ReadN(c, 20)
			if err != nil {
				return err
			}
			event, err := proto.ParseInputEvent(b)
			if err != nil {
				return err
			}
			select {
			case input <- event:
			default:
				return fmt.Errorf("loopback input recorder overflow")
			}
		case proto.CtrlStats:
			b, err := proto.ReadN(c, 20)
			if err != nil {
				return err
			}
			stats, err := proto.ParseStats(b)
			if err != nil {
				return err
			}
			if switches != nil && switches.repair != nil && stats.RTTMs != 0 {
				switches.repair.rttMS.Store(stats.RTTMs)
			}
			if statsReady != nil && stats.FPSx10 > 0 && stats.RecvKbps > 0 {
				close(statsReady)
				statsReady = nil
			}
		default:
			return fmt.Errorf("unexpected client control message %d", typ)
		}
	}
}

type mygoFixtureLog struct {
	start        time.Time
	dxgi, shared time.Duration
	mu           sync.Mutex
	buf          bytes.Buffer
}

func (l *mygoFixtureLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n, err := l.buf.Write(p)
	if !l.start.IsZero() {
		if l.dxgi == 0 && bytes.Contains(l.buf.Bytes(), []byte("OpenGV DXGI video presented")) {
			l.dxgi = time.Since(l.start)
		}
		if l.shared == 0 && bytes.Contains(l.buf.Bytes(), []byte("OpenGV shared D3D11 video")) {
			l.shared = time.Since(l.start)
		}
	}
	return n, err
}

func (l *mygoFixtureLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// Log lines and the opt-in child protocol share this fixture's output buffer.
func (l *mygoFixtureLog) sessionEvent(kind string) (sessionEvent, bool) {
	for _, line := range bytes.Split([]byte(l.String()), []byte{'\n'}) {
		var event sessionEvent
		if json.Unmarshal(line, &event) == nil && event.Event == kind {
			return event, true
		}
	}
	return sessionEvent{}, false
}

func runMyGoWindowProbe(pid int, peer ident.PeerInfo, switchDisplays, watchOnly bool) ([]byte, error) {
	args := []string{"-ExpectedIPVersion", "IPv4"}
	if os.Getenv("OGV_TEST_VIDEO_TRAFFIC") == "1" {
		args = append(args, "-CheckVideoTraffic")
	}
	if os.Getenv("OGV_TEST_SHARED") == "1" && !watchOnly && !switchDisplays {
		args = append(args, "-CheckPresentation")
	}
	return runMyGoWindowProbeKind(pid, peer, switchDisplays, watchOnly, args...)
}

func runMyGoAccountWindowProbe(pid int, peer ident.PeerInfo, receiverRoute nat.ProbeResult, width, height int, expected ...string) ([]byte, error) {
	transport := os.Getenv("OGV_DESKTOP_TEST_EXPECT_TRANSPORT")
	if transport == "" {
		transport = "ICE 直连"
	}
	// The viewer shows the pair in the opposite order to the receiver's observation.
	args := []string{"-ExpectedEncryption", "DTLS", "-ExpectedTransport", transport,
		"-ExpectedICEPair", receiverRoute.RemoteCandidate + " / " + receiverRoute.LocalCandidate}
	switch receiverRoute.AddressFamily {
	case "IPv4", "IPv6":
		args = append(args, "-ExpectedIPVersion", receiverRoute.AddressFamily)
	case "mixed":
		args = append(args, "-ExpectedIPVersion", "IPv4 / IPv6")
	}
	return runMyGoWindowProbeSize(pid, peer, false, false, width, height, append(args, expected...)...)
}

func runMyGoWindowProbeKind(pid int, peer ident.PeerInfo, switchDisplays, watchOnly bool, expected ...string) ([]byte, error) {
	return runMyGoWindowProbeSize(pid, peer, switchDisplays, watchOnly, fixtureWidth, fixtureHeight, expected...)
}

func runMyGoWindowProbeSize(pid int, peer ident.PeerInfo, switchDisplays, watchOnly bool, width, height int, expected ...string) ([]byte, error) {
	args := []string{"-ExpectedDeviceId", peer.DeviceID, "-ExpectedVersion", peer.Version,
		"-ExpectedOS", peer.OS, "-ExpectedCodec", peer.Encoder,
		"-ExpectedResolution", fmt.Sprintf("%d × %d", width, height)}
	if switchDisplays {
		if peer.DisplayRefreshHz != 0 && !watchOnly {
			args = append(args, "-CheckDisplayModes")
		}
		args = append(args,
			"-ExpectedInitialDisplay", "显示屏 1（"+fixtureDisplayName+"）",
			"-ExpectedNextDisplay", "显示屏 2（"+fixtureNextName+"）",
			"-ExpectedNextResolution", fmt.Sprintf("%d × %d", fixtureNextWidth, fixtureNextHeight))
	}
	if watchOnly {
		args = append(args, "-ExpectWatch")
	}
	return runMyGoScopedWindowProbe(context.Background(), pid, append(args, expected...)...)
}

func runMyGoScopedWindowProbe(parent context.Context, pid int, args ...string) ([]byte, error) {
	script, err := filepath.Abs(filepath.Join("..", "..", "tools", "smoke_mygo_window.ps1"))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "pwsh", "-NoProfile", "-NonInteractive",
		"-File", script, "-SessionProcessId", strconv.Itoa(pid))
	cmd.Args = append(cmd.Args, args...)
	// A console attached after the panel opens would blur the test
	// window and dismiss the local controls, as designed.
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	return out, err
}

func waitForMyGoPresentation(l *mygoFixtureLog, done <-chan struct{}, deadline time.Time) error {
	return waitForMyGoPresentationSize(l, done, deadline, fixtureWidth, fixtureHeight)
}

func waitForMyGoPresentationSize(l *mygoFixtureLog, done <-chan struct{}, deadline time.Time, width, height int) error {
	want := []byte(fmt.Sprintf("OpenGV first frame presented: %d × %d", width, height))
	until := time.NewTimer(time.Until(deadline))
	defer until.Stop()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		l.mu.Lock()
		shown := bytes.Contains(l.buf.Bytes(), want)
		l.mu.Unlock()
		if shown {
			return nil
		}
		select {
		case <-done:
			return fmt.Errorf("MyGo child exited before presenting a frame")
		case <-until.C:
			return fmt.Errorf("MyGo window did not accept the decoded frame")
		case <-tick.C:
		}
	}
}

func TestMyGoModernLoopback(t *testing.T) {
	if os.Getenv("OGV_TEST_NV_CODECS") != "1" || os.Getenv("OGV_MYGO_TEST_CLIENT") == "" {
		t.Skip("requires GPU and built client")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "generate.exe")
	if b, err := exec.Command("g++", "-std=c++17", "-DOGV_LOOPBACK", "-O2", "../../internal/media/codec_fixture.cc", "-o", exe, "-ld3d11", "-ldxgi", "-lmfplat", "-lmfuuid", "-lmfreadwrite", "-lole32", "-loleaut32", "-luuid", "-luser32", "-lgdi32").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, b)
	}
	for name, codec := range map[string]byte{"av1": proto.AV1, "hevc": proto.HEVC} {
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command(exe, name)
			cmd.Dir = dir
			if b, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, b)
			}
			au, err := os.ReadFile(filepath.Join(dir, "idr.bin"))
			if err != nil {
				t.Fatal(err)
			}
			runMyGoPlayback(t, false, false, false, true, nil, proto.PackVideo(codec, true, au))
		})
	}
}

// Exercise the same title bar and panel on an actual narrow window. Resize
// only the ready HWND belonging to this fixture; never move or activate it.
func resizeMyGoFixture(t *testing.T, pid int, hwnd uintptr) {
	t.Helper()
	if hwnd == 0 || sessionWindowPID(hwnd) != pid {
		t.Fatal("invalid test window")
	}
	getDPI := sessionUser32.NewProc("GetDpiForWindow")
	if err := getDPI.Find(); err != nil {
		t.Skip("needs per-window DPI reporting")
	}
	dpi, _, _ := getDPI.Call(hwnd)
	if dpi < 96 || dpi > 768 {
		t.Fatalf("invalid window DPI %d", dpi)
	}
	const noMoveOrActivate = 0x0002 | 0x0004 | 0x0010 | 0x0200
	if sessionWindowPID(hwnd) != pid {
		t.Fatal("lost compact fixture")
	}
	if ok, _, err := sessionUser32.NewProc("SetWindowPos").Call(hwnd, 0, 0, 0, sessionMinWidth*dpi/96, sessionMinHeight*dpi/96, noMoveOrActivate); ok == 0 {
		t.Fatal(err)
	}
	var rect struct{ left, top, right, bottom int32 }
	if ok, _, err := sessionUser32.NewProc("GetClientRect").Call(hwnd, uintptr(unsafe.Pointer(&rect))); ok == 0 {
		t.Fatal(err)
	}
	if sessionWindowPID(hwnd) != pid {
		t.Fatal("window changed during resize")
	}
	w, h := int(rect.right)*96/int(dpi), int(rect.bottom)*96/int(dpi)
	t.Logf("compact client: %dx%d DIP, window DPI %d", w, h, dpi)
	if w < 400 || w > 520 || h < 240 || h > 340 {
		t.Fatalf("unexpected compact bounds: %+v", rect)
	}
}

// Only a -TestUIStall build emits this marker. Require new decoded presents
// while the actual GUI callback is blocked, not redraws or queued work.
func checkUIStall(log string) error {
	const marker = "OpenGV test UI stall 420 ms: "
	_, tail, ok := strings.Cut(log, marker)
	n, _, hasUnit := strings.Cut(tail, " new DXGI frames")
	frames, err := strconv.Atoi(n)
	if !ok || !hasUnit || err != nil || frames < 2 || strings.Contains(tail, marker) {
		return fmt.Errorf("expected one UI pause with multiple new DXGI presentations, got %d", frames)
	}
	return nil
}
