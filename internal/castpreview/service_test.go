package castpreview

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

const (
	// Synthetic fixture credentials only. Never print even test tickets or SDP.
	ownerToken  = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	ownerOrigin = "http://127.0.0.1:8181"
	viewOrigin  = "https://cast.example:8443"
	watchURL    = viewOrigin + "/watch"
	ownerState  = "/api/owner/state"
	makeInvite  = "/api/owner/invite"
	ownerAnswer = "/api/owner/answer"
	ownerStop   = "/api/owner/stop"
	viewJoin    = "/api/view/join"
	viewState   = "/api/view/state"
	viewStop    = "/api/view/stop"
)

type fixture struct {
	s             *Service
	owner, viewer http.Handler
}

func setup(t *testing.T) *fixture {
	t.Helper()
	s := New(ownerToken, watchURL)
	t.Cleanup(func() { s.mu.Lock(); defer s.mu.Unlock(); s.clearLocked() })
	return &fixture{s, s.OwnerAPI(), s.ViewerAPI()}
}

func req(method, path, token string, body io.Reader) *http.Request {
	origin := ownerOrigin
	if strings.HasPrefix(path, "/api/view/") {
		origin = viewOrigin
	}
	r := httptest.NewRequest(method, origin+path, body)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if method == http.MethodPost {
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	return r
}

func serve(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func jsonBody(t *testing.T, value any) string {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal("test JSON encode failed")
	}
	return string(b)
}

func (f *fixture) call(path, token, body string) *httptest.ResponseRecorder {
	h := f.owner
	if strings.HasPrefix(path, "/api/view/") {
		h = f.viewer
	}
	method := http.MethodPost
	if path == ownerState || path == viewState {
		method = http.MethodGet
	}
	return serve(h, req(method, path, token, strings.NewReader(body)))
}

func check(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("status = %d, want %d", w.Code, want)
	}
}

func (f *fixture) strings(t *testing.T, path, token, body string) map[string]string {
	t.Helper()
	w := f.call(path, token, body)
	check(t, w, http.StatusOK)
	var fields map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &fields); err != nil {
		t.Fatal("expected string response object")
	}
	return fields
}

func (f *fixture) ok(t *testing.T, path, token, body string) {
	t.Helper()
	w := f.call(path, token, body)
	check(t, w, http.StatusOK)
	var result map[string]bool
	if json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result) != 1 || !result["ok"] {
		t.Fatal("expected ok response")
	}
}

func fields(t *testing.T, got, want map[string]string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatal("response shape or values differ from contract")
	}
}

func canonicalTicket(t *testing.T, s string) {
	t.Helper()
	raw, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil || len(raw) != 32 || len(s) != 43 || base64.RawURLEncoding.EncodeToString(raw) != s {
		t.Fatal("ticket must be canonical unpadded URL-safe base64 of 32 bytes")
	}
}

type invitation struct{ round, invite string }

func (f *fixture) invite(t *testing.T) invitation {
	t.Helper()
	v := f.strings(t, makeInvite, ownerToken, "{}")
	if len(v) != 3 || v["viewerURL"] != watchURL || v["round"] == "" {
		t.Fatal("bad invitation fields")
	}
	canonicalTicket(t, v["invite"])
	return invitation{v["round"], v["invite"]}
}

func joinBody(t *testing.T) string {
	return jsonBody(t, map[string]string{"name": "  小李  ", "sdp": testSDP("recvonly")})
}
func roundBody(t *testing.T, round string) string {
	return jsonBody(t, map[string]string{"round": round})
}
func answerBody(t *testing.T, round string) string {
	return jsonBody(t, map[string]string{"round": round, "sdp": testSDP("sendonly")})
}

func (f *fixture) join(t *testing.T, i invitation) string {
	t.Helper()
	v := f.strings(t, viewJoin, i.invite, joinBody(t))
	if len(v) != 2 || v["round"] != i.round || v["lease"] == i.invite {
		t.Fatal("bad lease fields")
	}
	canonicalTicket(t, v["lease"])
	return v["lease"]
}

func (f *fixture) idle(t *testing.T) {
	t.Helper()
	fields(t, f.strings(t, ownerState, ownerToken, ""), map[string]string{"round": "", "phase": "idle"})
}

