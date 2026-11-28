package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDeviceIDPersists(t *testing.T) {
	dir := t.TempDir()
	first, err := loadDeviceIDFrom(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 9 || first[0] == '0' {
		t.Fatalf("generated device id %q is not a nine-digit identity", first)
	}
	second, err := loadDeviceIDFrom(dir)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("device id changed across loads: %q vs %q", first, second)
	}
	if err := os.WriteFile(filepath.Join(dir, "OpenGV", "device-id"), []byte(" 296942792 \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	parsed, err := loadDeviceIDFrom(dir)
	if err != nil {
		t.Fatal(err)
	}
	if parsed != "296942792" {
		t.Fatalf("stored id not reused: %q", parsed)
	}
	if err := os.WriteFile(filepath.Join(dir, "OpenGV", "device-id"), []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	if id, err := loadDeviceIDFrom(dir); err != nil || len(id) != 9 {
		t.Fatalf("corrupt id file must regenerate, got %q err %v", id, err)
	}
}
