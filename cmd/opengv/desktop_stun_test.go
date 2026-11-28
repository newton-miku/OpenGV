package main

import (
	"slices"
	"strings"
	"testing"
)

func TestWANAdditionalSTUN(t *testing.T) {
	extras := []string{"stun:123.139.125.242:2480", "stun:123.139.125.244:2580", "stun:123.139.125.254:2580", "stun:117.34.85.30:2581"}
	for _, tc := range []struct {
		name string
		ice  desktopICE
		want []string
	}{
		{"published primary plus four", desktopICE{STUN: "stun.example:3478", TURN: "turn.example:3478", TURNUser: "test-user", TURNPassword: "test-only"}, append([]string{"stun:stun.example:3478"}, extras...)},
		{"guest without primary", desktopICE{}, extras},
		{"duplicate primary", desktopICE{STUN: "123.139.125.242:2480"}, extras},
		{"local only", desktopICE{STUN: "127.0.0.1:3478", LoopbackOnly: true}, []string{"stun:127.0.0.1:3478"}},
		{"forced relay", desktopICE{STUN: "stun.example:3478", TURN: "turn.example:3478", TURNUser: "test-user", TURNPassword: "test-only", RelayOnly: true}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.ice.STUNURLs = slices.Clone(extras)
			o, err := tc.ice.options()
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			turns := 0
			for _, server := range o.ICEServers {
				for _, u := range server.URLs {
					switch {
					case strings.HasPrefix(u, "stun:"):
						if server.Username != "" || server.Credential != nil {
							t.Fatal("STUN inherited TURN credentials")
						}
						got = append(got, u)
					case u == "turn:"+tc.ice.TURN+"?transport=udp" && tc.ice.TURN != "":
						if server.Username != tc.ice.TURNUser || server.Credential != tc.ice.TURNPassword {
							t.Fatal("TURN credentials changed")
						}
						turns++
					default:
						t.Fatalf("unexpected ICE URL: %q", u)
					}
				}
			}
			if !slices.Equal(got, tc.want) || (tc.ice.TURN != "") != (turns == 1) || o.RelayOnly != tc.ice.RelayOnly {
				t.Fatalf("STUN=%v TURN entries=%d relayOnly=%v", got, turns, o.RelayOnly)
			}
		})
	}
}
