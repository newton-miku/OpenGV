package main

import (
	"errors"
	"slices"
	"testing"

	"opengv/internal/desktopui"
)

func TestFilePaneNavigationHistory(t *testing.T) {
	c := &fileTransferController{demo: true}
	for _, p := range []*fileTransferPane{&c.local, &c.remote} {
		p.dir = "start"
		bad := "start"
		p.list = func(dir string) ([]desktopui.TransferEntry, error) {
			if dir == bad {
				return nil, errors.New("listing unavailable")
			}
			return []desktopui.TransferEntry{{Name: dir}}, nil
		}
		check := func(dir string, ready bool, history ...string) {
			t.Helper()
			if p.dir != dir || p.ready != ready || p.loading || !slices.Equal(p.history, history) || (c.back(p) != nil) != (len(history) > 0) {
				t.Fatalf("dir=%q ready=%t loading=%t history=%q; want %q %t %q", p.dir, p.ready, p.loading, p.history, dir, ready, history)
			}
		}
		c.load(p, "start", false) // Initial configured path is not a visited directory.
		check("start", false)
		c.load(p, "A", false)
		check("A", true)
		c.load(p, "B", false)
		check("B", true, "A")
		c.load(p, "B", false) // Refresh does not duplicate the current directory.
		check("B", true, "A")
		bad = "A"
		c.load(p, "A", true) // Failed Back neither changes the listing nor consumes history.
		check("B", false, "A")
		if len(p.entries) != 1 || p.entries[0].Name != "B" {
			t.Fatalf("failed navigation changed listing: %+v", p.entries)
		}
		bad = ""
		c.load(p, "C", false) // B was still the last committed directory after the failure.
		check("C", true, "A", "B")
		c.load(p, "B", true)
		check("B", true, "A")
		c.load(p, "A", true)
		check("A", true)
	}
}
