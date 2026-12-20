package main

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/account"
	"opengv/internal/nat"
	"opengv/internal/proto"
)

func setupDesktopAppFixture(t *testing.T) (string, *account.Client, account.LoginResult, account.LoginResult, string) {
	t.Helper()
	return setupDesktopFixture(t, false)
}

func setupDesktopFixture(t *testing.T, independent bool) (string, *account.Client, account.LoginResult, account.LoginResult, string) {
	t.Helper()
	return setupDesktopFixtureBudget(t, independent, "0")
}

func setupDesktopFixtureBudget(t *testing.T, independent bool, maxBytes string) (string, *account.Client, account.LoginResult, account.LoginResult, string) {
	t.Helper()
	url, user, password := os.Getenv("OGV_DESKTOP_TEST_SERVER"), os.Getenv("OGV_DESKTOP_TEST_USER"), ""
	stateDir := os.Getenv("OGV_DESKTOP_TEST_STATE_DIR")
	if url == "" {
		stateDir = t.TempDir()
	}
	controllerID, receiverID, err := loadDesktopFixtureInstallations(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	var api *account.Client
	var receiverUser, receiverPassword string
	if url != "" {
		raw, readErr := os.ReadFile(os.Getenv("OGV_DESKTOP_TEST_PASSWORD_FILE"))
		if readErr != nil {
			t.Fatal(readErr)
		}
		password = strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
		clear(raw)
		api, err = account.NewClient(url, false)
		if independent {
			receiverUser = os.Getenv("OGV_DESKTOP_TEST_RECEIVER_USER")
			if receiverUser == "" || receiverUser == user {
				t.Fatal("provide a different OGV_DESKTOP_TEST_RECEIVER_USER for cross-account ID verification")
			}
			raw, readErr := os.ReadFile(os.Getenv("OGV_DESKTOP_TEST_RECEIVER_PASSWORD_FILE"))
			if readErr != nil {
				t.Fatal(readErr)
			}
			receiverPassword = strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
			clear(raw)
		}
	} else {
		limit, limitErr := account.ParseRelayBandwidth(maxBytes)
		if limitErr != nil {
			t.Fatal(limitErr)
		}
		db, openErr := account.OpenServerWithRelayBandwidth(t.TempDir(), limit)
		if openErr != nil {
			t.Fatal(openErr)
		}
		t.Cleanup(func() { _ = db.Close() })
		user, password = "desktopfixture", account.NewSecret()
		if err := db.AddUser(user, password); err != nil {
			t.Fatal(err)
		}
		if independent {
			receiverUser, receiverPassword = "desktopreceiver", account.NewSecret()
			if err := db.AddUser(receiverUser, receiverPassword); err != nil {
				t.Fatal(err)
			}
		}
		srv := httptest.NewServer(db)
		t.Cleanup(srv.Close)
		url = srv.URL
		api, err = account.NewClient(url, true)
	}
	if err != nil {
		t.Fatal(err)
	}
	login := func(user, password, installation, name string) account.LoginResult {
		t.Helper()
		v, err := api.Login(t.Context(), account.LoginRequest{
			Username: user, Password: password, Installation: installation, DeviceName: name,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := api.Logout(ctx, v.Token); err != nil && !errors.Is(err, account.ErrSession) {
				t.Errorf("log out %s: %v", name, err)
			}
		})
		return v
	}
	if !independent {
		receiverUser, receiverPassword = user, password
	}
	sender := login(user, password, controllerID, "Fixture controller")
	receiver := login(receiverUser, receiverPassword, receiverID, "Fixture receiver")
	return url, api, sender, receiver, password
}

// Remote smoke tests run serially with dedicated accounts and share a durable
// test-only directory. Logging out revokes the token but retains enrollment.
func loadDesktopFixtureInstallations(dir string) (controller, receiver string, err error) {
	if !filepath.IsAbs(dir) {
		return "", "", errors.New("set OGV_DESKTOP_TEST_STATE_DIR to an absolute directory reserved for the test suite")
	}
	controller, err = account.LoadInstallation(filepath.Join(dir, "controller"))
	if err != nil {
		return "", "", fmt.Errorf("load controller test installation: %w", err)
	}
	receiver, err = account.LoadInstallation(filepath.Join(dir, "receiver"))
	if err != nil {
		return "", "", fmt.Errorf("load receiver test installation: %w", err)
	}
	if controller == receiver {
		return "", "", errors.New("controller and receiver fixtures must use separate installations")
	}
	return controller, receiver, nil
}

func TestDesktopFixtureInstallationReuse(t *testing.T) {
	dir := t.TempDir()
	controller, receiver, err := loadDesktopFixtureInstallations(dir)
	if err != nil || !account.ValidSecret(controller) || !account.ValidSecret(receiver) || controller == receiver {
		t.Fatalf("invalid test installation pair: %v", err)
	}
	if a, b, err := loadDesktopFixtureInstallations(dir); err != nil || a != controller || b != receiver {
		t.Fatalf("test installation markers changed: %v", err)
	}
	if a, b, err := loadDesktopFixtureInstallations(t.TempDir()); err != nil || a == controller || b == receiver {
		t.Fatalf("test state directories are not isolated: %v", err)
	}
	if _, _, err := loadDesktopFixtureInstallations(""); err == nil {
		t.Fatal("expected explicit state directory for public acceptance")
	}
}

func fixtureDesktopICE(t *testing.T) desktopICE {
	t.Helper()
	if os.Getenv("OGV_DESKTOP_TEST_PUBLIC_ICE") != "1" {
		return desktopICE{LoopbackOnly: true}
	}
	f := desktopICEFlags{value: desktopICE{
		STUN: os.Getenv("OGV_DESKTOP_TEST_STUN"), TURN: os.Getenv("OGV_DESKTOP_TEST_TURN"),
		TURNUser: os.Getenv("OGV_DESKTOP_TEST_TURN_USER"),
	}, passwordFile: os.Getenv("OGV_DESKTOP_TEST_TURN_PASSWORD_FILE")}
	f.value.RelayOnly = os.Getenv("OGV_DESKTOP_TEST_RELAY_ONLY") == "1"
	ice, err := f.read()
	if err != nil {
		t.Fatal(err)
	}
	return ice
}

func awaitDesktopFixture[T any](t *testing.T, ctx context.Context, ch <-chan T, stage string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-ctx.Done():
		t.Fatalf("%s: %v", stage, ctx.Err())
		var zero T
		return zero
	}
}

