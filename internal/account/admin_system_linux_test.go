//go:build linux && !android

package account

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestSystemLinuxStatfsUnits(t *testing.T) {
	stat := unix.Statfs_t{Blocks: 100, Bfree: 15, Bavail: 10, Bsize: 4096, Frsize: 1024}
	for _, fragment := range []bool{true, false} {
		unit := uint64(1024)
		if !fragment {
			stat.Frsize = 0
			unit = 4096
		}
		want := systemCapacity{Total: 100 * unit, Available: 10 * unit, Used: 85 * unit}
		if got := linuxDiskCapacity(stat); got == nil || *got != want {
			t.Errorf("statfs fragment=%t: %+v, want %+v", fragment, got, want)
		}
	}
	stat.Bsize = 0
	if got := linuxDiskCapacity(stat); got != nil {
		t.Errorf("zero block unit yielded %+v", got)
	}
}

func TestSystemLinuxProcFirstLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "proc-stat")
	if got := procFirstLine(path); got != "" {
		t.Fatalf("missing proc entry: %q", got)
	}
	for _, tt := range []struct{ text, want string }{
		{"cpu 1 2 3 4\ncpu0 9 9 9 9\n", "cpu 1 2 3 4\n"},
		{"cpu 1 2 3 4", "cpu 1 2 3 4"},
		{strings.Repeat("1", 8192) + "\n", ""},
	} {
		if err := os.WriteFile(path, []byte(tt.text), 0600); err != nil {
			t.Fatal(err)
		}
		if got := procFirstLine(path); got != tt.want {
			t.Errorf("first proc line of %d bytes: %q, want %q", len(tt.text), got, tt.want)
		}
	}
}

func TestSystemLinuxDataDirectoryFilesystem(t *testing.T) {
	dir := t.TempDir()
	host, _ := collectSystemHost(dir)
	var stat unix.Statfs_t
	if err := unix.Statfs(dir, &stat); err != nil {
		t.Fatal(err)
	}
	want := linuxDiskCapacity(stat)
	if want == nil || host.DataDisk == nil || host.DataDisk.Total != want.Total || host.DataDisk.Available > host.DataDisk.Total-host.DataDisk.Used {
		t.Fatalf("data-directory filesystem: got %+v, statfs %+v", host.DataDisk, want)
	}
	if missing, _ := collectSystemHost(filepath.Join(dir, "missing")); missing.DataDisk != nil {
		t.Fatalf("missing data directory reported a disk: %+v", missing.DataDisk)
	}
}
