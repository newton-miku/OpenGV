package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"

	"opengv/internal/hostedinvite"
)

const (
	webInviteConfigName = "opengv-webinvite.json"
	webInviteConfigSize = 8192
)

var (
	errWebInviteNoConfig = errors.New("web invite: configuration not found")
	errWebInviteConfig   = errors.New("web invite: configuration unavailable or invalid")
	// Set at build time with -ldflags "-X main.webInviteViewerBase=https://... -X main.webInviteHostSignal=wss://..."
	webInviteViewerBase string
	webInviteHostSignal string
)

// A missing option chooses the executable directory. An explicitly empty
// option is a usage error, not permission to use a different deployment.
func registerWebInviteConfig(fs *flag.FlagSet) *string {
	var path string
	fs.Func("web-invite-config", "网页协助部署配置（默认读取程序旁的 opengv-webinvite.json，缺失时使用内置配置）", func(s string) error {
		if s == "" {
			return errors.New("必须指定网页协助部署配置路径")
		}
		path = s
		return nil
	})
	return &path
}

// An explicit path is authoritative (relative paths use the launch directory).
// With no flag there is exactly one lookup: beside the running executable.
func webInviteConfigPath(explicit string, executable func() (string, error)) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	exe, err := executable()
	if err != nil || !filepath.IsAbs(exe) {
		return "", errWebInviteConfig
	}
	return filepath.Join(filepath.Dir(exe), webInviteConfigName), nil
}

func loadWebInviteConfig(explicit string) (hostedinvite.Config, error) {
	return loadWebInviteConfigFrom(explicit, os.Executable, hostedinvite.Config{
		ViewerBase: webInviteViewerBase,
		HostSignal: webInviteHostSignal,
	})
}

func loadWebInviteConfigFrom(explicit string, executable func() (string, error), embedded hostedinvite.Config) (hostedinvite.Config, error) {
	var cfg hostedinvite.Config
	p, err := webInviteConfigPath(explicit, executable)
	if err != nil {
		return cfg, err
	}
	f, err := os.Open(p)
	if errors.Is(err, os.ErrNotExist) {
		// Only a missing default file permits switching to the embedded deployment.
		if explicit != "" || (embedded.ViewerBase == "" && embedded.HostSignal == "") {
			return cfg, errWebInviteNoConfig
		}
		if embedded.Validate() != nil {
			return cfg, errWebInviteConfig
		}
		return embedded, nil
	}
	if err != nil {
		return cfg, errWebInviteConfig
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > webInviteConfigSize {
		return cfg, errWebInviteConfig
	}
	// Decode only canonical keys, each exactly once. Do not echo the file,
	// path, JSON errors or malformed endpoint values into logs/UI.
	b, err := io.ReadAll(io.LimitReader(f, webInviteConfigSize+1))
	if err != nil || len(b) > webInviteConfigSize {
		return cfg, errWebInviteConfig
	}
	d := json.NewDecoder(bytes.NewReader(b))
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return cfg, errWebInviteConfig
	}
	seen := make(map[string]bool, 2)
	for d.More() {
		t, err := d.Token()
		k, ok := t.(string)
		if err != nil || !ok || seen[k] {
			return cfg, errWebInviteConfig
		}
		seen[k] = true
		switch k {
		case "viewerBase":
			err = d.Decode(&cfg.ViewerBase)
		case "hostSignal":
			err = d.Decode(&cfg.HostSignal)
		default:
			return cfg, errWebInviteConfig
		}
		if err != nil {
			return cfg, errWebInviteConfig
		}
	}
	end, err := d.Token()
	if err != nil || end != json.Delim('}') || len(seen) != 2 || d.Decode(new(any)) != io.EOF || cfg.Validate() != nil {
		return hostedinvite.Config{}, errWebInviteConfig
	}
	return cfg, nil
}
