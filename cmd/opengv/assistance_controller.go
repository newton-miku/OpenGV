package main

import (
	"context"
	"time"

	"github.com/egoist/mygo"

	"opengv/internal/desktopui"
	"opengv/internal/host"
)

// The worker owns the listener and its shutdown. A window update never opens
// or closes sockets, and an old listener cannot put its code back into the UI.
func attachAssistance(ctx context.Context, w *mygo.Window, app *desktopui.App, loopback bool, deviceID func() string) <-chan struct{} {
	// A minimized or tray-resident receiver must still surface the extra
	// consent prompt. Do not move keyboard focus to an approval button.
	app.OnWindowConsent = func(pending bool) {
		if pending && (!w.IsVisible() || w.IsMinimized()) {
			w.ShowInactive()
		}
		w.FlashFrame(pending && !w.IsFocused())
	}
	return bindAssistance(ctx, app, desktopui.Updater(w), func() (*host.Host, error) {
		return host.StartLANAssistance(loopback, func() (func(), error) { return acquireSessionRole(true) }, deviceID)
	})
}

type assistanceCommand struct {
	on         bool
	generation uint64
}

func bindAssistance(ctx context.Context, app *desktopui.App, post func(func()), start func() (*host.Host, error)) <-chan struct{} {
	commands := make(chan assistanceCommand, 1)
	disconnects := make(chan *host.AssistanceSession, 1)
	done := make(chan struct{})
	var generation uint64 // UI-thread owned, including inside post callbacks.
	app.OnSetAssistance = func(on bool) {
		if ctx.Err() != nil {
			return
		}
		// The UI issues at most one command until that generation is rendered.
		generation++
		commands <- assistanceCommand{on: on, generation: generation}
	}
	publish := func(g uint64, state desktopui.AssistanceStatus) {
		if ctx.Err() != nil {
			return
		}
		post(func() {
			if ctx.Err() == nil && g == generation {
				app.SetAssistanceStatus(state)
			}
		})
	}
	go func() {
		defer close(done)
		var receiver *host.Host
		var ticker *time.Ticker
		var ticks <-chan time.Time
		var pending *host.ConsentRequest
		var active *host.AssistanceSession
		var state desktopui.AssistanceStatus
		var current uint64
		stop := func() {
			if ticker != nil {
				ticker.Stop()
				ticker, ticks = nil, nil
			}
			if receiver != nil {
				receiver.Close()
				receiver = nil
			}
			pending, active = nil, nil
		}
		defer stop()
		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
				return
			case cmd := <-commands:
				if ctx.Err() != nil {
					return
				}
				current = cmd.generation
				if !cmd.on {
					stop()
					state = desktopui.AssistanceStatus{}
				} else if receiver == nil {
					h, err := start()
					if err != nil {
						state = desktopui.AssistanceStatus{Message: "开启局域网协助失败：" + err.Error()}
					} else {
						receiver = h
						state = desktopui.AssistanceStatus{Enabled: true, Address: h.AssistanceAddress(), Code: h.Password()}
						ticker = time.NewTicker(100 * time.Millisecond)
						ticks = ticker.C
					}
				}
				publish(current, state)
			case peer := <-disconnects:
				peer.Disconnect()
			case <-ticks:
				request, peer := receiver.PendingConsent(), receiver.ActiveAssistance()
				var elapsed time.Duration
				if peer != nil {
					elapsed = time.Since(peer.Started).Truncate(time.Second)
				}
				if request == pending && peer == active && elapsed == state.Elapsed {
					continue
				}
				if request != pending {
					pending, state.Request = request, nil
					if request != nil {
						state.Request = &desktopui.AssistanceRequest{Peer: request.Peer(), WatchOnly: request.WatchOnly(), AppWindows: request.AppWindows(), Decide: request.Answer}
					}
				}
				if peer != active {
					active, state.Session = peer, nil
					if peer != nil {
						state.Session = &desktopui.AssistanceSession{Peer: peer.Peer, WatchOnly: peer.WatchOnly, Disconnect: func() {
							select {
							case disconnects <- peer:
							case <-ctx.Done():
							}
						}}
					}
				}
				state.Elapsed = elapsed
				publish(current, state)
			}
		}
	}()
	return done
}
