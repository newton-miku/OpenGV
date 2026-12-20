package main

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/account"
	"opengv/internal/nat"
)

func TestDesktopReceiverICEAfterOffer(t *testing.T) {
	for _, kind := range []string{"receiver-config-error", "controller-cancels-before-offer", "receiver-stops-during-fetch", "receiver-requires-direct"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			manifest, fetchStopped := make(chan struct{}, 1), make(chan struct{}, 1)
			f := startConsentICEBroker(t, account.RuntimeICEConfig{CredentialTTLSeconds: 60}, false,
				func(w http.ResponseWriter, req *http.Request) {
					select {
					case manifest <- struct{}{}:
					default:
					}
					if kind == "receiver-stops-during-fetch" {
						<-req.Context().Done()
						fetchStopped <- struct{}{}
						return
					}
					w.WriteHeader(http.StatusServiceUnavailable)
				})
			updates := make(chan desktopReceiverState, 16)
			var authorizations, serves, starts atomic.Int32
			resolver := accountDesktopController{api: f.api}
			r := desktopReceiver{
				api: f.api, login: desktopLogin{f.receiver.Token, f.receiver.Snapshot.DeviceID}, mode: account.DesktopAsk,
				decisions: make(chan desktopDecision, 1),
				resolve: func(ctx context.Context) (nat.ProbeOptions, error) {
					ice, err := resolver.resolveICE(ctx, f.receiver.Token)
					if err != nil {
						return nat.ProbeOptions{}, err
					}
					return ice.options()
				},
				authorize: func(context.Context) (func(), error) {
					authorizations.Add(1)
					return nil, errors.New("test must stop before admitting a remote desktop")
				},
				serve: func(context.Context, *nat.DesktopPeer, string, string, uint32, desktopExtraConsent) error {
					serves.Add(1)
					return errors.New("test must stop before serving a desktop")
				},
			}
			if kind == "receiver-requires-direct" {
				// Any resolver call in this case is a failure; the sender's
				// otherwise valid offer uses the default signal domain.
				r.resolveDirect = r.resolve
			}
			rctx, stopReceiver := context.WithCancel(ctx)
			receiverDone := make(chan struct{})
			var receiverErr error
			go func() {
				defer close(receiverDone)
				receiverErr = r.run(rctx, func(s desktopReceiverState, _ chan struct{}) {
					select {
					case updates <- s:
					case <-rctx.Done():
					}
				})
			}()
			defer func() {
				stopReceiver()
				awaitDesktopFixture(t, t.Context(), receiverDone, "receiver shutdown")
				if !errors.Is(receiverErr, context.Canceled) {
					t.Errorf("receiver shutdown = %v, want canceled", receiverErr)
				}
			}()
			awaitDesktopFixture(t, ctx, updates, "local receiver ready")

			pctx, stopPilot := context.WithCancel(ctx)
			accepted, sendOffer, pilotDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var pilotErr error
			go func() {
				defer close(pilotDone)
				pilotErr = connectDesktopWithICE(pctx, f.api, f.sender.Token, f.sender.Snapshot.DeviceID, f.receiver.Snapshot.DeviceID,
					func(setup context.Context) (nat.ProbeOptions, error) {
						close(accepted) // The controller has verified the broker decision and keys.
						select {
						case <-sendOffer:
							return nat.ProbeOptions{LoopbackOnly: true}, nil
						case <-setup.Done():
							return nat.ProbeOptions{}, setup.Err()
						}
					}, account.DesktopDirectory, "", func(string) {},
					func(context.Context, account.DesktopInvitation, *nat.DesktopPeer) error {
						starts.Add(1)
						return errors.New("controller started media during failed setup")
					})
			}()
			defer func() {
				stopPilot()
				awaitDesktopFixture(t, t.Context(), pilotDone, "controller shutdown")
			}()
			prompt := awaitDesktopFixture(t, ctx, updates, "consent prompt")
			if prompt.request == nil || prompt.active != nil || f.gets.Load() != 0 || f.posts.Load() != 0 || !prompt.request.Decide(true) {
				t.Fatal("receiver did not wait for this invitation's local consent")
			}
			settingUp := awaitDesktopFixture(t, ctx, updates, "receiver negotiating")
			if settingUp.request != nil || settingUp.active != nil || settingUp.notice != "正在协商公网会话…" {
				t.Fatalf("unexpected receiver state after consent: %q", settingUp.notice)
			}
			select {
			case <-accepted:
			case <-manifest:
				if kind == "receiver-config-error" {
					awaitDesktopFixture(t, ctx, pilotDone, "early configuration failure on controller")
					t.Fatalf("receiver fetched ICE before publishing acceptance; controller ended with %v", pilotErr)
				}
				t.Fatal("receiver fetched ICE before the controller could send an offer")
			case <-pilotDone:
				t.Fatalf("controller ended before observing acceptance: %v", pilotErr)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if f.gets.Load() != 0 || f.posts.Load() != 0 {
				t.Fatal("receiver fetched ICE while the controller's offer was held")
			}
			if kind == "controller-cancels-before-offer" {
				stopPilot()
			} else {
				close(sendOffer)
				if kind != "receiver-requires-direct" {
					awaitDesktopFixture(t, ctx, manifest, "receiver reading the manifest after the offer")
				}
				if kind == "receiver-stops-during-fetch" {
					stopReceiver()
					awaitDesktopFixture(t, ctx, fetchStopped, "receiver canceling the manifest request")
				}
			}
			awaitDesktopFixture(t, ctx, pilotDone, "controller leaving negotiation")
			if kind != "receiver-stops-during-fetch" {
				terminal := awaitDesktopFixture(t, ctx, updates, "receiver leaving negotiation")
				if terminal.active != nil || terminal.request != nil {
					t.Fatal("failed negotiation left an active session or a repeated prompt")
				}
				if kind == "receiver-requires-direct" && (f.offers.Load() != 1 || terminal.notice != sessionEndICEPolicyMismatch.notice()) {
					t.Errorf("published offers=%d, notice=%q, want one offer and a local mode mismatch", f.offers.Load(), terminal.notice)
				}
				if kind == "receiver-config-error" && terminal.notice != sessionEndICEConfigFailed.notice() {
					t.Errorf("receiver notice = %q, want connection configuration failure", terminal.notice)
				}
			}
			var gets int32 = 1
			if kind == "receiver-requires-direct" {
				gets = 0
			}
			if kind == "controller-cancels-before-offer" {
				gets = 0
				if !errors.Is(pilotErr, context.Canceled) || desktopEndBeforeRender(pilotErr) != "" {
					t.Errorf("controller cancel reported a setup failure: %v", pilotErr)
				}
			} else if errors.Is(pilotErr, errDesktopDeclined) || desktopEndBeforeRender(pilotErr) != sessionEndICESetupFailed {
				t.Errorf("controller ended with %v (%q), want ICE setup failure, not a declined invite", pilotErr, desktopEndBeforeRender(pilotErr))
			}
			if f.gets.Load() != gets || f.posts.Load() != 0 || authorizations.Load() != 0 || serves.Load() != 0 || starts.Load() != 0 {
				t.Errorf("GET=%d POST=%d authorize=%d serve=%d media=%d, want %d/0/0/0/0",
					f.gets.Load(), f.posts.Load(), authorizations.Load(), serves.Load(), starts.Load(), gets)
			}
		})
	}
}
