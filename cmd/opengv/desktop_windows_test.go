//go:build windows

package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/sctp"
	"github.com/pion/turn/v5"

	"opengv/internal/account"
	"opengv/internal/ident"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

// TestMyGoAccountDesktopLoopback uses the real account broker, both ends of
// the encrypted ICE transport, native H.264 decode, and a real MyGo window.
// Its synthetic receiver emits generated pixels; it never captures a desktop
// or injects OS input. The installed application has no fixture switch.
func TestMyGoAccountDesktopLoopback(t *testing.T) {
	runMyGoDesktopFixture(t, "directory", myGoDesktopFixtureOptions{})
}

func TestMyGoIDDesktopLoopback(t *testing.T) {
	for _, kind := range []string{"consent", "temporary", "permanent"} {
		t.Run(kind, func(t *testing.T) { runMyGoDesktopFixture(t, kind, myGoDesktopFixtureOptions{}) })
	}
}

func TestMyGoTURNDesktopLoopback(t *testing.T) {
	runMyGoDesktopFixture(t, "directory", myGoDesktopFixtureOptions{loopbackRelay: true})
}

// Only the controller signs in. Check direct ICE after local consent and
// one-sided TURN after a one-time password; the guest never has TURN credentials.
func TestMyGoGuestDesktopLoopback(t *testing.T) {
	t.Run("consent-direct", func(t *testing.T) {
		runMyGoDesktopFixture(t, "consent", myGoDesktopFixtureOptions{guest: true})
	})
	t.Run("consent-direct-only", func(t *testing.T) {
		runMyGoDesktopFixture(t, "consent", myGoDesktopFixtureOptions{
			guest: true, brokerICE: true, directOnly: true, inputDisconnect: true,
		})
	})
	t.Run("temporary-controller-relay", func(t *testing.T) {
		runMyGoDesktopFixture(t, "temporary", myGoDesktopFixtureOptions{guest: true, loopbackRelay: true})
	})
}

// Exercise the production child with real Media Foundation output whose
// coded height or stride is padded, after one actual consent exchange.
func TestMyGoDesktopPaddedFirstFrame(t *testing.T) {
	for _, wh := range [][2]int{{1920, 1080}, {1366, 768}} {
		t.Run(fmt.Sprintf("%dx%d", wh[0], wh[1]), func(t *testing.T) {
			t.Setenv("OGV_DESKTOP_TEST_SERVER", "")
			t.Setenv("OGV_DESKTOP_TEST_DYNAMIC_ICE", "")
			runMyGoDesktopFixture(t, "consent", myGoDesktopFixtureOptions{width: wh[0], height: wh[1]})
		})
	}
}

// The peer completes consent and negotiation, then answers control pings while
// withholding video. Exercise the production first-frame deadline, not EOF.
func TestMyGoDesktopFirstFrameTimeout(t *testing.T) {
	t.Setenv("OGV_DESKTOP_TEST_SERVER", "")
	t.Setenv("OGV_DESKTOP_TEST_DYNAMIC_ICE", "")
	runMyGoDesktopFixture(t, "consent", myGoDesktopFixtureOptions{noVideo: true})
}

// The admitted receiver finishes display selection but never starts capture.
// Its valid control messages are independent of OS screen capture or input.
func TestMyGoDesktopMediaSetupFailure(t *testing.T) {
	t.Setenv("OGV_DESKTOP_TEST_SERVER", "")
	t.Setenv("OGV_DESKTOP_TEST_DYNAMIC_ICE", "")
	runMyGoDesktopFixture(t, "consent", myGoDesktopFixtureOptions{noMediaSetup: true})
}

// The production controller child requests broker ICE only after the receiver
// accepts. Both peers stay on this Windows host and the receiver sends synthetic video.
func TestMyGoDesktopBrokerICEAfterConsent(t *testing.T) {
	runMyGoDesktopFixture(t, "consent", myGoDesktopFixtureOptions{brokerICE: true, width: 1366, height: 768})
}

// Exercise the production Windows input surface over a consented local ICE
// session. The receiver records messages without injecting them into Windows.
func TestMyGoDesktopInputAndReceiverDisconnect(t *testing.T) {
	runMyGoDesktopFixture(t, "consent", myGoDesktopFixtureOptions{brokerICE: true, inputDisconnect: true})
}

// Both sides request only the current STUN manifest after consent, even
// when it also advertises TURN. Input is recorded, not injected on the receiver.
func TestMyGoDesktopDirectOnlyAfterConsent(t *testing.T) {
	runMyGoDesktopFixture(t, "consent", myGoDesktopFixtureOptions{
		brokerICE: true, directOnly: true, inputDisconnect: true, width: 1366, height: 768,
	})
}

