package main

import (
	"reflect"
	"testing"

	"github.com/pion/webrtc/v4"

	"opengv/internal/account"
	"opengv/internal/nat"
)

func TestDesktopDirectOnlyBrokerPolicy(t *testing.T) {
	const primary, backup, relay = "192.0.2.10:3478", "stun:192.0.2.11:3478", "192.0.2.20:3478"
	for _, tc := range []struct {
		name          string
		stun          string
		backups, want []string
		relayOnly     bool
	}{
		{name: "only published STUN even when TURN is advertised", stun: primary,
			backups: []string{"stun:" + primary, backup}, want: []string{"stun:" + primary, backup}},
		{name: "supplemental STUN without primary", backups: []string{backup}, want: []string{backup}},
		{name: "no published STUN"},
		{name: "broker requires relay", stun: primary, relayOnly: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := startConsentICEBroker(t, account.RuntimeICEConfig{
				STUN: tc.stun, STUNURLs: tc.backups, TURN: relay, TURNEnabled: true,
				RelayOnly: tc.relayOnly, CredentialTTLSeconds: 60,
			}, false, nil)
			req := desktopChildRequest{Token: f.sender.Token, Self: f.sender.Snapshot.DeviceID,
				Target: f.receiver.Snapshot.DeviceID, Label: "Fixture receiver", Access: account.DesktopDirectory,
				BrokerICE: true, ICE: desktopICE{DirectOnly: true}}
			if err := req.validate(); err != nil {
				t.Fatal(err)
			}
			got, err := req.controlICE(t.Context(), f.api)
			if tc.want == nil {
				if err == nil || !reflect.DeepEqual(got, nat.ProbeOptions{}) {
					t.Fatal("strict mode used ICE options in spite of incompatible broker policy")
				}
			} else {
				want := nat.ProbeOptions{DirectOnly: true, ICEServers: []webrtc.ICEServer{{URLs: tc.want}}}
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Fatalf("unexpected strict mode configuration: %v", err)
				}
			}
			if f.gets.Load() != 1 || f.posts.Load() != 0 {
				t.Fatalf("GET/POST = %d/%d, want 1/0", f.gets.Load(), f.posts.Load())
			}
		})
	}
}
