package account

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAdminPasswordRateLimitSharedAcrossCookiesAndPeers(t *testing.T) {
	s := newWebTestAccount(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	cookies := []string{passwordLogin(t, s, testWebPass, true).Token, passwordLogin(t, s, testWebPass, true).Token}
	try := func(n int, current string, want int) {
		t.Helper()
		r := passwordHTTP(cookies[n%2], passwordJSON(current, changedAdminPassword))
		r.RemoteAddr = fmt.Sprintf("192.0.2.%d:5100", 10+n)
		w := passwordResponse(t, s, r, want)
		if want == 429 && (w.Header().Get("Retry-After") != "10" || w.Header().Get("Set-Cookie") != "") {
			t.Fatal("unexpected throttling response")
		}
	}
	for i := range 5 {
		try(i, "wrong but valid length", 403)
	}
	try(5, testWebPass, 429)
	now = now.Add(9 * time.Second)
	try(6, testWebPass, 429)
	now = now.Add(time.Second)
	try(7, testWebPass, 204)
}

func TestAdminPasswordGateContention(t *testing.T) {
	s := newWebTestAccount(t)
	first := passwordLogin(t, s, testWebPass, true)
	passwordResponse(t, s, passwordHTTP(first.Token, passwordJSON(testWebPass, changedAdminPassword)), 204)
	web := passwordLogin(t, s, changedAdminPassword, true)
	s.adminPasswordGate.Lock()
	defer s.adminPasswordGate.Unlock()
	// Another worker occupies the only expensive verification slot. No waiting
	// worker or global account lock is needed for a cookie/read-only request.
	passwordResponse(t, s, passwordHTTP(web.Token, passwordJSON(changedAdminPassword, "competing rotation")), 429)
	r := httptest.NewRequest("GET", "https://panel.test/v1/admin/config", nil)
	r.AddCookie(&http.Cookie{Name: adminCookieName, Value: web.Token})
	passwordResponse(t, s, r, 200)
	if _, status := s.startAdminSession(r, testWebUser, changedAdminPassword, false); status != 429 {
		t.Fatalf("login admission while KDF gate busy: %d", status)
	}
}

func TestAdminPasswordConcurrentRotationHasOneWinner(t *testing.T) {
	s := newWebTestAccount(t)
	web := passwordLogin(t, s, testWebPass, true)
	api := passwordLogin(t, s, testWebPass, false)
	const contenders = 12
	type result struct {
		pass   string
		status int
	}
	start := make(chan struct{})
	done := make(chan result, contenders)
	for i := range contenders {
		go func() {
			pass := fmt.Sprintf("concurrent next password %02d", i)
			r := passwordHTTP(web.Token, passwordJSON(testWebPass, pass))
			w := httptest.NewRecorder()
			<-start
			s.ServeHTTP(w, r)
			done <- result{pass, w.Code}
		}()
	}
	close(start)
	winner := ""
	wins := 0
	for range contenders {
		out := <-done
		switch out.status {
		case 204:
			wins++
			winner = out.pass
		case 401, 429:
		default:
			t.Fatalf("unexpected competing rotation status %d", out.status)
		}
	}
	if wins != 1 {
		t.Fatalf("%d successful rotations, want one", wins)
	}
	verifyCredentialFile(t, s, winner)
	passwordBasic(t, s, winner, 200)
	passwordBasic(t, s, testWebPass, 401)
	r := httptest.NewRequest("GET", "https://panel.test/v1/admin/config", nil)
	r.Header.Set("Authorization", "Bearer "+api.Token)
	passwordResponse(t, s, r, 401)
}

// Deterministically model the gap between deriving a candidate and committing.
// Expired/revoked sessions and proofs for a retired credential must not write.
func TestAdminPasswordCommitChecksExpiryRevocationAndGeneration(t *testing.T) {
	for _, mode := range []string{"expired", "revoked", "new generation"} {
		t.Run(mode, func(t *testing.T) {
			s := newWebTestAccount(t)
			session := passwordLogin(t, s, testWebPass, true)
			key, err := hashAdminToken(session.Token)
			if err != nil {
				t.Fatal(err)
			}
			proof := deriveAdminPasswordProof(testWebUser, testWebPass, nil)
			defer clear(proof.key)
			var expected []byte
			want := http.StatusUnauthorized
			switch mode {
			case "expired":
				s.now = func() time.Time { return session.ExpiresAt }
			case "revoked":
				if !s.checkAdminSession(key, true, true) {
					t.Fatal("fixture did not revoke web session")
				}
			case "new generation":
				passwordResponse(t, s, passwordHTTP(session.Token, passwordJSON(testWebPass, changedAdminPassword)), 204)
				fresh := passwordLogin(t, s, changedAdminPassword, true)
				key, err = hashAdminToken(fresh.Token)
				if err != nil {
					t.Fatal(err)
				}
				want = http.StatusForbidden
				expected = readCredentialBytes(t, credentialPath(s))
			}
			s.adminPasswordGate.Lock()
			got := s.commitAdminPassword(key, proof, &adminPasswordRecord{1, testWebUser, make([]byte, 16), make([]byte, 32)})
			s.adminPasswordGate.Unlock()
			if got != want {
				t.Fatalf("commit: status %d, want %d", got, want)
			}
			if expected == nil {
				assertNoCredentialFile(t, credentialPath(s))
			} else if !bytes.Equal(readCredentialBytes(t, credentialPath(s)), expected) {
				t.Fatal("stale verifier overwrote the active credential")
			}
		})
	}
}
