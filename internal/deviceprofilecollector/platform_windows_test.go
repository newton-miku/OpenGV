package deviceprofilecollector

import (
	"testing"
	"unsafe"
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
