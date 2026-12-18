package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"opengv/internal/account"
	"opengv/internal/appupdate"
	"opengv/internal/hostedinvite"
)

func endpoints(origin, viewer, signal string) (*account.Client, []string, error) {
	for _, v := range []string{origin, viewer, signal} {
		if strings.ContainsAny(v, "'\"\\?#") || strings.IndexFunc(v, func(r rune) bool { return r <= 32 || r > 126 }) >= 0 {
			return nil, nil, errors.New("invalid public endpoint")
		}
	}
	client, err := account.NewClient(origin, false)
	if err != nil {
		return nil, nil, errors.New("set OGV_ACCOUNT_URL to a valid HTTPS origin")
	}
	values := []string{"main.accountServerURL=" + strings.TrimSuffix(origin, "/")}
	if viewer != "" || signal != "" {
		cfg := hostedinvite.Config{ViewerBase: viewer, HostSignal: signal}
		if !strings.HasPrefix(viewer, "https://") || cfg.Validate() != nil {
			return nil, nil, errors.New("set both OGV_VIEWER_BASE (HTTPS) and OGV_HOST_SIGNAL (WSS)")
		}
		values = append(values, "main.webInviteViewerBase="+viewer, "main.webInviteHostSignal="+signal)
	}
	return client, values, nil
}

// A local profile is only read on explicit request. Never combine a partial
// profile with ambient values from a different deployment.
type profile struct {
	Account string `json:"accountURL"`
	Viewer  string `json:"viewerBase"`
	Signal  string `json:"hostSignal"`
}

func readProfile(path string) (profile, error) {
	if path == "" {
		return profile{os.Getenv("OGV_ACCOUNT_URL"), os.Getenv("OGV_VIEWER_BASE"), os.Getenv("OGV_HOST_SIGNAL")}, nil
	}
	var p profile
	f, err := os.Open(path)
	if err != nil {
		return p, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 16385))
	if err != nil {
		return p, err
	}
	raw = bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if len(raw) > 16384 || !json.Valid(raw) || decoder.Decode(&p) != nil || p.Account == "" {
		return profile{}, errors.New("invalid preview profile; expected accountURL, viewerBase and hostSignal")
	}
	return p, nil
}

func previewFlags(values []string, version string, updates bool) (string, error) {
	if version != "" && !appupdate.ValidVersion(version) {
		return "", errors.New("invalid preview version")
	}
	if updates && version == "" {
		return "", errors.New("GitHub updates require an explicit version")
	}
	ld := "-s -w -H windowsgui -X " + strings.Join(values, " -X ")
	if version != "" {
		ld += " -X main.version=" + version
	}
	if updates {
		ld += " -X main.updateSource=github"
	}
	return ld, nil
}

func build(path, version string, updates bool) error {
	p, err := readProfile(path)
	if err != nil {
		return err
	}
	client, values, err := endpoints(p.Account, p.Viewer, p.Signal)
	if err != nil {
		return err
	}
	ld, err := previewFlags(values, version, updates)
	if err != nil {
		return err
	}
	cfg, err := client.ClientConfig(context.Background())
	if err != nil {
		return errors.New("account client-config unavailable or incompatible")
	}
	if account.IsConfigNotPublished(cfg) {
		fmt.Println("Warning: account server has not published ICE settings")
	}
	if err := os.MkdirAll("dist", 0755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("dist", "preview-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	const name = "OpenGV-local-windows-amd64.exe"
	exe := filepath.Join(tmp, name)
	// Use the same native video build and tray integration as Windows CI.
	cmd := exec.Command("pwsh", "-NoProfile", "-NonInteractive", "-Command", "./tools/build-video.ps1 -Output $env:OGV_PREVIEW_OUT -LinkFlags $env:OGV_PREVIEW_FLAGS")
	cmd.Env = append(os.Environ(), "OGV_PREVIEW_OUT="+exe, "OGV_PREVIEW_FLAGS="+ld, "CGO_ENABLED=1", "GOOS=windows", "GOARCH=amd64", "CGO_LDFLAGS=-Wl,-Bstatic -l:libstdc++.a -l:libwinpthread.a -l:libgcc_eh.a -l:libgcc.a -Wl,-Bdynamic")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		return err
	}
	for _, value := range values {
		_, url, _ := strings.Cut(value, "=")
		if !bytes.Contains(data, []byte(url)) {
			return errors.New("public endpoint missing in output")
		}
	}
	if err := os.Rename(exe, filepath.Join("dist", name)); err != nil {
		return err
	}
	fmt.Printf("Built dist/%s (account enabled, web invite: %t)\n", name, len(values) == 3)
	return nil
}

func main() {
	path := flag.String("config", "", "JSON file of public endpoints (instead of environment variables)")
	version := flag.String("version", "", "version label for the Windows preview, e.g. v0.4.6-beta3")
	updates := flag.Bool("github-updates", false, "opt in to signed official updates, which replace the deployment settings")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := build(*path, *version, *updates); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
