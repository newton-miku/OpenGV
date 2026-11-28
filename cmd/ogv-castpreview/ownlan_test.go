package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"opengv/internal/castpair"
)

// Only contacts the two temporary launchers in this test. No external peers,
// browser, device capture, global trust store or firewall changes are needed.
// Uses a real local private interface because the normal gateway forbids loopback
// as a remote peer. The routine test suite does not open any LAN listener.
func TestOwnInterfaceDesktopPairLifecycle(t *testing.T) {
	if os.Getenv("OGV_CAST_OWN_LAN_SMOKE") != "1" {
		t.Skip("opt-in own-interface desktop signaling check")
	}
	devs, err := candidates()
	if err != nil {
		t.Fatal("read local interface list")
	}
	d, err := selectNIC(devs, os.Getenv("OGV_CAST_TEST_LAN_IP"))
	if err != nil {
		t.Fatal("test requires an actual private IPv4 on this host")
	}
	makeLocal := func(o options) (string, string) {
		t.Helper()
		s := httptest.NewUnstartedServer(nil)
		n, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal("open loopback")
		}
		_ = s.Listener.Close()
		s.Listener = n
		setup, e := newSecret()
		if e != nil {
			t.Fatal("create setup credential")
		}
		owner, e := newSecret()
		if e != nil {
			t.Fatal("create owner credential")
		}
		host := n.Addr().String()
		l := &launcher{opt: o, localHost: host, setup: setup, owner: owner, gateway: castpair.New(setup), quit: func() {}, open: openEndpoint}
		s.Config.Handler = filtered(host, nil, http.HandlerFunc(l.local))
		s.Start()
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			l.close(ctx)
			s.Close()
		})
		return s.URL, setup
	}
	ownerBase, senderSetup := makeLocal(options{ip: d.ip.String()})
	watchBase, viewerSetup := makeLocal(options{})
	tr := &http.Transport{Proxy: nil}
	client := &http.Client{Transport: tr, Timeout: 12 * time.Second}
	t.Cleanup(tr.CloseIdleConnections)
	fetch := func(base, path, key string, body map[string]string) map[string]any {
		t.Helper()
		method := http.MethodGet
		var buf bytes.Buffer
		if body != nil {
			method = http.MethodPost
			if json.NewEncoder(&buf).Encode(body) != nil {
				t.Fatal("encode body")
			}
		}
		req, e := http.NewRequest(method, base+path, &buf)
		if e != nil {
			t.Fatalf("%s: request", path)
		}
		req.Header.Set("Origin", base)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Authorization", "Bearer "+key)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		res, e := client.Do(req)
		if e != nil {
			t.Fatalf("%s: local HTTP operation failed", path)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s: HTTP %d", path, res.StatusCode)
		}
		var m map[string]any
		if json.NewDecoder(res.Body).Decode(&m) != nil {
			t.Fatalf("%s: response JSON", path)
		}
		return m
	}
	field := func(m map[string]any, k string) string {
		t.Helper()
		v, ok := m[k].(string)
		if !ok || v == "" {
			t.Fatalf("missing field %s", k)
		}
		return v
	}
	empty := map[string]string{}
	share := field(fetch(ownerBase, "/api/setup/share", senderSetup, empty), "shareURL")
	owner, ok := strings.CutPrefix(share, "/share#owner=")
	if !ok {
		t.Fatal("owner route")
	}
	inv := fetch(ownerBase, "/api/owner/invite", owner, empty)
	address := field(inv, "viewerURL")
	if !strings.HasPrefix(address, "ogvcast://"+d.ip.String()+":") || !strings.Contains(address, "/watch?cert=") {
		t.Fatal("normal entry must produce the pinned desktop form")
	}
	key, round := field(inv, "invite"), field(inv, "round")
	input := map[string]string{"inviteURL": address + "#invite=" + key}
	localWatch := field(fetch(watchBase, "/api/receiver/pair", viewerSetup, input), "watchURL")
	if localWatch != "/watch#invite="+key {
		t.Fatal("viewer route")
	}
	if field(fetch(ownerBase, "/api/owner/state", owner, nil), "phase") != "invite" {
		t.Fatal("pairing alone joined round")
	}
	const media = "v=0\r\nm=video 9 UDP/TLS/RTP/SAVPF 96\r\na="
	v := fetch(watchBase, "/api/view/join", key, map[string]string{"name": "integration-viewer", "sdp": media + "recvonly\r\n"})
	lease := field(v, "lease")
	if field(v, "round") != round {
		t.Fatal("round mismatch")
	}
	if field(fetch(ownerBase, "/api/owner/state", owner, nil), "phase") != "pending" || field(fetch(watchBase, "/api/view/state", lease, nil), "phase") != "pending" {
		t.Fatal("both sides must wait for approval")
	}
	fetch(ownerBase, "/api/owner/answer", owner, map[string]string{"round": round, "sdp": media + "sendonly\r\n"})
	if field(fetch(watchBase, "/api/view/state", lease, nil), "phase") != "live" {
		t.Fatal("watcher did not receive answer")
	}
	if fetch(watchBase, "/api/view/stop", lease, map[string]string{"round": round})["ok"] != true || field(fetch(ownerBase, "/api/owner/state", owner, nil), "phase") != "idle" {
		t.Fatal("viewer stop did not clear sender")
	}
	t.Log("two local launchers: desktop invite, pinned TLS, pending, answer and stop verified; signaling only, not two devices")
}
