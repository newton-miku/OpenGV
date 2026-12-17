package appupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"opengv/internal/updatesig"
)

func stage(t *testing.T, exe string, data []byte) *Package {
	t.Helper()
	offer, err := selectRelease("v0.4.5", []record{fixture("v0.4.6", data)})
	if err != nil {
		t.Fatal(err)
	}
	value := -1
	p, err := offer.download(t.Context(), roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != offer.url() {
			t.Fatal("wrong asset")
		}
		return &http.Response{StatusCode: 200, ContentLength: int64(len(data)), Body: io.NopCloser(bytes.NewReader(data))}, nil
	}), exe, func(n int) {
		if n <= value || n > 100 {
			t.Fatalf("progress %d to %d", value, n)
		}
		value = n
	})
	if err != nil || value != 100 {
		t.Fatalf("download: %v progress=%d", err, value)
	}
	return p
}

func TestUpdateDownloadRejects(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "client.exe")
	if err := os.WriteFile(exe, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, body string
		length     int64
	}{
		{"short", "tes", -1}, {"extra", "tests", -1}, {"wrong content length", "test", 1},
		{"digest", "Test", -1}, {"not client", "test", -1}, {"cancel", "test", -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			offer := Release{Tag: "v1.0.0", size: 4, digest: sha256.Sum256([]byte("test"))}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			_, err := offer.download(ctx, roundTrip(func(req *http.Request) (*http.Response, error) {
				if tc.name == "cancel" {
					cancel()
				}
				resp := reply(tc.body)
				resp.ContentLength = tc.length
				return resp, nil
			}), exe, nil)
			if !errors.Is(err, ErrIntegrity) && !errors.Is(err, context.Canceled) {
				t.Fatalf("accepted invalid image: %v", err)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
				t.Fatal("abandoned staging file")
			}
		})
	}
}

func TestUpdateWindowsReplacement(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module opengv/cmd/opengv\n\ngo 1.24\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nimport \"fmt\"\nfunc main(){fmt.Print(\"updated\")}"), 0600); err != nil {
		t.Fatal(err)
	}
	image := filepath.Join(dir, "fixture.exe")
	build := exec.CommandContext(t.Context(), "go", "build", "-trimpath", "-o", image, ".")
	build.Dir = dir
	build.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	data, err := os.ReadFile(image)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"replace", "relaunch failed", "tamper", "target changed", "unrelated backup", "stored file swapped"} {
		t.Run(mode, func(t *testing.T) {
			exe := filepath.Join(t.TempDir(), "程序 with spaces.exe")
			write := func(path, stringData string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(stringData), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write(exe, "running")
			p := stage(t, exe, data)
			defer p.Discard()
			want := "running"
			switch mode {
			case "stored file swapped":
				foreign := p.temp + ".original"
				if err := os.Rename(p.temp, foreign); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p.temp, data, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(p.temp, p.staged.ModTime(), p.staged.ModTime()); err != nil {
					t.Fatal(err)
				}
			case "tamper":
				data[100] ^= 1
				if err := os.WriteFile(p.temp, data, 0600); err != nil {
					t.Fatal(err)
				}
				data[100] ^= 1
				if err := os.Chtimes(p.temp, p.staged.ModTime(), p.staged.ModTime()); err != nil {
					t.Fatal(err)
				}
			case "target changed":
				want = "other"
				write(exe, want)
			case "unrelated backup":
				write(exe+".opengv-previous", "old user file")
			}
			called := false
			err := p.Apply(func(path string) error {
				called = true
				if path != exe {
					t.Fatal("wrong target")
				}
				if err := os.Rename(path, path+".unexpected"); err == nil {
					t.Fatal("the validated image could be swapped before launch")
				}
				if mode == "relaunch failed" {
					return errors.New("start failed")
				}
				if mode != "replace" {
					t.Fatal("restarted unexpectedly")
				}
				output, err := exec.CommandContext(t.Context(), path).Output()
				if err != nil || string(output) != "updated" {
					t.Fatalf("restart: %q %v", output, err)
				}
				return nil
			})
			if (err == nil) != (mode == "replace") || called != (mode == "replace" || mode == "relaunch failed") {
				t.Fatalf("%v called=%t", err, called)
			}
			if mode == "replace" {
				exe += ".opengv-previous"
			}
			old, err := os.ReadFile(exe)
			if err != nil || string(old) != want {
				t.Fatalf("missing backup or rollback: %v", err)
			}
		})
	}

	// Exercise an image mapped by a running process, not just an inert file.
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	running := filepath.Join(dir, "running-test.exe")
	if err := os.WriteFile(running, b, 0700); err != nil {
		t.Fatal(err)
	}
	helper := exec.CommandContext(t.Context(), running, "-test.run=^TestUpdateLiveImage$")
	helper.Dir = dir
	helper.Env = append(os.Environ(), "OGV_TEST_UPDATE_FIXTURE=1")
	if out, err := helper.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	got, err := os.ReadFile(running)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("live executable not replaced")
	}
}

func TestUpdateLiveImage(t *testing.T) {
	exe, err := os.Executable()
	if err != nil || os.Getenv("OGV_TEST_UPDATE_FIXTURE") != "1" || filepath.Base(exe) != "running-test.exe" {
		t.Skip("child only")
	}
	b, err := os.ReadFile(filepath.Join(filepath.Dir(exe), "fixture.exe"))
	if err != nil {
		t.Fatal(err)
	}
	// Roll back to the process's own mapped image, then repeat successfully.
	badLaunch := stage(t, exe, b)
	rejected := errors.New("failed startup")
	if err := badLaunch.Apply(func(string) error { return rejected }); !errors.Is(err, rejected) || !sameFile(exe, badLaunch.original) {
		t.Fatalf("mapped image rollback failed: %v", err)
	}
	badLaunch.Discard()
	p := stage(t, exe, b)
	defer p.Discard()
	if err := p.Apply(nil); err != nil {
		t.Fatal(err)
	}
}

// Explicit network probe. Verify the public release in an isolated directory.
// Do not install or launch the downloaded software.
func TestUpdatePublishedAsset(t *testing.T) {
	if os.Getenv("OGV_TEST_UPDATE_DOWNLOAD") != "1" {
		t.Skip("optional GitHub release check")
	}
	r, err := Check(t.Context(), "v0.4.6-beta0")
	if err != nil || r == nil {
		t.Fatalf("no public release: %v", err)
	}
	if err := r.verifySignature(t.Context(), nil, updatesig.PublicKey()); err != nil {
		t.Fatalf("signature verification failed: %v", err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "OpenGV.exe")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := r.download(t.Context(), nil, path, nil)
	if err != nil {
		t.Fatalf("public download failed: %T", err)
	}
	defer p.Discard()
	f, err := p.verifiedFile()
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	t.Logf("verified %s (%d bytes)", r.Tag, r.size)
}
