package castpair

import (
	"crypto/elliptic"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"opengv/internal/castpreview"
)

const localHostFixture = "127.0.0.1:8809"

func localFixture(method, path, key, data string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(data))
	r.Host = localHostFixture
	r.RemoteAddr = "127.0.0.1:38009"
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	if method == http.MethodPost {
		r.Header.Set("Origin", "http://"+r.Host)
		r.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	return r
}
func perform(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func asJSON(m map[string]string) string {
	b, err := json.Marshal(m)
	if err != nil {
		panic("invalid test object")
	}
	return string(b)
}

func expectJSON(t *testing.T, h http.Handler, method, path, key, body string) map[string]any {
	t.Helper()
	w := perform(h, localFixture(method, path, key, body))
	if w.Code != http.StatusOK {
		t.Fatalf("%s %s status = %d", method, path, w.Code)
	}
	var v map[string]any
	if json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatalf("%s invalid JSON", path)
	}
	return v
}

func TestGatewayAgainstSenderService(t *testing.T) {
	setup, owner := tokenFixture(10), tokenFixture(20)
	cert := certFixture(t, elliptic.P256(), nil)
	g := New(setup)
	svc := castpreview.New(owner, "https://"+dstFixture.String()+"/watch")
	upstream := svc.ViewerAPI()
	var calls atomic.Int32
	s := serveTLS(t, cert, tls.VersionTLS13, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Host != dstFixture.String() || r.Header.Get("Origin") != "https://"+dstFixture.String() || r.TLS == nil || r.TLS.Version != tls.VersionTLS13 {
			t.Error("authority, origin or TLS version changed")
		}
		upstream.ServeHTTP(w, r)
	}))
	wireFixture(t, g, s)
	local, remote := g.ViewAPI(), svc.OwnerAPI()
	issued := expectJSON(t, remote, http.MethodPost, "/api/owner/invite", owner, "{}")
	invite, ok := issued["invite"].(string)
	if !ok {
		t.Fatal("no invite")
	}
	round, ok := issued["round"].(string)
	if !ok || round == "" {
		t.Fatal("no round")
	}
	response := expectJSON(t, g.PairAPI(), http.MethodPost, pairPath, setup, asJSON(map[string]string{"inviteURL": inviteFixture(cert, invite)}))
	if len(response) != 1 || response["watchURL"] != "/watch#invite="+invite || calls.Load() != 0 {
		t.Fatal("pair did not return local watch fragment only, or prematurely dialed")
	}
	const offer = "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\nm=video 9 UDP/TLS/RTP/SAVPF 96\r\na=recvonly\r\n"
	const answer = "v=0\r\no=- 2 2 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\nm=video 9 UDP/TLS/RTP/SAVPF 96\r\na=sendonly\r\n"
	// The receiver cannot negotiate audio, even with a valid invite. The sender
	// enforces this; the proxy preserves its error status without reflecting data.
	audio := strings.Replace(offer, "m=video", "m=audio", 1)
	bad := perform(local, localFixture(http.MethodPost, joinPath, invite, asJSON(map[string]string{"name": "fixture", "sdp": audio})))
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("audio status = %d", bad.Code)
	}
	joined := expectJSON(t, local, http.MethodPost, joinPath, invite, asJSON(map[string]string{"name": "测试终端", "sdp": offer}))
	lease, ok := joined["lease"].(string)
	if !ok || lease == invite || joined["round"] != round {
		t.Fatal("unexpected lease or round")
	}
	pending := expectJSON(t, local, http.MethodGet, statePath, lease, "")
	if pending["phase"] != "pending" || pending["answer"] != nil {
		t.Fatal("viewer had an answer before owner approval")
	}
	ownerState := expectJSON(t, remote, http.MethodGet, "/api/owner/state", owner, "")
	if ownerState["phase"] != "pending" || ownerState["offer"] != offer || ownerState["viewerName"] != "测试终端" {
		t.Fatal("owner did not receive expected request")
	}
	denied := perform(local, localFixture(http.MethodPost, "/api/owner/answer", owner, asJSON(map[string]string{"round": round, "sdp": answer})))
	if denied.Code != http.StatusNotFound {
		t.Fatalf("receiver exposed approval: %d", denied.Code)
	}
	expectJSON(t, remote, http.MethodPost, "/api/owner/answer", owner, asJSON(map[string]string{"round": round, "sdp": answer}))
	live := expectJSON(t, local, http.MethodGet, statePath, lease, "")
	if live["phase"] != "live" || live["answer"] != answer || live["round"] != round {
		t.Fatal("approved video answer changed")
	}
	stopped := expectJSON(t, local, http.MethodPost, stopPath, lease, asJSON(map[string]string{"round": round}))
	if stopped["ok"] != true {
		t.Fatal("stop failed")
	}
	n := calls.Load()
	if w := perform(local, localFixture(http.MethodGet, statePath, lease, "")); w.Code != http.StatusGone || calls.Load() != n {
		t.Fatalf("stale lease survived stop: %d", w.Code)
	}
	idle := expectJSON(t, remote, http.MethodGet, "/api/owner/state", owner, "")
	if idle["phase"] != "idle" || idle["round"] != "" {
		t.Fatal("upstream did not clear round")
	}
}
