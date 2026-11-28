package account

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"
)

func adminOpsClock(at time.Time) func() time.Time { return func() time.Time { return at } }

func adminOpsWantMean(t *testing.T, m adminOpMetrics, want float64) {
	t.Helper()
	if m.AvgLatencyMs == nil || math.Abs(*m.AvgLatencyMs-want) > 1e-10*max(1, want) {
		t.Fatalf("mean: got %v, want %g ms", m.AvgLatencyMs, want)
	}
}

func adminOpsJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func adminOpsKeys(t *testing.T, data []byte, expected ...string) map[string]json.RawMessage {
	t.Helper()
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for k := range obj {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	slices.Sort(expected)
	if !slices.Equal(keys, expected) {
		t.Fatalf("JSON keys: got %v, want %v", keys, expected)
	}
	return obj
}

func TestAdminOpsMinutesAndLatency(t *testing.T) {
	start := time.Date(2025, 10, 8, 11, 6, 24, 789000000, time.FixedZone("local", 8*3600))
	base := start.UTC().Truncate(time.Minute)
	var o adminOps
	hempty := o.health(adminOpsClock(start))
	if hempty.Requests != 0 || hempty.AvgLatencyMs != nil || hempty.SampledAt != start.UTC() || hempty.StartedAt != start.UTC() || len(hempty.Buckets) != 1 || hempty.Buckets[0].At != base {
		t.Fatal("zero value fabricated pre-start history, samples or non-UTC times")
	}
	fields := adminOpsKeys(t, adminOpsJSON(t, hempty), "sampledAt", "startedAt", "requests", "clientErrors", "serverErrors", "avgLatencyMs", "buckets", "build")
	bucketFields := adminOpsKeys(t, adminOpsJSON(t, hempty.Buckets[0]), "at", "requests", "clientErrors", "serverErrors", "avgLatencyMs")
	adminOpsKeys(t, fields["build"], "version", "goVersion")
	wantVersion := "devel"
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		wantVersion = bi.Main.Version
	}
	if string(fields["avgLatencyMs"]) != "null" || string(bucketFields["avgLatencyMs"]) != "null" || hempty.Build.Version != wantVersion || hempty.Build.GoVersion != runtime.Version() {
		t.Fatal("missing null averages or real software version metadata")
	}
	a0 := o.audit(adminOpsClock(start))
	if a0.Events == nil || len(a0.Events) != 0 || a0.Capacity != 128 || a0.StartedAt != hempty.StartedAt {
		t.Fatal("initial audit must be empty, bounded and share the observation start")
	}
	o.finish(start, 1500*time.Microsecond, 200, adminOpEvent{})
	o.finish(start.Add(time.Second), 4500*time.Microsecond, 499, adminOpEvent{})
	o.finish(base.Add(2*time.Minute), 9*time.Millisecond, 599, adminOpEvent{})
	h := o.health(adminOpsClock(base.Add(3 * time.Minute)))
	if h.Requests != 3 || h.ClientErrors != 1 || h.ServerErrors != 1 || len(h.Buckets) != 4 {
		t.Fatalf("wrong total or minute coverage: %+v", h)
	}
	adminOpsWantMean(t, h.adminOpMetrics, 5)
	for i, b := range h.Buckets {
		if b.At != base.Add(time.Duration(i)*time.Minute) || b.At.Location() != time.UTC {
			t.Fatalf("minute %d is not aligned, UTC and chronological", i)
		}
	}
	if h.Buckets[0].Requests != 2 || h.Buckets[0].ClientErrors != 1 || h.Buckets[2].ServerErrors != 1 || h.Buckets[1].Requests != 0 || h.Buckets[1].AvgLatencyMs != nil || h.Buckets[3].AvgLatencyMs != nil {
		t.Fatal("bad per-minute/error attribution or empty bucket average")
	}
	adminOpsWantMean(t, h.Buckets[0].adminOpMetrics, 3)
	adminOpsWantMean(t, h.Buckets[2].adminOpMetrics, 9)

	// 60 minutes later uses the same fixed slot as the first minute. An
	// older completion arriving still later must never replace the newer slot.
	o.finish(base.Add(60*time.Minute), 15*time.Millisecond, 200, adminOpEvent{})
	o.finish(start.Add(2*time.Second), 20*time.Millisecond, 500, adminOpEvent{})
	late := o.health(adminOpsClock(base.Add(61 * time.Minute)))
	if len(late.Buckets) != 60 || late.Buckets[0].At != base.Add(2*time.Minute) || late.Buckets[0].Requests != 1 || late.Buckets[58].At != base.Add(60*time.Minute) || late.Buckets[58].Requests != 1 || late.Buckets[59].AvgLatencyMs != nil {
		t.Fatal("bad eviction boundary, stale slot, or more than one hour of buckets")
	}
	if late.Requests != 5 || late.ClientErrors != 1 || late.ServerErrors != 2 {
		t.Fatal("totals lost old-minute observations")
	}
	adminOpsWantMean(t, late.adminOpMetrics, 10)
	future := o.health(adminOpsClock(base.AddDate(20, 0, 0)))
	if len(future.Buckets) != 60 || future.Requests != late.Requests {
		t.Fatal("idle time unexpectedly grew the window or reset cumulative counters")
	}
	for _, b := range future.Buckets {
		if b.Requests != 0 || b.AvgLatencyMs != nil {
			t.Fatal("stale activity reappeared after a long gap")
		}
	}
}