func TestLifecycleAndRoleIsolation(t *testing.T) {
	f := setup(t)
	f.idle(t)
	i := f.invite(t)
	fields(t, f.strings(t, ownerState, ownerToken, ""), map[string]string{"phase": "invite", "round": i.round})
	check(t, f.call(viewState, i.invite, ""), 403)
	check(t, f.call(ownerState, i.invite, ""), 403)
	check(t, f.call(viewJoin, ownerToken, joinBody(t)), 403)
	check(t, f.call(ownerAnswer, ownerToken, answerBody(t, i.round)), 409)
	lease := f.join(t, i)
	rb := roundBody(t, i.round)
	ab := answerBody(t, i.round)
	check(t, f.call(viewJoin, i.invite, joinBody(t)), 403)
	check(t, f.call(viewJoin, lease, joinBody(t)), 403)
	check(t, f.call(ownerState, lease, ""), 403)
	check(t, f.call(viewState, ownerToken, ""), 403)
	check(t, f.call(viewStop, i.invite, rb), 403)
	check(t, f.call(ownerAnswer, lease, ab), 403)
	fields(t, f.strings(t, viewState, lease, ""), map[string]string{"phase": "pending", "round": i.round})
	fields(t, f.strings(t, ownerState, ownerToken, ""), map[string]string{"phase": "pending", "round": i.round, "viewerName": "小李", "offer": testSDP("recvonly")})
	check(t, f.call(makeInvite, ownerToken, "{}"), 409)
	check(t, f.call(ownerAnswer, ownerToken, answerBody(t, "previous")), 409)
	check(t, f.call(ownerAnswer, ownerToken, jsonBody(t, map[string]string{"round": i.round, "sdp": testSDP("recvonly")})), 400)
	f.ok(t, ownerAnswer, ownerToken, ab)
	fields(t, f.strings(t, ownerState, ownerToken, ""), map[string]string{"phase": "live", "round": i.round, "viewerName": "小李"})
	fields(t, f.strings(t, viewState, lease, ""), map[string]string{"phase": "live", "round": i.round, "answer": testSDP("sendonly")})
	check(t, f.call(makeInvite, ownerToken, "{}"), 409)
	check(t, f.call(ownerAnswer, ownerToken, ab), 409)
	check(t, f.call(viewStop, lease, roundBody(t, "previous")), 409)
	f.ok(t, viewStop, lease, rb)
	check(t, f.call(viewState, lease, ""), 403)
	check(t, f.call(viewStop, lease, rb), 403)
	f.idle(t)
}

func TestRotateInviteAndReconnectWithNewRound(t *testing.T) {
	f := setup(t)
	old := f.invite(t)
	first := f.invite(t)
	if old == first || old.round == first.round || old.invite == first.invite {
		t.Fatal("rotation reused ticket or round")
	}
	check(t, f.call(viewJoin, old.invite, joinBody(t)), 403)
	check(t, f.call(ownerStop, ownerToken, roundBody(t, old.round)), 409)
	lease := f.join(t, first)
	f.ok(t, ownerStop, ownerToken, roundBody(t, first.round))
	next := f.invite(t)
	nextLease := f.join(t, next)
	if first.round == next.round || first.invite == next.invite || lease == nextLease {
		t.Fatal("new round reused identifiers")
	}
	check(t, f.call(viewJoin, first.invite, joinBody(t)), 403)
	check(t, f.call(viewState, lease, ""), 403)
	check(t, f.call(viewStop, lease, roundBody(t, next.round)), 403)
	check(t, f.call(ownerStop, ownerToken, roundBody(t, first.round)), 409)
	check(t, f.call(ownerAnswer, ownerToken, answerBody(t, first.round)), 409)
	check(t, f.call(viewStop, nextLease, roundBody(t, first.round)), 409)
	fields(t, f.strings(t, viewState, nextLease, ""), map[string]string{"round": next.round, "phase": "pending"})
	f.ok(t, ownerAnswer, ownerToken, answerBody(t, next.round))
	f.ok(t, ownerStop, ownerToken, roundBody(t, next.round))
	f.idle(t)
}

func (f *fixture) assertCleared(t *testing.T) {
	t.Helper()
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if f.s.current != (round{}) || f.s.timer != nil {
		t.Fatal("timer did not erase round, credentials and SDP")
	}
}

func TestInviteDeadlineIndependentOfPolling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := setup(t)
		old := f.invite(t)
		time.Sleep(4 * time.Minute)
		next := f.invite(t)
		time.Sleep(time.Minute)
		synctest.Wait()
		fields(t, f.strings(t, ownerState, ownerToken, ""), map[string]string{"phase": "invite", "round": next.round})
		check(t, f.call(viewJoin, old.invite, joinBody(t)), 403)
		time.Sleep(4*time.Minute - time.Nanosecond)
		fields(t, f.strings(t, ownerState, ownerToken, ""), map[string]string{"phase": "invite", "round": next.round})
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		f.assertCleared(t)
		check(t, f.call(viewJoin, next.invite, joinBody(t)), 403)
		f.idle(t)
	})
}

