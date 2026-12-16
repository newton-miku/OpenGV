package winapi

import (
	"debug/pe"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// This fixture intercepts every clipboard/window call at compile time.
// Only UTF conversion and allocation go to the actual Win32 runtime.
func TestClipboardNativeOwnership(t *testing.T) {
	if os.Getenv("OGV_TEST_MEDIA_NATIVE") != "1" {
		t.Skip("set OGV_TEST_MEDIA_NATIVE=1 for the isolated native fixture")
	}
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "g++"
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "clipboard-test.exe")
	cmd := exec.Command(cxx, "-std=c++17", "-O2", "testdata/clipboard_fixture.cc", "-o", exe)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	// Catch a missing fake (including format registration) before the
	// fixture could reach the real clipboard or create a window.
	fixture, err := pe.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	imports, err := fixture.ImportedSymbols()
	fixture.Close()
	if err != nil {
		t.Fatal(err)
	}
	if len(imports) == 0 {
		t.Fatal("cannot verify clipboard fixture: empty import table")
	}
	for _, symbol := range imports {
		if strings.Contains(symbol, "Clipboard") || strings.Contains(symbol, "CreateWindowEx") ||
			strings.Contains(symbol, "DestroyWindow") {
			t.Fatalf("clipboard fixture imports a real UI function: %s", symbol)
		}
	}
	cmd = exec.Command(exe)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("clipboard fixture: %v\n%s", err, out)
	}
}
