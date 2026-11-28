package nat

import (
	"net"
	"sync/atomic"
	"testing"

	"github.com/pion/logging"
	"github.com/pion/transport/v5/vnet"
	"github.com/pion/turn/v5"
	"github.com/pion/webrtc/v4"
)

// These isolated UDP endpoints exercise initial selection, not migration of
// an established connection, and do not use the host network.
func TestPeerProbeRoutePreference(t *testing.T) {
	for _, test := range []struct {
		name        string
		blockDirect bool
		want        string
	}{
		{"direct-available", false, "direct"},
		{"direct-blocked", true, "relay"},
	} {
		t.Run(test.name, func(t *testing.T) {
			const aIP, bIP, relayIP = "192.0.2.10", "192.0.2.11", "192.0.2.20"
			router, err := vnet.NewRouter(&vnet.RouterConfig{CIDR: "192.0.2.0/24", LoggerFactory: logging.NewDefaultLoggerFactory()})
			if err != nil {
				t.Fatal(err)
			}
			var dropped atomic.Int64
			if test.blockDirect {
				router.AddChunkFilter(func(c vnet.Chunk) bool {
					src, srcOK := c.SourceAddr().(*net.UDPAddr)
					dst, dstOK := c.DestinationAddr().(*net.UDPAddr)
					if !srcOK || !dstOK {
						return true
					}
					from, to := src.IP.String(), dst.IP.String()
					if (from == aIP && to == bIP) || (from == bIP && to == aIP) {
						dropped.Add(1)
						return false
					}
					return true
				})
			}
			add := func(ip string) *vnet.Net {
				t.Helper()
				n, err := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{ip}})
				if err != nil {
					t.Fatal(err)
				}
				if err := router.AddNet(n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			a, b, relay := add(aIP), add(bIP), add(relayIP)
			if err := router.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = router.Stop() })

			listener, err := relay.ListenPacket("udp4", relayIP+":0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = listener.Close() })
			const realm, username, password = "opengv.test", "probe", "fixture-password"
			server, err := turn.NewServer(turn.ServerConfig{
				Realm: realm,
				AuthHandler: func(r *turn.RequestAttributes) (string, []byte, bool) {
					if r.Username != username || r.Realm != realm {
						return "", nil, false
					}
					return username, turn.GenerateAuthKey(username, realm, password), true
				},
				PacketConnConfigs: []turn.PacketConnConfig{{
					PacketConn:            listener,
					RelayAddressGenerator: &turn.RelayAddressGeneratorStatic{RelayAddress: net.ParseIP(relayIP), Address: relayIP, Net: relay},
				}},
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = server.Close() })
			servers := []webrtc.ICEServer{{URLs: []string{"turn:" + listener.LocalAddr().String() + "?transport=udp"}, Username: username, Credential: password}}
			for _, got := range verifyProbePeers(t, ProbeOptions{ICEServers: servers, network: a}, ProbeOptions{ICEServers: servers, network: b}) {
				if got.Route != test.want || got.AddressFamily != "IPv4" {
					t.Fatalf("want %s IPv4, got %+v", test.want, got)
				}
			}
			if test.blockDirect && dropped.Load() == 0 {
				t.Fatal("fixture did not observe a blocked direct check")
			}
		})
	}
}