func TestEitherHeartbeatExpiresPendingOrLive(t *testing.T) {
	for _, phase := range []string{pending, live} {
		for _, missing := range []string{"owner", "viewer"} {
			t.Run(phase+"/"+missing, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					f := setup(t)
					i := f.invite(t)
					lease := f.join(t, i)
					if phase == live {
						f.ok(t, ownerAnswer, ownerToken, answerBody(t, i.round))
					}
					time.Sleep(150*time.Second - time.Nanosecond)
					if missing == "viewer" {
						check(t, f.call(ownerState, ownerToken, ""), 200)
					} else {
						check(t, f.call(viewState, lease, ""), 200)
					}
					time.Sleep(time.Nanosecond)
					synctest.Wait()
					f.assertCleared(t)
					check(t, f.call(viewState, lease, ""), 403)
					f.idle(t)
				})
			})
		}
	}
}

func TestPollingRenewsLivenessButNotTwoHourLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := setup(t)
		i := f.invite(t)
		lease := f.join(t, i)
		f.ok(t, ownerAnswer, ownerToken, answerBody(t, i.round))
		for range 59 {
			time.Sleep(2 * time.Minute)
			check(t, f.call(ownerState, ownerToken, ""), 200)
			check(t, f.call(viewState, lease, ""), 200)
		}
		time.Sleep(2*time.Minute - time.Nanosecond)
		check(t, f.call(viewState, lease, ""), 200)
		check(t, f.call(ownerState, ownerToken, ""), 200)
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		f.assertCleared(t)
		check(t, f.call(viewState, lease, ""), 403)
		f.idle(t)
	})
}

func TestSimultaneousJoinsHaveOnlyOneWinner(t *testing.T) {
	f := setup(t)
	i := f.invite(t)
	body := joinBody(t)
	const n = 24
	start := make(chan struct{})
	done := make(chan *httptest.ResponseRecorder, n)
	for range n {
		go func() { <-start; done <- f.call(viewJoin, i.invite, body) }()
	}
	close(start)
	var wins int
	var lease string
	for range n {
		w := <-done
		switch w.Code {
		case 200:
			var v map[string]string
			if json.Unmarshal(w.Body.Bytes(), &v) != nil {
				t.Fatal("invalid winning response")
			}
			wins++
			lease = v["lease"]
		case 403:
		default:
			t.Errorf("join status = %d", w.Code)
		}
	}
	if wins != 1 {
		t.Fatalf("join winners = %d, want 1", wins)
	}
	canonicalTicket(t, lease)
	f.s.mu.Lock()
	stored := f.s.current
	f.s.mu.Unlock()
	if stored.invite != ([sha256.Size]byte{}) || stored.lease != sha256.Sum256([]byte(lease)) {
		t.Fatal("bad stored credential lifecycle")
	}
	// Race polling against the owner stop. Owner reads may return pending or idle;
	// viewer polls may see either the still-live lease or its revocation.
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			check(t, f.call(ownerState, ownerToken, ""), 200)
			code := f.call(viewState, lease, "").Code
			if code != 200 && code != 403 {
				t.Errorf("viewer poll = %d", code)
			}
		}()
	}
	f.ok(t, ownerStop, ownerToken, roundBody(t, i.round))
	wg.Wait()
	f.assertCleared(t)
}

// Make the gap between the cheap pre-check and the final transition observable
// without sockets, real clocks, screen access, or shared sessions.
type pausedBody struct {
	entered, resume chan struct{}
	once            sync.Once
	body            io.Reader
}

func (p *pausedBody) Read(b []byte) (int, error) {
	p.once.Do(func() { close(p.entered); <-p.resume })
	return p.body.Read(b)
}

func TestInFlightJoinRechecksTicketAfterRotation(t *testing.T) {
	f := setup(t)
	first := f.invite(t)
	p := &pausedBody{entered: make(chan struct{}), resume: make(chan struct{}), body: strings.NewReader(joinBody(t))}
	var once sync.Once
	release := func() { once.Do(func() { close(p.resume) }) }
	defer release()
	r := req(http.MethodPost, viewJoin, first.invite, p)
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- serve(f.viewer, r) }()
	select {
	case <-p.entered:
	case <-result:
		t.Fatal("join returned before reading the request")
	}
	next := f.invite(t)
	release()
	check(t, <-result, 403)
	fields(t, f.strings(t, ownerState, ownerToken, ""), map[string]string{"phase": "invite", "round": next.round})
	f.join(t, next)
}