func TestAdminOpsLimitsAndDetachedSnapshot(t *testing.T) {
	// Summing two maximal durations into a time.Duration would already wrap.
	var c adminOpCounts
	for _, status := range []int{399, 400, 499, 500, 599, 600} {
		c.add(status, time.Duration(math.MaxInt64))
	}
	adminOpsWantMean(t, c.snapshot(), float64(math.MaxInt64)/float64(time.Millisecond))
	if c.requests != 6 || c.clientErrors != 2 || c.serverErrors != 2 {
		t.Fatalf("wrong HTTP status class: %+v", c)
	}
	c = adminOpCounts{requests: math.MaxUint64 - 1, clientErrors: math.MaxUint64 - 1, meanMs: 12}
	c.add(400, 12*time.Millisecond)
	c.add(500, time.Duration(math.MaxInt64))
	if c.requests != math.MaxUint64 || c.clientErrors != math.MaxUint64 || c.serverErrors != 0 || c.meanMs != 12 {
		t.Fatal("counter tuple wrapped or mean was corrupted at saturation")
	}

	start := time.Unix(1, 0).UTC()
	var o adminOps
	o.start(start)
	for i := 0; i < 150; i++ {
		o.finish(start.Add(time.Duration(i)*time.Minute), time.Millisecond, 401, adminOpEvent{Action: "admin.api.logout", Result: "denied"})
	}
	// A late completion older than the oldest retained timestamp is dropped,
	// a late completion inside the retained interval is inserted in order.
	o.finish(start.Add(time.Second), time.Millisecond, 403, adminOpEvent{Action: "admin.password", Result: "denied"})
	middle := start.Add(130*time.Minute + time.Second)
	o.finish(middle, time.Millisecond, 400, adminOpEvent{Action: "config.update", Result: "failed"})
	clock := adminOpsClock(start.Add(150 * time.Minute))
	a := o.audit(clock)
	if a.Capacity != 128 || len(a.Events) != 128 || a.Events[0].At != start.Add(149*time.Minute) || a.Events[127].At != start.Add(23*time.Minute) {
		t.Fatal("audit eviction did not retain precisely the 128 newest completions")
	}
	for i := 1; i < len(a.Events); i++ {
		if a.Events[i].At.After(a.Events[i-1].At) {
			t.Fatal("audit is not sorted newest-first")
		}
	}
	if !slices.ContainsFunc(a.Events, func(e adminOpEvent) bool { return e.At == middle && e.Action == "config.update" && e.Status == 400 }) {
		t.Fatal("lost an out-of-order completion inside the newest 128")
	}
	a.Events[0].Result = "modified snapshot"
	h := o.health(clock)
	*h.AvgLatencyMs = 99
	if o.audit(clock).Events[0].Result != "denied" || *o.health(clock).AvgLatencyMs != 1 {
		t.Fatal("snapshot aliases mutable server state")
	}
}

