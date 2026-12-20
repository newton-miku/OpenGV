package media

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Build a separate process to select the real SW MFT or explicit NVENC on a
// generated D3D texture. Production selection stays HW-first; never attach
// to a user's desktop or change system/driver settings for this matrix.
func TestNativeMediaEvidence(t *testing.T) {
	if os.Getenv("OGV_TEST_MEDIA_NATIVE") != "1" {
		t.Skip("set OGV_TEST_MEDIA_NATIVE=1 to build the isolated Windows backend fixture")
	}
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "g++"
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "frame-evidence.exe")
	build := exec.Command(cxx, "-std=c++17", "-O2", "frame_evidence_fixture.cc", "-o", exe,
		"-ld3d11", "-ldxgi", "-lmfplat", "-lmfuuid", "-lmfreadwrite", "-lole32", "-loleaut32", "-luuid", "-luser32", "-lgdi32")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building native fixture: %v\n%s", err, out)
	}
	for _, mode := range []string{
		"metadata", "capture", "capture-scale", "capture-scale-nvenc",
		"mf-output-faults", "software", "nvenc", "mf-profiles", "nvenc-profiles",
		"decoder-modes", "decoder-d3d11", "decoder-faults",
	} {
		t.Run(mode, func(t *testing.T) {
			cmd := exec.Command(exe, mode)
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			var code *exec.ExitError
			if errors.As(err, &code) && code.ExitCode() == 77 {
				t.Skipf("requested native backend or evidence unavailable: %s", out)
			}
			if err != nil {
				t.Fatalf("native %s: %v\n%s", mode, err, out)
			}
			t.Logf("%s", out)
		})
	}
}
