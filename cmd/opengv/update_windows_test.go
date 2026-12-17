package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"opengv/internal/appupdate"
	"opengv/internal/desktopui"
	"opengv/internal/mediapref"
)

type testUpdatePackage struct {
	applied, discarded int
	restart            bool
}

func (p *testUpdatePackage) Apply(relaunch func(string) error) error {
	p.applied++
	p.restart = relaunch != nil
	return nil
}
func (p *testUpdatePackage) Discard() { p.discarded++ }

type updateRig struct {
	*updateController
	cancel                           context.CancelFunc
	postbox                          chan func()
	downloaded                       testUpdatePackage
	checks, downloads, guards, quits int
	occupied                         bool
}

func newUpdateRig(t *testing.T, auto bool) *updateRig {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	r := &updateRig{cancel: cancel, postbox: make(chan func(), 16)}
	r.updateController = &updateController{
		ctx: ctx, ui: &desktopui.SoftwareUpdates{}, store: mediapref.UpdateStore{Path: filepath.Join(t.TempDir(), "software-updates.json")},
		post: func(fn func()) { r.postbox <- fn },
		check: func(context.Context) (*appupdate.Release, error) {
			r.checks++
			return &appupdate.Release{Tag: "v0.4.6-beta2"}, nil
		},
		download: func(_ context.Context, _ *appupdate.Release, progress func(int)) (updatePackage, error) {
			r.downloads++
			progress(32)
			progress(100)
			return &r.downloaded, nil
		},
		acquire: func() (func(), error) {
			if r.occupied {
				return nil, errSessionRoleBusy
			}
			r.guards++
			return func() { r.guards-- }, nil
		},
		quit: func() { r.quits++ },
	}
	if !auto {
		if err := r.store.Save(false); err != nil {
			t.Fatal(err)
		}
	}
	r.bind()
	t.Cleanup(cancel)
	return r
}
func (r *updateRig) next(t *testing.T) {
	t.Helper()
	select {
	case f := <-r.postbox:
		f()
	case <-time.After(3 * time.Second):
		t.Fatal("UI not notified")
	}
}
func (r *updateRig) downloadReady(t *testing.T) {
	t.Helper()
	r.ui.OnCheck()
	r.ui.OnCheck()
	r.next(t)
	if r.ui.Latest != "v0.4.6-beta2" || r.checks != 1 {
		t.Fatal("duplicate or wrong check")
	}
	if !r.ui.Automatic {
		if r.ui.Busy || r.ui.OnDownload == nil {
			t.Fatal("missing manual download action")
		}
		r.ui.OnDownload()
	}
	if !r.ui.Busy || r.ui.Progress != 0 {
		t.Fatal("no download")
	}
	r.next(t)
	if r.ui.Progress != 32 {
		t.Fatalf("progress %d", r.ui.Progress)
	}
	r.next(t)
	r.next(t)
	if r.ui.OnRestart == nil || r.ui.Busy || r.ui.OnDownload != nil || r.downloads != 1 || r.quits != 0 {
		t.Fatal("bad ready state")
	}
}

func TestSoftwareUpdatePolicy(t *testing.T) {
	for _, tc := range []string{"exit", "manual", "disable", "busy", "unclean", "restart"} {
		t.Run(tc, func(t *testing.T) {
			r := newUpdateRig(t, tc != "manual")
			r.downloadReady(t)
			switch tc {
			case "disable":
				r.ui.OnAutomatic(false)
				if on, err := r.store.Read(); on || err != nil {
					t.Fatal("toggle not saved")
				}
			case "busy", "restart":
				r.occupied = true
				r.ui.OnRestart()
				if r.quits != 0 || r.guards != 0 || !strings.Contains(r.ui.Status, "远程会话") {
					t.Fatal("active connection interrupted")
				}
				if tc == "restart" {
					r.occupied = false
					r.ui.OnRestart()
					r.ui.OnRestart()
					if r.quits != 1 || r.guards != 1 {
						t.Fatal("restart did not hold role until apply")
					}
				}
			}
			r.cancel()
			r.finish(tc != "unclean", func() {})
			want := 0
			if tc == "exit" || tc == "restart" {
				want = 1
			}
			if r.downloaded.applied != want || r.downloaded.discarded != 1 || r.downloaded.restart != (tc == "restart") || r.guards != 0 {
				t.Fatalf("cleanup: %+v guards=%d", r.downloaded, r.guards)
			}
		})
	}
}