type myGoDesktopFixtureOptions struct {
	directOnly                                  bool
	inputDisconnect                             bool
	guest, loopbackRelay, noVideo, noMediaSetup bool
	brokerICE                                   bool
	width, height                               int
}

func runMyGoDesktopFixture(t *testing.T, kind string, fixture myGoDesktopFixtureOptions) {
	t.Helper()
	if os.Getenv("OGV_MYGO_ACCOUNT_DESKTOP_TEST") != "1" {
		t.Skip("set OGV_MYGO_ACCOUNT_DESKTOP_TEST=1 on an interactive Windows desktop")
	}
	if fixture.loopbackRelay {
		t.Setenv("OGV_DESKTOP_TEST_SERVER", "") // Always use a local account service.
		t.Setenv("OGV_DESKTOP_TEST_EXPECT_TRANSPORT", "UDP relay")
	} else if fixture.guest {
		t.Setenv("OGV_DESKTOP_TEST_EXPECT_TRANSPORT", "ICE 直连")
	}
	var url string
	var api *account.Client
	var sender, receiver account.LoginResult
	var broker *consentICEBroker
	if fixture.brokerICE {
		t.Setenv("OGV_DESKTOP_TEST_EXPECT_TRANSPORT", "ICE 直连")
		manifest := account.RuntimeICEConfig{CredentialTTLSeconds: 60}
		if fixture.directOnly {
			service := startMyGoLoopbackTURN(t) // Also answers STUN Binding on this host.
			manifest.STUN, manifest.TURN, manifest.TURNEnabled = service.TURN, service.TURN, true
		}
		broker = setupConsentICEBroker(t, manifest, true, fixture.guest, nil)
		url, api, sender, receiver = broker.url, broker.api, broker.sender, broker.receiver
	} else if fixture.guest {
		url, api, sender = setupGuestDesktopFixture(t, true)
	} else {
		url, api, sender, receiver, _ = setupDesktopFixture(t, kind != "directory")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	child := startMyGoAccountChild(t, ctx, url)
	cmd, stdin, states := child.cmd, child.stdin, child.states
	output, done := &child.output, child.done

	peerInfo := ident.PeerInfo{
		DeviceName: "Account receiver",
		Version:    "0.0.1-test", OS: "Windows fixture", Encoder: "H.264 · Media Foundation",
	}
	width, height := fixture.width, fixture.height
	if width == 0 && height == 0 {
		width, height = fixtureWidth, fixtureHeight
	}
	var idr []byte
	if !fixture.noMediaSetup {
		idr = encodeMyGoFixture(t, width, height)
	}
	var ice, receiverICE desktopICE
	var err error
	switch {
	case fixture.loopbackRelay:
		ice = startMyGoLoopbackTURN(t)
		receiverICE = ice
	case fixture.brokerICE:
		ice.DirectOnly = fixture.directOnly
	case fixture.guest:
		ice = desktopICE{LoopbackOnly: true}
	case os.Getenv("OGV_DESKTOP_TEST_DYNAMIC_ICE") == "1":
		ice.RelayOnly = os.Getenv("OGV_DESKTOP_TEST_RELAY_ONLY") == "1"
	default:
		ice = fixtureDesktopICE(t)
		receiverICE = ice
	}
	if fixture.guest && !fixture.brokerICE {
		receiverICE = desktopICE{LoopbackOnly: true}
	}
	options, err := receiverICE.options()
	if err != nil {
		t.Fatalf("receiver ICE options: %s", myGoDesktopReason(err))
	}
	mode := account.DesktopTrusted
	var passwords *idPasswords
	if fixture.guest {
		mode = account.DesktopAsk
		passwords = newTemporaryIDPasswords()
	} else {
		passwords, err = newIDPasswords(t.TempDir(), receiver.Snapshot.DeviceID)
		if err != nil {
			t.Fatal(err)
		}
	}
	access, password := account.DesktopDirectory, ""
	switch kind {
	case "consent":
		access = account.DesktopIDAsk
	case "temporary":
		access, password = account.DesktopIDPassword, passwords.Temporary()
	case "permanent":
		access, password = account.DesktopIDPassword, "fixture permanent desktop password"
		if err := passwords.SetPermanent(password); err != nil {
			t.Fatal(err)
		}
	}
	receiverCtx, stopReceiver := context.WithCancel(ctx)
	receiverDone := make(chan error, 1)
	ready := make(chan string, 1)
	serveDone := make(chan myGoDesktopExit, 1)
	routes := make(chan nat.ProbeResult, 1)
	videoNegotiated, allowFrames := make(chan struct{}), make(chan struct{})
	var inputEvents chan proto.InputEvent
	if fixture.inputDisconnect {
		inputEvents = make(chan proto.InputEvent, 128)
	}
	disconnect := make(chan func(), 1)
	receiverIdle := make(chan struct{}, 1)
	var visible atomic.Bool
	var prompts atomic.Int32
	r := desktopReceiver{
		api: api, login: desktopLogin{receiver.Token, receiver.Snapshot.DeviceID}, guest: fixture.guest, mode: mode,
		options: options, passwords: passwords, decisions: make(chan desktopDecision, 1),
		authorize: func(ctx context.Context) (func(), error) { return func() {}, ctx.Err() },
		serve: func(ctx context.Context, p *nat.DesktopPeer, id, _ string, _ uint32, _ desktopExtraConsent) (err error) {
			start := time.Now()
			defer func() {
				// Snapshot the grant cause before acceptAccountDesktop closes the peer.
				cause := context.Cause(ctx)
				// A failed send closes the peer synchronously. The separate
				// monitor can still be scheduling the grant cancellation.
				if cause == nil {
					select {
					case <-p.Done():
						cause = nat.ErrDesktopClosed
					default:
					}
				}
				serveDone <- myGoDesktopExit{err, cause, time.Since(start)}
			}()
			if !visible.Load() || !desktopDeviceID(id) || (!fixture.guest && id != receiver.Snapshot.DeviceID) {
				return &myGoDesktopFault{step: "desktop started before visible inbound state or with another receiver ID"}
			}
			info := peerInfo
			info.DeviceID = id
			frames := (<-chan struct{})(allowFrames)
			if fixture.noMediaSetup {
				frames = nil // The fixture withholds server media parameters.
			}
			return serveMyGoDesktopVideo(ctx, p, idr, width, height, info, routes, videoNegotiated, frames, inputEvents)
		},
	}
	brokerICE := fixture.brokerICE || (!fixture.loopbackRelay && !fixture.guest && os.Getenv("OGV_DESKTOP_TEST_DYNAMIC_ICE") == "1")
	if fixture.directOnly {
		r.resolveDirect = func(ctx context.Context) (nat.ProbeOptions, error) {
			resolver := accountDesktopController{api: api, ice: ice}
			resolved, err := resolver.resolveDirectICE(ctx)
			if err != nil {
				return nat.ProbeOptions{}, err
			}
			return resolved.options()
		}
	} else if brokerICE {
		r.resolve = func(ctx context.Context) (nat.ProbeOptions, error) {
			resolver := accountDesktopController{api: api, ice: ice}
			resolved, err := resolver.resolveICE(ctx, receiver.Token)
			if err != nil {
				return nat.ProbeOptions{}, err
			}
			return resolved.options()
		}
	}
	decisions := make(chan func() bool, 1)
	go func() {
		wasActive := false
		receiverDone <- r.run(receiverCtx, func(s desktopReceiverState, shown chan struct{}) {
			if fixture.inputDisconnect {
				if shown != nil && s.active != nil {
					wasActive = true
					disconnect <- s.active.session.Disconnect
				} else if wasActive && s.active == nil {
					wasActive = false
					receiverIdle <- struct{}{}
				}
			}
			if s.request != nil {
				prompts.Add(1)
				allow := kind == "consent" && s.request.ByID
				if broker != nil {
					select {
					case decisions <- func() bool { return s.request.Decide(allow) }:
					default:
					}
				} else {
					_ = s.request.Decide(allow)
				}
			}
			if shown != nil {
				visible.Store(true)
				close(shown)
			}
			id := receiver.Snapshot.DeviceID
			if fixture.guest {
				id = s.guestID
			}
			if desktopDeviceID(id) {
				select {
				case ready <- id:
				default:
				}
			}
		})
	}()
	defer func() {
		// A failed UI probe bypasses the normal stop assertion. Only report an
		// exit already observed, not the cancellation caused by our own cleanup.
		if t.Failed() {
			select {
			case end := <-serveDone:
				t.Logf("synthetic receiver before cleanup: %s", end)
			default:
			}
		}
		stopReceiver()
		select {
		case err := <-receiverDone:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Errorf("receiver shutdown: %s", myGoDesktopReason(err))
			}
		case <-time.After(6 * time.Second):
			t.Error("desktop receiver did not release its workers")
		}
	}()
	var target string
	select {
	case target = <-ready:
	case err := <-receiverDone:
		receiverDone <- err
		t.Fatalf("desktop receiver startup: %s", myGoDesktopReason(err))
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	req := desktopChildRequest{
		Token: sender.Token, Self: sender.Snapshot.DeviceID,
		Target: target, Label: "Account receiver",
		ICE: ice, Access: access, Password: password, BrokerICE: brokerICE,
	}
	// Exercise both the wallpaper handoff and the older broker's no-image
	// path. With a wallpaper, the child should never send desktop pixels back.
	if kind == "directory" && fixture.loopbackRelay && !fixture.guest {
		req.Wallpaper = syntheticWallpaper(t, 64)
	}
	if err := json.NewEncoder(stdin).Encode(req); err != nil {
		t.Fatalf("send desktop child request: %s", myGoDesktopReason(err))
	}
	if broker != nil {
		decide := awaitDesktopFixture(t, ctx, decisions, "the receiver prompts for consent")
		awaitDesktopFixture(t, ctx, broker.polls, "first pending poll from the child")
		awaitDesktopFixture(t, ctx, broker.polls, "second pending poll from the child")
		if broker.gets.Load() != 0 || broker.posts.Load() != 0 {
			t.Fatal("the child fetched ICE before the receiver agreed")
		}
		if !decide() {
			t.Fatal("the receiver did not submit its consent")
		}
	}
	// The peer reached display selection (noMediaSetup) or finished media setup.
	select {
	case <-videoNegotiated:
	case end := <-serveDone:
		t.Fatalf("synthetic receiver stopped before negotiation: %s", end)
	case <-done:
		t.Fatal("child exited before the expected negotiation checkpoint")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case state := <-states:
		t.Fatalf("child reported state before any frame was released (window=%t)", state != nil)
	case end := <-serveDone:
		t.Fatalf("synthetic receiver stopped during the frame gate: %s", end)
	case <-time.After(150 * time.Millisecond):
	}
	if fixture.noVideo || fixture.noMediaSetup {
		want, probeFlag := sessionEndFirstFrameTimeout, "-ExpectFirstFrameTimeout"
		if fixture.noMediaSetup {
			want, probeFlag = sessionEndMediaSetupFailed, "-ExpectMediaSetupFailure"
		}
		if got := awaitDesktopFixture(t, ctx, child.ended, "pre-render terminal reason"); got != want {
			t.Fatalf("terminal reason = %q, want %q", got, want)
		}
		if awaitDesktopFixture(t, ctx, states, "terminal event without a rendered window") != nil {
			t.Fatal("reported a live session window without video")
		}
		if prompts.Load() != 1 || !visible.Load() {
			t.Fatalf("diagnosis did not follow exactly one visible consent: prompts=%d visible=%t", prompts.Load(), visible.Load())
		}
		route := awaitDesktopFixture(t, ctx, routes, "selected route before the pre-render failure")
		t.Logf("%s after one consent on selected route: %s %s/%s (%s)", want, route.Route, route.LocalCandidate, route.RemoteCandidate, route.AddressFamily)
		// The failure window remains open for its diagnosis, but media/control
		// must already be stopped on both sides, before the window is closed.
		assertMyGoDesktopFixtureStopped(t, serveDone, want == sessionEndFirstFrameTimeout)
		probe, err := runMyGoScopedWindowProbe(ctx, cmd.Process.Pid, probeFlag)
		if err != nil {
			t.Fatalf("pre-render failure window: %v\n%s", err, probe)
		}
		t.Logf("%s", probe)
		select {
		case <-done:
			if child.err != nil {
				t.Fatalf("close pre-render failure window: %v", child.err)
			}
		case <-time.After(8 * time.Second):
			t.Fatal("the child did not exit after closing the diagnosis window")
		}
		return
	}
	close(allowFrames)
	if err := waitForMyGoPresentationSize(output, done, time.Now().Add(35*time.Second), width, height); err != nil {
		t.Fatalf("real account session did not decode and present: %v", err)
	}
	win := awaitDesktopFixture(t, ctx, states, "owned MyGo window rendered its first frame")
	if win == nil || sessionWindowPID(win.hwnd) != cmd.Process.Pid {
		t.Fatal("session ended without an owned first-frame window")
	}
	if kind == "directory" && !fixture.guest && len(req.Wallpaper) == 0 {
		assertFixturePreview(t, win.preview)
	} else if win.preview != nil {
		t.Fatal("child sent an unexpected desktop preview")
	}
	if kind == "directory" && !fixture.loopbackRelay {
		assertMyGoWindowRecall(t, win, cmd.Process.Pid)
	}
	if os.Getenv("OGV_TEST_VIDEO_PIXELS") == "1" && width == fixtureWidth && height == fixtureHeight {
		verifyComposedFixture(t, cmd.Process.Pid, win.hwnd)
	}
	route := awaitDesktopFixture(t, ctx, routes, "selected account desktop route")
	t.Logf("Selected ICE route: %s %s/%s (%s)", route.Route, route.LocalCandidate, route.RemoteCandidate, route.AddressFamily)
	if broker != nil && (broker.gets.Load() != 2 || broker.posts.Load() != 0 || route.Route != "direct" ||
		route.LocalCandidate == "relay" || route.RemoteCandidate == "relay" ||
		(!fixture.directOnly && (route.LocalCandidate != "host" || route.RemoteCandidate != "host"))) {
		t.Fatalf("expected both sides to resolve direct ICE once after consent: GET=%d POST=%d", broker.gets.Load(), broker.posts.Load())
	}
	if ice.RelayOnly && route.Route != "relay" {
		t.Fatal("relay-only session selected a non-relay route")
	}
	if fixture.loopbackRelay {
		wantLocal := "relay"
		if fixture.guest {
			wantLocal = "host"
		}
		if route.LocalCandidate != wantLocal || route.RemoteCandidate != "relay" || route.AddressFamily != "IPv4" {
			t.Fatalf("expected IPv4 %s/relay from the receiver", wantLocal)
		}
	}
	probeInfo := peerInfo
	probeInfo.DeviceID = target
	if fixture.directOnly || fixture.loopbackRelay {
		args := []string{}
		if fixture.directOnly {
			// This fixture has no NAT. Match the observed IP family, but
			// require host candidates; do not label it as IPv4 hole punching.
			if route.LocalCandidate != "host" || route.RemoteCandidate != "host" {
				t.Fatal("strict same-machine fixture did not select host candidates")
			}
			evidence := "IPv4 主机候选直连"
			if route.AddressFamily == "IPv6" {
				evidence = "IPv6 直连"
			} else if route.AddressFamily != "IPv4" {
				t.Fatal("strict same-machine fixture selected an unexpected address family")
			}
			args = append(args, "-ExpectedICEPolicy", "仅直连（禁用 TURN）", "-ExpectedPathEvidence", evidence)
		} else {
			args = append(args, "-ExpectedPathEvidence", "TURN 中继")
		}
		if fixture.inputDisconnect {
			args = append(args, "-KeepSessionOpen")
		}
		probe, err := runMyGoAccountWindowProbe(cmd.Process.Pid, probeInfo, route, width, height, args...)
		if err != nil {
			t.Fatalf("account MyGo window path evidence: %v\n%s", err, probe)
		}
		t.Logf("%s MyGo path evidence:\n%s", kind, probe)
	}
	if fixture.inputDisconnect {
		if win.live.Err() != nil || sessionWindowPID(win.hwnd) != cmd.Process.Pid {
			t.Fatal("the original session window was not live before the input check")
		}
		checkMyGoWindowInput(t, win.hwnd, cmd.Process.Pid, inputEvents)
		// Use the same cancel callback exposed by the receiver's Disconnect button.
		stopSession := awaitDesktopFixture(t, ctx, disconnect, "receiver's disconnect callback")
		select {
		case end := <-serveDone:
			t.Fatalf("synthetic receiver stopped before Disconnect: %s", end)
		default:
		}
		stopSession()
		assertMyGoDesktopFixtureStopped(t, serveDone, false)
		awaitDesktopFixture(t, ctx, receiverIdle, "receiver cleared the active session")
		if reason := awaitDesktopFixture(t, ctx, child.ended, "post-render session end"); reason != "" {
			t.Fatalf("established session ended with setup-only reason %q", reason)
		}
		if awaitDesktopFixture(t, ctx, states, "controller retired its session window") != nil || win.show() == nil {
			t.Fatal("a disconnected session remained active in the controller")
		}
		if sessionWindowPID(win.hwnd) != cmd.Process.Pid {
			t.Fatal("the rendered controller window vanished before it could display the end state")
		}
		probe, err := runMyGoScopedWindowProbe(ctx, cmd.Process.Pid, "-ExpectReceiverDisconnect")
		if err != nil {
			t.Fatalf("disconnected MyGo window: %v\n%s", err, probe)
		}
		t.Logf("%s", probe)
	} else if !fixture.loopbackRelay && !fixture.directOnly {
		probe, err := runMyGoAccountWindowProbe(cmd.Process.Pid, probeInfo, route, width, height)
		if err != nil {
			t.Fatalf("account MyGo window probe: %v\n%s", err, probe)
		}
		t.Logf("%s MyGo window probe:\n%s", kind, probe)
	}
	if (kind == "consent" && prompts.Load() != 1) || (kind != "consent" && prompts.Load() != 0) {
		t.Fatalf("%s prompted %d times", kind, prompts.Load())
	}
	if kind == "temporary" && passwords.Verify(password) {
		t.Fatal("temporary desktop password was reusable")
	}
	select {
	case <-done:
		if child.err != nil {
			t.Fatalf("close account session window: %v", child.err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("the child did not exit after closing the public-session window")
	}
	if !fixture.inputDisconnect {
		if awaitDesktopFixture(t, ctx, states, "ended MyGo session") != nil || win.show() == nil {
			t.Fatal("an ended session retained the ready state")
		}
		assertMyGoDesktopFixtureStopped(t, serveDone, false)
	}
	if !fixture.guest {
		if err := api.SetDesktopReceiver(context.Background(), receiver.Token, account.DesktopOff); err != nil {
			t.Fatalf("disable desktop receiver: %s", myGoDesktopReason(err))
		}
	}
}

// The test can run against a remote broker. Never format arbitrary errors,
// control bodies or peer metadata into receiver diagnostics.
type myGoDesktopFault struct {
	step string // fixture-owned label, optionally a numeric message type
	err  error
}

func (e *myGoDesktopFault) Error() string {
	if e.err == nil {
		return e.step
	}
	return e.step + ": " + myGoDesktopReason(e.err)
}

func (e *myGoDesktopFault) Unwrap() error { return e.err }

func myGoDesktopReason(err error) string {
	if err == nil {
		return "none"
	}
	if fault, ok := err.(*myGoDesktopFault); ok {
		return fault.Error()
	}
	for _, known := range []error{context.Canceled, context.DeadlineExceeded, io.EOF, io.ErrClosedPipe,
		net.ErrClosed, sctp.ErrStreamClosed, sctp.ErrPayloadDataStateNotExist, nat.ErrDesktopClosed, nat.ErrDesktopBackpressure, nat.ErrDesktopNotAdmitted,
		errDesktopRevoked, account.ErrSession, account.ErrService, account.ErrDesktopConflict, account.ErrDesktopUnavailable} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return fmt.Sprintf("%T", err)
}

type myGoDesktopExit struct {
	err, cause error
	elapsed    time.Duration
}

func (end myGoDesktopExit) String() string {
	return fmt.Sprintf("elapsed=%s result=%s grant-context=%s", end.elapsed.Round(time.Millisecond),
		myGoDesktopReason(end.err), myGoDesktopReason(end.cause))
}

func myGoDesktopStopped(err error) bool {
	return err == nil || errors.Is(err, context.Canceled) || errors.Is(err, io.EOF) || errors.Is(err, nat.ErrDesktopClosed)
}

// The 18 s first-frame timer can fire on the same tick as a ping. The
// admitted peer may close SCTP between ReadControl and WriteControl. Only
// count that final pong as teardown after the child has reported the exact
// timeout, never an early close, a video failure or an unrelated send error.
func (end myGoDesktopExit) finalPong(firstFrameTimeout bool) bool {
	var fault *myGoDesktopFault
	return firstFrameTimeout && end.elapsed >= 18*time.Second && errors.Is(end.cause, nat.ErrDesktopClosed) &&
		errors.As(end.err, &fault) && fault.step == "send pong" &&
		(errors.Is(fault.err, sctp.ErrPayloadDataStateNotExist) || errors.Is(fault.err, sctp.ErrStreamClosed) ||
			errors.Is(fault.err, io.ErrClosedPipe))
}

func TestDesktopFinalPong(t *testing.T) {
	pong := func(err error) error { return &myGoDesktopFault{"send pong", err} }
	end := myGoDesktopExit{pong(fmt.Errorf("state: %w", sctp.ErrPayloadDataStateNotExist)), nat.ErrDesktopClosed, 18 * time.Second}
	if !end.finalPong(true) || end.finalPong(false) {
		t.Fatal("wrong timeout classification")
	}
	for _, bad := range []myGoDesktopExit{
		{end.err, end.cause, end.elapsed - 1},
		{end.err, nil, end.elapsed},
		{&myGoDesktopFault{"write video", sctp.ErrStreamClosed}, end.cause, end.elapsed},
		{pong(nat.ErrDesktopBackpressure), end.cause, end.elapsed},
		{pong(errors.New("unrelated error")), end.cause, end.elapsed},
	} {
		if bad.finalPong(true) {
			t.Fatal("masked receiver failure:", bad)
		}
	}
}

func assertMyGoDesktopFixtureStopped(t *testing.T, serveDone <-chan myGoDesktopExit, firstFrameTimeout bool) {
	t.Helper()
	select {
	case end := <-serveDone:
		if !myGoDesktopStopped(end.err) && !end.finalPong(firstFrameTimeout) {
			t.Fatalf("synthetic receiver ended: %s", end)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("synthetic receiver still held its transport")
	}
}

// Observe the original rendered window, not a synthetic focusable UIA element.
// Windows decides whether a background process may put a window in front.
// OGV_MYGO_REQUIRE_FOREGROUND=1 makes actual foreground success mandatory.
func assertMyGoWindowRecall(t *testing.T, win *renderedDesktopWindow, pid int) {
	t.Helper()
	if win == nil || sessionWindowPID(win.hwnd) != pid {
		t.Fatal("wrong MyGo window before minimize")
	}
	waitFor := func(what string, check func() bool) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for !check() {
			if time.Now().After(deadline) {
				t.Fatalf("owned window did not %s: pid=%d hwnd=%#x", what, pid, win.hwnd)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	iconic := func() bool { v, _, _ := sessionIsIconic.Call(win.hwnd); return v != 0 }
	getForeground := sessionUser32.NewProc("GetForegroundWindow")
	foreground := func() uintptr { h, _, _ := getForeground.Call(); return h }
	const swMinimize = 6
	if ok, _, err := sessionShowWindowAsync.Call(win.hwnd, swMinimize); ok == 0 {
		t.Fatalf("minimize test child: %v", err)
	}
	waitFor("minimize", iconic)
	callerWasForeground := sessionWindowPID(foreground()) == os.Getpid()
	err := win.show()
	if err != nil && !errors.Is(err, errSessionForeground) {
		t.Fatalf("recall of live owned window: %v", err)
	}
	waitFor("restore the same window", func() bool { return sessionWindowPID(win.hwnd) == pid && !iconic() })
	if err != nil {
		if callerWasForeground || os.Getenv("OGV_MYGO_REQUIRE_FOREGROUND") == "1" {
			t.Fatalf("strict foreground recall: %v", err)
		}
		t.Logf("same MyGo window restored; Windows did not grant the background caller foreground activation: pid=%d hwnd=%#x", pid, win.hwnd)
		return
	}
	waitFor("become the foreground window", func() bool { return foreground() == win.hwnd && sessionWindowPID(win.hwnd) == pid })
	t.Logf("same rendered MyGo window restored in foreground: pid=%d hwnd=%#x", pid, win.hwnd)
}

func startMyGoLoopbackTURN(t *testing.T) desktopICE {
	t.Helper()
	listener, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("open loopback TURN listener: %s", myGoDesktopReason(err))
	}
	t.Cleanup(func() { _ = listener.Close() })
	const realm, user = "opengv.test", "mygo-fixture"
	password := account.NewSecret()
	server, err := turn.NewServer(turn.ServerConfig{
		Realm: realm,
		AuthHandler: func(req *turn.RequestAttributes) (string, []byte, bool) {
			if req.Username != user || req.Realm != realm {
				return "", nil, false
			}
			return user, turn.GenerateAuthKey(user, realm, password), true
		},
		PacketConnConfigs: []turn.PacketConnConfig{{
			PacketConn: listener,
			RelayAddressGenerator: &turn.RelayAddressGeneratorStatic{
				RelayAddress: net.IPv4(127, 0, 0, 1), Address: "127.0.0.1",
			},
		}},
	})
	if err != nil {
		t.Fatalf("start loopback TURN: %s", myGoDesktopReason(err))
	}
	t.Cleanup(func() { _ = server.Close() })
	return desktopICE{TURN: listener.LocalAddr().String(), TURNUser: user, TURNPassword: password, LoopbackOnly: true, RelayOnly: true}
}

func serveMyGoDesktopVideo(ctx context.Context, p *nat.DesktopPeer, idr []byte, width, height int, peer ident.PeerInfo, routes chan<- nat.ProbeResult, negotiated chan<- struct{}, allowFrames <-chan struct{}, input chan<- proto.InputEvent) error {
	route, err := p.Route()
	if err != nil {
		return &myGoDesktopFault{"read route", err}
	}
	select {
	case routes <- route:
	default:
	}
	if err := p.WriteControl(ctx, proto.CtrlHostInfo, proto.Blob([]byte("Account receiver"))); err != nil {
		return &myGoDesktopFault{"send host info", err}
	}
	if err := p.WriteControl(ctx, proto.CtrlDisplayList, proto.DisplayList([]proto.DisplayDesc{{
		ID: 0, Name: fmt.Sprintf("Fixture %d × %d", width, height), Width: uint32(width), Height: uint32(height), Primary: 1,
	}})); err != nil {
		return &myGoDesktopFault{"send display list", err}
	}
	msg, err := p.ReadControl(ctx)
	if err != nil {
		return &myGoDesktopFault{"read display selection", err}
	}
	if msg.Type != proto.CtrlSelectDisplay || len(msg.Payload) != 4 || binary.LittleEndian.Uint32(msg.Payload) != 0 {
		return &myGoDesktopFault{step: fmt.Sprintf("invalid display selection: type=%d", msg.Type)}
	}
	if allowFrames == nil {
		// Keep the transport open while the controller reports media setup
		// timeout and closes it. This is a capture stall, not peer EOF.
		close(negotiated)
		m, err := p.ReadControl(ctx)
		if err == nil {
			return &myGoDesktopFault{step: fmt.Sprintf("unexpected control before media: type=%d", m.Type)}
		}
		return &myGoDesktopFault{"wait for media timeout", err}
	}
	if err := p.WriteControl(ctx, proto.CtrlServerInfo, (proto.ServerInfo{
		Width: uint32(width), Height: uint32(height), FPS: 30, BitrateKbps: 4_000,
	}).Marshal()); err != nil {
		return &myGoDesktopFault{"send server info", err}
	}
	if err := p.WriteControl(ctx, proto.CtrlVideoCodecData, proto.Blob(nil)); err != nil {
		return &myGoDesktopFault{"send codec data", err}
	}
	blob, err := json.Marshal(peer)
	if err != nil {
		return &myGoDesktopFault{"encode peer info", err}
	}
	if err := p.WriteControl(ctx, proto.CtrlPeerInfo, proto.Blob(blob)); err != nil {
		return &myGoDesktopFault{"send peer info", err}
	}
	close(negotiated)
	// A failed writer must wake ReadControl even with a healthy control
	// channel. A normal Stop, in turn, wakes a gated or active writer.
	stream, stop := context.WithCancelCause(ctx)
	feedDone := make(chan struct{})
	var writeFault *myGoDesktopFault // read only after <-feedDone
	go func() {
		defer close(feedDone)
		select {
		case <-allowFrames:
		case <-stream.Done():
			return
		}
		ticker := time.NewTicker(33 * time.Millisecond)
		defer ticker.Stop()
		var blocked time.Time
		for id := uint16(1); ; id++ {
			err := p.WriteVideoFrame(stream, id, idr)
			switch {
			case err == nil:
				blocked = time.Time{}
			case errors.Is(err, nat.ErrDesktopBackpressure):
				// Every fixture frame is an IDR. Drop this one, advance its ID
				// and retry on the next tick, but never accept a frozen stream.
				if blocked.IsZero() {
					blocked = time.Now()
				} else if time.Since(blocked) >= 3*time.Second {
					writeFault = &myGoDesktopFault{"video stalled", err}
					stop(writeFault)
					return
				}
			default:
				writeFault = &myGoDesktopFault{"write video", err}
				stop(writeFault)
				return
			}
			select {
			case <-ticker.C:
			case <-stream.Done():
				return
			}
		}
	}()
	err = serveMyGoDesktopControl(stream, p, input)
	stop(nil)
	<-feedDone
	if writeFault != nil && myGoDesktopStopped(err) {
		// Send can also close peer.Done before returning. Retain a racing
		// write for diagnosis without turning normal teardown into a failure.
		if context.Cause(stream) == writeFault {
			return writeFault
		}
		if !myGoDesktopStopped(writeFault) {
			return &myGoDesktopFault{"concurrent " + writeFault.Error(), err}
		}
	}
	return err
}

func serveMyGoDesktopControl(ctx context.Context, p *nat.DesktopPeer, input chan<- proto.InputEvent) error {
	for {
		m, err := p.ReadControl(ctx)
		if err != nil {
			return &myGoDesktopFault{"read control", err}
		}
		switch m.Type {
		case proto.CtrlPing:
			if err := p.WriteControl(ctx, proto.CtrlPong, nil); err != nil {
				return &myGoDesktopFault{"send pong", err}
			}
		case proto.CtrlKeyframe:
		case proto.CtrlInputEvent:
			if input == nil {
				return &myGoDesktopFault{step: "unexpected input in video-only fixture"}
			}
			event, err := proto.ParseInputEvent(m.Payload)
			if err != nil {
				return &myGoDesktopFault{"parse input", err}
			}
			select {
			case input <- event:
			default:
				return &myGoDesktopFault{step: "desktop input recorder overflow"}
			}
		default:
			return &myGoDesktopFault{step: fmt.Sprintf("unexpected control in desktop fixture: type=%d", m.Type)}
		}
	}
}