func TestAdminOpsProductionRoutesAndPrivacy(t *testing.T) {
	const (
		user         = "ops-only-admin"
		pass         = "ops-test-only admin password"
		accountName  = "ops-only-account"
		accountPass  = "ops-test-only-account-password"
		nextPass     = "ops-test-only future password"
		formBad      = "ops-test-only incorrect web password"
		apiBad       = "ops-test-only incorrect api password"
		pathCanary   = "ops-private-path-canary"
		queryCanary  = "ops-private-query-canary"
		headerCanary = "ops-private-header-canary"
		ipCanary     = "192.0.2.44"
	)
	s, err := OpenServer(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.ConfigureAdmin(user, pass, []byte(strings.Repeat("t", 32))); err != nil {
		t.Fatal(err)
	}
	// No sockets, proxy, external services or auth bypass: use the actual
	// OpenServer Handler, mux, credentials, request checks and state changes.
	var web *http.Cookie
	var api string
	var exposed [][]byte
	var n, n4, n5 uint64
	type outcome struct {
		Action, Result string
		Status         int
	}
	var expected []outcome
	request := func(method, path, identity, media, body string, want int, event ...string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "https://localhost"+path, strings.NewReader(body))
		r.RemoteAddr = ipCanary + ":61234"
		r.Header.Set("X-Test-Private", headerCanary)
		if media != "" {
			r.Header.Set("Content-Type", media)
		}
		switch identity {
		case "web":
			r.AddCookie(web)
		case "bad-web-api":
			r.AddCookie(web)
			r.Header.Set("Authorization", "Bearer "+web.Value)
		case "api":
			r.Header.Set("Authorization", "Bearer "+api)
		case "bad-api-web":
			r.AddCookie(&http.Cookie{Name: adminCookieName, Value: api})
		case "cross":
			r.Header.Set("Sec-Fetch-Site", "cross-site")
		case "basic-new":
			r.SetBasicAuth(user, nextPass)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d", method, path, w.Code, want)
		}
		n++
		if want/100 == 4 {
			n4++
		}
		if want/100 == 5 {
			n5++
		}
		if len(event) == 2 {
			expected = append(expected, outcome{event[0], event[1], want})
		}
		return w
	}
	login := func(password string) string {
		return url.Values{"username": {user}, "password": {password}}.Encode()
	}
	creds := func(u, p string) string {
		return string(adminOpsJSON(t, map[string]string{"username": u, "password": p}))
	}
	const form = "application/x-www-form-urlencoded"
	const js = "application/json"
	for _, p := range []string{"/v1/admin/health", "/v1/admin/audit"} {
		if w := request("GET", p, "", "", "", 401); w.Body.Len() != 0 {
			t.Fatal("unauthenticated caller received operational data")
		}
	}
	request("GET", "/"+pathCanary+"?q="+queryCanary, "", "", "", 404)
	request("GET", "/v1/client-config?", "", "", "", 400) // before ServeMux
	request("GET", "/admin/login", "", "", "", 405)
	request("POST", "/admin/logout/", "", "", "", 404)
	request("POST", "/admin//logout", "", "", "", http.StatusTemporaryRedirect)
	request("POST", "/admin/%6cogout", "", "", "", 303)                              // decoded match, not literal route
	request("POST", "/admin/logout?", "", "", "", 400)                               // exact path but never dispatched
	request("POST", "/admin/logout", "", "", "", 303, "admin.web.logout", "success") // cookie cleanup only
	request("POST", "/v1/admin/logout", "", "", "", 401, "admin.api.logout", "denied")
	request("POST", "/admin/login", "", form, login(formBad), 303, "admin.web.login", "denied")
	w := request("POST", "/admin/login", "", form, login(pass), 303, "admin.web.login", "success")
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || w.Header().Get("Location") != "/admin/dashboard" {
		t.Fatal("real web login did not establish the fixture session")
	}
	web = cookies[0]
	request("GET", "/v1/admin/health", "bad-web-api", "", "", 401)
	exposed = append(exposed, request("GET", "/v1/admin/audit", "web", "", "", 200).Body.Bytes())
	request("POST", "/v1/admin/login", "", js, creds(user, apiBad), 401, "admin.api.login", "denied")
	w = request("POST", "/v1/admin/login", "", js, creds(user, pass), 200, "admin.api.login", "success")
	var auth AdminLoginResponse
	if err := json.Unmarshal(w.Body.Bytes(), &auth); err != nil || auth.Token == "" {
		t.Fatal("real API login did not establish the fixture session")
	}
	api = auth.Token
	request("GET", "/v1/admin/audit", "bad-api-web", "", "", 401)
	request("POST", "/v1/admin/accounts", "web", js, creds(accountName, accountPass), 201, "account.create", "success")
	request("POST", "/v1/admin/accounts", "api", js, creds(accountName, accountPass), 409, "account.create", "failed")
	request("PUT", "/v1/admin/config", "cross", js, "{}", 403, "config.update", "denied")
	request("PUT", "/v1/admin/config", "web", js, "{", 400, "config.update", "failed")
	request("PUT", "/v1/admin/config", "api", js, "{}", 200, "config.update", "success")
	request("POST", "/v1/admin/logout", "api", "", "", 200, "admin.api.logout", "success")
	request("POST", "/v1/admin/logout", "api", "", "", 401, "admin.api.logout", "denied")
	request("POST", "/v1/admin/password", "", js, "{}", 401, "admin.password", "denied")
	request("POST", "/v1/admin/password", "web", js, "{}", 400, "admin.password", "failed")
	rotation := string(adminOpsJSON(t, map[string]string{"currentPassword": pass, "newPassword": nextPass}))
	request("POST", "/v1/admin/password", "web", js, rotation, 204, "admin.password", "success")
	request("GET", "/v1/admin/audit", "web", "", "", 401) // rotated cookie revoked

	prev, prev4, prev5 := n, n4, n5
	w = request("GET", "/v1/admin/health", "basic-new", "", "", 200)
	if w.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(w.Header().Get("Content-Type"), js) {
		t.Fatal("unprotected cache or media type on health response")
	}
	exposed = append(exposed, w.Body.Bytes())
	var h adminHealthSnapshot
	if err := json.Unmarshal(w.Body.Bytes(), &h); err != nil {
		t.Fatal(err)
	}
	if h.Requests != prev || h.ClientErrors != prev4 || h.ServerErrors != prev5 || h.AvgLatencyMs == nil || *h.AvgLatencyMs <= 0 || h.StartedAt.IsZero() || h.SampledAt.Before(h.StartedAt) {
		t.Fatalf("outer response totals got %d/%d/%d, want %d/%d/%d (excluding current read)", h.Requests, h.ClientErrors, h.ServerErrors, prev, prev4, prev5)
	}
	var inWindow uint64
	for _, b := range h.Buckets {
		inWindow += b.Requests
	}
	if inWindow != prev {
		t.Fatal("completed operations missing from fresh process buckets")
	}
	w = request("GET", "/v1/admin/audit", "basic-new", "", "", 200)
	exposed = append(exposed, w.Body.Bytes())
	auditFields := adminOpsKeys(t, w.Body.Bytes(), "sampledAt", "startedAt", "capacity", "events")
	var records []json.RawMessage
	if err := json.Unmarshal(auditFields["events"], &records); err != nil {
		t.Fatal(err)
	}
	var a adminAuditSnapshot
	if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
		t.Fatal(err)
	}
	if a.Capacity != 128 || a.StartedAt != h.StartedAt || len(a.Events) != len(expected) {
		t.Fatalf("unexpected capacity/start/actions: got %d events, want %d", len(a.Events), len(expected))
	}
	for i, e := range a.Events {
		adminOpsKeys(t, records[i], "at", "action", "result", "status")
		want := expected[len(expected)-1-i]
		if (outcome{e.Action, e.Result, e.Status}) != want || e.At.Before(a.StartedAt) || e.At.After(a.SampledAt) || (i > 0 && e.At.After(a.Events[i-1].At)) {
			t.Fatalf("event %d: got %+v, want %+v in UTC completion order", i, e, want)
		}
	}
	for _, b := range exposed {
		for _, secret := range []string{user, pass, nextPass, accountName, accountPass, formBad, apiBad, pathCanary, queryCanary, headerCanary, ipCanary, web.Value, api, "Bearer ", "Authorization", adminCookieName, "localhost", "/v1/admin/", "/admin/?error=invalid"} {
			if strings.Contains(string(b), secret) {
				t.Fatal("response leaked a request, header, identity, credential or redirect")
			}
		}
	}
	if end := s.ops.health(time.Now); end.Requests != n || end.ClientErrors != n4 || end.ServerErrors != n5 {
		t.Fatal("the authenticated health and audit reads were not counted after completion")
	}
	var other Server
	if other.ops.health(time.Now).Requests != 0 || len(other.ops.audit(time.Now).Events) != 0 {
		t.Fatal("metrics or audit events escaped their Server instance")
	}
}