func TestSoftwareUpdateCheckGuards(t *testing.T) {
	r := newUpdateRig(t, false)
	r.start(true, false)
	if r.ui.Busy {
		t.Fatal("background started when disabled")
	}
	r.occupied = true
	r.ui.OnAutomatic(true)
	if r.ui.Busy {
		t.Fatal("started despite active session")
	}
	r.occupied = false
	r.start(true, false)
	r.occupied = true
	r.next(t)
	if r.ui.Busy || r.ui.OnDownload == nil || r.timer == nil {
		t.Fatal("auto download during a new session")
	}
	r.cancel()
	r.finish(true, func() {})
	if r.checks != 1 || r.downloads != 0 {
		t.Fatal("unexpected automatic operations")
	}
}

func TestSoftwareUpdateDeferredCheck(t *testing.T) {
	r := newUpdateRig(t, true)
	r.occupied = true
	r.start(true, false)
	if r.ui.Busy || r.timer == nil || r.checks != 0 {
		t.Fatal("busy session should defer a check")
	}
	r.occupied = false
	r.schedule(time.Millisecond)
	r.next(t)
	r.next(t)
	if r.checks != 1 || !r.ui.Busy {
		t.Fatal("idle retry did not start a download")
	}
	r.next(t)
	r.next(t)
	r.next(t)
	if r.ready == nil || r.timer != nil {
		t.Fatal("did not stop polling when ready")
	}
	r.cancel()
	r.finish(true, func() {})
}

func TestSoftwareUpdateNoStaleCheck(t *testing.T) {
	r := newUpdateRig(t, true)
	r.schedule(time.Millisecond)
	select {
	case posted := <-r.postbox:
		r.ui.OnAutomatic(false)
		posted()
	case <-time.After(3 * time.Second):
		t.Fatal("timer never fired")
	}
	r.cancel()
	r.finish(true, func() {})
	if r.checks != 0 || r.timer != nil {
		t.Fatal("stale callback started a background check")
	}
}

func TestSoftwareUpdateSettingFailure(t *testing.T) {
	r := newUpdateRig(t, true)
	if err := os.WriteFile(r.store.Path, []byte("future setting"), 0600); err != nil {
		t.Fatal(err)
	}
	r.ui.OnAutomatic(false)
	if !r.ui.Automatic || r.ui.SettingError == "" {
		t.Fatal("persistence failure not surfaced")
	}
}

func TestSoftwareUpdateCancel(t *testing.T) {
	for _, tc := range []string{"toggle", "exit", "rejected", "queued at exit"} {
		t.Run(tc, func(t *testing.T) {
			r := newUpdateRig(t, true)
			if tc != "queued at exit" {
				r.download = func(ctx context.Context, _ *appupdate.Release, _ func(int)) (updatePackage, error) {
					if tc == "rejected" {
						return nil, appupdate.ErrIntegrity
					}
					<-ctx.Done()
					return nil, ctx.Err()
				}
			}
			r.start(true, false)
			r.next(t)
			switch tc {
			case "toggle", "rejected":
				if tc == "toggle" {
					r.ui.OnAutomatic(false)
				}
				r.next(t)
				if r.ui.Busy || r.ui.OnDownload == nil || r.ui.OnRestart != nil {
					t.Fatal("no retry after failure")
				}
				if tc == "rejected" && !strings.Contains(r.ui.Status, "校验失败") {
					t.Fatal(r.ui.Status)
				}
			case "queued at exit":
				r.workers.Wait()
			}
			r.cancel()
			r.finish(true, func() {})
			if r.downloaded.applied != 0 || tc == "queued at exit" && r.downloaded.discarded != 1 {
				t.Fatal("unfinished download applied or leaked")
			}
		})
	}
}

func TestSoftwareUpdateStoreAndFailures(t *testing.T) {
	r := newUpdateRig(t, true)
	if !r.ui.Automatic {
		t.Fatal("initial default")
	}
	if err := os.WriteFile(r.store.Path, []byte("future"), 0600); err != nil {
		t.Fatal(err)
	}
	r.ui = &desktopui.SoftwareUpdates{}
	r.bind()
	if r.ui.Automatic || r.ui.OnAutomatic != nil || r.store.Save(true) == nil {
		t.Fatal("unknown configuration overwritten")
	}
	for _, tc := range []struct {
		err     error
		message string
	}{{errors.New("secret URL"), "检查失败"}, {nil, "最新版本"}, {appupdate.ErrMetadata, "发布包"}} {
		r.check = func(context.Context) (*appupdate.Release, error) { return nil, tc.err }
		r.ui.OnCheck()
		r.next(t)
		if r.ui.Busy || !strings.Contains(r.ui.Status, tc.message) || strings.Contains(r.ui.Status, "secret") {
			t.Fatal(r.ui.Status)
		}
	}
	r.cancel()
	r.finish(true, func() {})
}