// Use the production account receiver and controller with a synthetic peer.
// The fixture exchanges only a ping and a pong; it does not open desktop
// capture, a remote-control listener, or an OS input sink.
func TestDesktopReceiverConsentLoopback(t *testing.T) {
	local := os.Getenv("OGV_DESKTOP_TEST_SERVER") == ""
	type pathCase struct {
		name string
		mode account.DesktopMode
		turn bool
	}
	cases := []pathCase{{string(account.DesktopAsk), account.DesktopAsk, false}, {string(account.DesktopTrusted), account.DesktopTrusted, false}}
	if local {
		cases = append(cases, pathCase{"trusted-turn", account.DesktopTrusted, true})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mode := tc.mode
			options := nat.ProbeOptions{LoopbackOnly: true}
			if tc.turn {
				var err error
				options, err = startMyGoLoopbackTURN(t).options()
				if err != nil {
					t.Fatal(err)
				}
			}
			validRoute := func(p nat.ProbeResult) bool {
				if tc.turn {
					return !p.ConfirmedDirect() && p.Route == "relay" && (p.LocalCandidate == "relay" || p.RemoteCandidate == "relay")
				}
				return p.ConfirmedDirect() && p.LocalCandidate == "host" && p.RemoteCandidate == "host"
			}
			// The optional external smoke endpoint is never configured by this test.
			_, api, sender, receiver, _ := setupDesktopFixtureBudget(t, false, "1500000")
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			senderID, receiverID := sender.Snapshot.DeviceID, receiver.Snapshot.DeviceID
			key, err := account.NewViewKey()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := api.CreateDesktopInvitation(ctx, sender.Token, receiverID, key); !errors.Is(err, account.ErrDesktopUnavailable) {
				t.Fatalf("a fresh login was accepting desktop requests: %v", err)
			}

			type update struct {
				state desktopReceiverState
				ready chan struct{}
			}
			updates := make(chan update, 16)
			released := make(chan struct{}, 1)
			var authCalls, serveCalls atomic.Int32
			var visible atomic.Bool
			r := desktopReceiver{
				api: api, login: desktopLogin{receiver.Token, receiverID}, mode: mode,
				options: options, decisions: make(chan desktopDecision, 1),
				authorize: func(ctx context.Context) (func(), error) {
					authCalls.Add(1)
					return func() { released <- struct{}{} }, ctx.Err()
				},
				serve: func(ctx context.Context, peer *nat.DesktopPeer, id, name string, relayMax uint32, _ desktopExtraConsent) error {
					serveCalls.Add(1)
					if local && relayMax != 12000 {
						return fmt.Errorf("granted receiver cap = %d kbit/s, want 12000", relayMax)
					}
					if pair, err := peer.Route(); err != nil || !validRoute(pair) {
						return fmt.Errorf("unverified source route: %+v (%v)", pair, err)
					}
					if !visible.Load() || id != receiverID || name != "Fixture receiver" {
						return errors.New("receiver started without visible state or the authenticated identity")
					}
					m, err := peer.ReadControl(ctx)
					if err != nil {
						return err
					}
					if m.Type != proto.CtrlPing || len(m.Payload) != 0 {
						return errors.New("fixture expected only a ping")
					}
					if err := peer.WriteControl(ctx, proto.CtrlPong, nil); err != nil {
						return err
					}
					<-ctx.Done()
					return ctx.Err()
				},
			}
			rctx, stopReceiver := context.WithCancel(ctx)
			receiverDone := make(chan error, 1)
			go func() {
				receiverDone <- r.run(rctx, func(s desktopReceiverState, ready chan struct{}) {
					select {
					case updates <- update{s, ready}:
					case <-rctx.Done():
					}
				})
			}()
			defer func() {
				stopReceiver()
				select {
				case err := <-receiverDone:
					if err != nil && !errors.Is(err, context.Canceled) {
						t.Errorf("receiver stop: %v", err)
					}
				case <-time.After(5 * time.Second):
					t.Error("receiver did not release its worker and lease")
				}
			}()
			awaitDesktopFixture(t, ctx, updates, "receiver lease")

			pong := make(chan string, 1)
			startPilot := func() <-chan error {
				done := make(chan error, 1)
				go func() {
					done <- connectAccountDesktop(ctx, api, sender.Token, senderID, receiverID, r.options, func(string) {},
						func(ctx context.Context, v account.DesktopInvitation, p *nat.DesktopPeer) error {
							route, err := p.Route()
							if err != nil || !validRoute(route) || v.RelayMaxKbps != 0 ||
								v.Viewer.ID != senderID || v.Receiver.ID != receiverID || v.Mode != mode {
								return fmt.Errorf("unexpected authenticated loopback route: %+v (%v)", route, err)
							}
							if err := p.WriteControl(ctx, proto.CtrlPing, nil); err != nil {
								return err
							}
							m, err := p.ReadControl(ctx)
							if err != nil || m.Type != proto.CtrlPong || len(m.Payload) != 0 {
								return fmt.Errorf("fixture pong: type %d, error %v", m.Type, err)
							}
							pong <- v.ID
							<-ctx.Done()
							return ctx.Err()
						})
				}()
				return done
			}
			if mode == account.DesktopAsk {
				done := startPilot()
				for {
					u := awaitDesktopFixture(t, ctx, updates, "manual-consent prompt")
					if u.state.active != nil || authCalls.Load() != 0 || serveCalls.Load() != 0 {
						t.Fatal("manual mode started a session before consent")
					}
					if request := u.state.request; request != nil {
						if !request.Public || request.Peer != "Fixture controller（"+senderID+"）" || !request.Decide(false) {
							t.Fatal("manual prompt did not represent the authenticated requester")
						}
						break
					}
				}
				if err := awaitDesktopFixture(t, ctx, done, "explicit rejection"); !errors.Is(err, errDesktopDeclined) {
					t.Fatalf("the requester did not observe a local rejection: %v", err)
				}
				if authCalls.Load() != 0 || serveCalls.Load() != 0 {
					t.Fatal("a rejected request reached the role or serving gate")
				}
			}

			done := startPilot()
			var active update
			for active.state.active == nil {
				active = awaitDesktopFixture(t, ctx, updates, "authorized receiver state")
				if request := active.state.request; request != nil {
					if mode != account.DesktopAsk || !request.Decide(true) {
						t.Fatal("unexpected consent prompt for the receiving mode")
					}
				}
			}
			s := active.state.active.session
			if active.ready == nil || !s.Public || s.Peer != "Fixture controller（"+senderID+"）" || authCalls.Load() != 1 || serveCalls.Load() != 0 {
				t.Fatal("the active notice must precede serving the desktop")
			}
			visible.Store(true)
			close(active.ready)
			inviteID := awaitDesktopFixture(t, ctx, pong, "ping/pong after consent")
			if mode == account.DesktopAsk {
				s.Disconnect()
			} else if err := api.SetDesktopReceiver(ctx, receiver.Token, account.DesktopOff); err != nil {
				t.Fatal(err)
			}
			awaitDesktopFixture(t, ctx, released, "release of the receiver role")
			if err := awaitDesktopFixture(t, ctx, done, "end of the controller session"); err == nil {
				t.Fatal("the controller did not observe that the receiver ended its session")
			}
			if serveCalls.Load() != 1 {
				t.Fatalf("serve calls = %d, want 1", serveCalls.Load())
			}
			if _, err := api.DesktopInvitation(ctx, sender.Token, inviteID); !errors.Is(err, account.ErrDesktopUnavailable) {
				t.Fatalf("completed test session remained usable: %v", err)
			}
		})
	}
}
