package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRelayBandwidthPreflight(t *testing.T) {
	f := "--check-relay-bandwidth"
	for _, tc := range []struct {
		name, env string
		args      []string
		want      string
		bad       bool
	}{
		{"unset", "", []string{f}, "max-bps=0 B/s; receiver grant=0 kbit/s", false},
		{"explicit", "", []string{f, "--max-bps=1500000"}, "max-bps=1500000 B/s; receiver grant=12000 kbit/s", false},
		{"env only", "--max-bps=1500000", []string{f}, "max-bps=1500000 B/s; receiver grant=12000 kbit/s", false},
		{"agree", "--max-bps=125124", []string{f, "--max-bps=125124"}, "max-bps=125124 B/s; receiver grant=1000 kbit/s", false},
		{"explicit zero", "--max-bps=0", []string{f}, "max-bps=0 B/s; receiver grant=0 kbit/s", false},
		{"overlimit", "", []string{"--max-bps=25000001"}, "--max-bps", true},
		{"underlimit", "--max-bps=124999", nil, "--max-bps", true},
		{"bad prefix", "max-bps=1500000", []string{f}, turnBandwidthEnv, true},
		{"duplicate args", "--max-bps=1500000 --max-bps=0", []string{f}, "--max-bps", true},
		{"env conflict", "--max-bps=1500000", []string{"--max-bps=0"}, turnBandwidthEnv, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(turnBandwidthEnv, tc.env)
			if tc.env == "" {
				if err := os.Unsetenv(turnBandwidthEnv); err != nil {
					t.Fatal(err)
				}
			}
			var out bytes.Buffer
			dir := filepath.Join(t.TempDir(), "must-not-exist")
			args := append([]string{"serve", "--data-dir", dir, "--listen", "invalid-address"}, tc.args...)
			err := run(t.Context(), args, strings.NewReader(""), &out)
			if tc.bad {
				if err == nil || !strings.Contains(err.Error(), tc.want) || out.Len() != 0 {
					t.Fatalf("expected configuration error before startup; got %v", err)
				}
			} else if err != nil || !strings.Contains(out.String(), tc.want) {
				t.Fatalf("read-only preflight: %v, output %q", err, out.String())
			}
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatal("preflight touched account database")
			}
		})
	}
}

func TestRelayBandwidthServiceTemplateParity(t *testing.T) {
	readTemplate := func(name string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("..", "..", "deploy", name))
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(b), "\r\n", "\n")
	}
	const envLine = "EnvironmentFile=-/etc/opengv/turn-bandwidth.env\n"
	turn := readTemplate("ogv-turn.service.example")
	broker := readTemplate("opengv-accountd.service.example")
	if !strings.Contains(turn, envLine) || !strings.Contains(broker, envLine) || !strings.Contains(turn, "ExecStart=/usr/bin/turnserver -c /etc/ogv-turn/turnserver.conf $"+turnBandwidthEnv+"\n") {
		t.Fatal("service templates no longer use one optional limit or standalone argument expansion")
	}
	example := readTemplate("turn-bandwidth.env.example")
	var entries []string
	for _, line := range strings.Split(example, "\n") {
		if line != "" && !strings.HasPrefix(line, "#") {
			entries = append(entries, line)
		}
	}
	if len(entries) != 1 || !strings.HasPrefix(entries[0], turnBandwidthEnv+"=") {
		t.Fatal("expected a single shared coturn argument in the example")
	}
	t.Setenv(turnBandwidthEnv, strings.TrimPrefix(entries[0], turnBandwidthEnv+"="))
	var out bytes.Buffer
	if err := run(t.Context(), []string{"serve", "--check-relay-bandwidth"}, strings.NewReader(""), &out); err != nil || !strings.Contains(out.String(), "1500000 B/s; receiver grant=12000 kbit/s") {
		t.Fatalf("example changed its documented units: %v, %q", err, out.String())
	}
}
