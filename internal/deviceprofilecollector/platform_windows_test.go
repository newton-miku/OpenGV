package deviceprofilecollector

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Check the public Win32 structures without querying any real machine data.
func TestDeviceProfileWindowsLayoutAndRoleFixtures(t *testing.T) {
	if boundedMiB(8192*1024, 1024) != 8192 || boundedMiB(8192<<20, 1<<20) != 8192 || boundedMiB(1<<63, 1024) != 0 {
		t.Fatal("physical memory units or wire-format ceiling")
	}
	if unsafe.Sizeof(memoryStatusEx{}) != 64 || unsafe.Sizeof(displayDevice{}) != 840 {
		t.Fatal("Win32 structure layout")
	}
	for _, tc := range []struct {
		model string
		role  uintptr
		want  string
	}{
		{"fixture", 0, ""}, {"fixture", 1, "desktop"}, {"fixture", 2, "laptop"}, {"fixture", 3, "desktop"},
		{"fixture", 4, "server"}, {"fixture", 5, "server"}, {"fixture", 6, ""}, {"fixture", 7, "server"}, {"fixture", 8, "tablet"},
		{" VIRTUAL MACHINE ", 1, "vm"}, {"fuzzy model not classified", 123, ""},
	} {
		if windowsDeviceType(tc.model, tc.role) != tc.want {
			t.Fatal("role mapped to unjustified device type")
		}
	}
	if hardwareText(" To be filled by O.E.M. ") != "" || hardwareText(" Sample Board 24 ") != "Sample Board 24" {
		t.Fatal("board placeholder or label")
	}
}

func TestDeviceProfileUUIDWindowsPublishSharing(t *testing.T) {
	dir := t.TempDir()
	stored := profileUUID(t.Context(), dir)
	if stored == "" {
		t.Fatal("failed to persist fixture")
	}
	path := filepath.Join(dir, uuidFile)
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}

	// Keep DELETE access open like MoveFileEx after the name becomes visible.
	// Sharing only reads also checks that the reader requests no write or delete access.
	for _, tc := range []struct {
		name    string
		share   uint32
		want    string
		wantErr error
	}{
		{"publishing", windows.FILE_SHARE_READ, stored, nil},
		{"exclusive", 0, "", windows.ERROR_SHARING_VIOLATION},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, err := windows.CreateFile(name, windows.DELETE, tc.share, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer windows.CloseHandle(h)
			if got, err := readUUID(path); got != tc.want || !errors.Is(err, tc.wantErr) {
				t.Fatalf("unexpected UUID read result (error: %v)", err)
			}
			if profileUUID(t.Context(), dir) != tc.want {
				t.Fatal("unexpected profile UUID under sharing constraint")
			}
		})
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != stored+"\n" {
		t.Fatal("persisted UUID changed")
	}
}
