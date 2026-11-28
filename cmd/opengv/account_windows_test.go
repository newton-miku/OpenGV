package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"opengv/internal/account"
)

// TestMyGoAccountLoopback uses the production window and controller, an
// ephemeral loopback account service, and an isolated Windows user config.
func TestMyGoAccountLoopback(t *testing.T) {
	if os.Getenv("OGV_MYGO_ACCOUNT_TEST") != "1" {
		t.Skip("set OGV_MYGO_ACCOUNT_TEST=1 on an interactive Windows desktop")
	}
	const user = "fixtureuser"
	password := account.NewSecret()
	peer := "Account fixture " + account.NewSecret()[:8]
	db, err := account.OpenServer(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.AddUser(user, password); err != nil {
		t.Fatal(err)
	}
	var refreshBeforeRemoval, removed, loggedOut atomic.Bool
	var starts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res := httptest.NewRecorder()
		db.ServeHTTP(res, r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/devices" && res.Code == http.StatusOK:
			if !removed.Load() {
				refreshBeforeRemoval.Store(true)
			}
		case r.Method == http.MethodPost && r.URL.Path == "/v1/desktop/invitations":
			starts.Add(1) // Count attempts, including a rejected duplicate.
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/devices/") && res.Code == http.StatusNoContent:
			removed.Store(true)
		case r.URL.Path == "/v1/logout" && res.Code == http.StatusNoContent:
			loggedOut.Store(true)
		}
		for k, values := range res.Header() {
			w.Header()[k] = values
		}
		w.WriteHeader(res.Code)
		if res.Body.Len() != 0 {
			_, _ = w.Write(res.Body.Bytes())
		}
	}))
	defer srv.Close()
	api, err := account.NewClient(srv.URL, true)
	if err != nil {
		t.Fatal(err)
	}

	exe := filepath.Join(t.TempDir(), "ogv-account-smoke-client.exe")
	buildCtx, stopBuild := context.WithTimeout(t.Context(), 3*time.Minute)
	build := exec.CommandContext(buildCtx, "go", "build", "-ldflags", "-X main.accountServerURL="+srv.URL, "-o", exe, ".")
	buildOut, err := build.CombinedOutput()
	stopBuild()
	if err != nil {
		t.Fatalf("build isolated MyGo client: %v\n%s", err, buildOut)
	}
	// Register the second device after building so it is still online when the
	// UI reads the directory, even when Go has to build uncached dependencies.
	seed, err := api.Login(t.Context(), account.LoginRequest{
		Username: user, Password: password, Installation: account.NewSecret(), DeviceName: peer,
	})
	if err != nil {
		t.Fatal(err)
	}
	id := seed.Snapshot.DeviceID
	peerRow := id[:3] + " " + id[3:6] + " " + id[6:] + " · 在线"
	profile := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 85*time.Second)
	defer cancel()
	gates := t.TempDir()
	stopFixture := startDetailFixture(t, ctx, api, seed, gates)
	defer stopFixture()
	client := exec.CommandContext(ctx, exe, "--account-dev-http", "--desktop-dev-loopback")
	client.Dir = profile
	client.Env = append(client.Environ(), "APPDATA="+profile, "LOCALAPPDATA="+profile)
	var log mygoFixtureLog
	client.Stdout, client.Stderr = &log, &log
	client.WaitDelay = 2 * time.Second
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- client.Wait() }()
	defer func() {
		if done != nil {
			cancel()
			<-done
		}
	}()

	script, err := filepath.Abs(filepath.Join("..", "..", "tools", "smoke_mygo_account.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	probe := exec.CommandContext(ctx, "powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive",
		"-File", script, "-ClientPID", strconv.Itoa(client.Process.Pid), "-User", user, "-PeerName", peer, "-PeerRow", peerRow, "-Gates", gates)
	probe.Stdin = strings.NewReader(password + "\n")
	probe.WaitDelay = 2 * time.Second
	output, err := probe.CombinedOutput()
	t.Logf("Windows account probe:\n%s", output)
	if err != nil {
		t.Fatalf("account window verification: %v\n%s", err, log.String())
	}
	select {
	case err := <-done:
		done = nil
		if err != nil {
			t.Fatalf("MyGo client exit: %v\n%s", err, log.String())
		}
	case <-ctx.Done():
		t.Fatal("client did not exit after closing its window")
	}
	if n := starts.Load(); n != 1 {
		t.Fatalf("expected one desktop invitation for the full window lifecycle; got %d", n)
	}
	if !refreshBeforeRemoval.Load() || !removed.Load() || !loggedOut.Load() {
		t.Fatalf("account HTTP lifecycle incomplete: refresh=%t remove=%t logout=%t",
			refreshBeforeRemoval.Load(), removed.Load(), loggedOut.Load())
	}
	if _, err := api.Devices(t.Context(), seed.Token); !errors.Is(err, account.ErrSession) {
		t.Fatalf("removed device remained signed in: %v", err)
	}
}
