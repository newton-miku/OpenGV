package nat

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"opengv/internal/turnrelay"
)

func TestEmbeddedTURNProbe(t *testing.T) {
	c := turnrelay.Defaults()
	l, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	c.Listen = l.LocalAddr().String()
	l.Close()
	c.PublicIP = "127.0.0.1"
	c.MinPort, c.MaxPort = 31000, 31999
	if l.LocalAddr().(*net.UDPAddr).Port/1000 == 31 {
		c.MinPort, c.MaxPort = 30000, 30999
	}
	secret := []byte(strings.Repeat("z", 32))
	s, err := turnrelay.Start(c, secret, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	opts := func(label string) ProbeOptions {
		name := fmt.Sprintf("%d:%s", time.Now().Unix()+300, label)
		mac := hmac.New(sha1.New, secret)
		mac.Write([]byte(name))
		return ProbeOptions{LoopbackOnly: true, RelayOnly: true, ICEServers: []webrtc.ICEServer{{URLs: []string{"turn:" + c.Listen + "?transport=udp"}, Username: name, Credential: base64.StdEncoding.EncodeToString(mac.Sum(nil))}}}
	}
	pair := verifyProbePeers(t, opts("tester:123456789:abcdef123456"), opts(base64.RawURLEncoding.EncodeToString(make([]byte, 16))))
	for _, r := range pair {
		if r.Route != "relay" || r.LocalCandidate != "relay" || r.AddressFamily != "IPv4" {
			t.Fatal(r)
		}
	}
	stats := s.Snapshot()
	if stats.ToPeerBytes == 0 || stats.ToClientBytes == 0 || stats.RateDrops != 0 {
		t.Fatal(stats)
	}
}
