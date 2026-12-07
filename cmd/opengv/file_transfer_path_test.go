package main

import "testing"

// The service resolves relative paths against the peer's home directory: the
// empty path is the root, and navigation must not climb above it.
func TestRemoteTransferParent(t *testing.T) {
	cases := map[string]string{
		"": "", "Desktop": "", "Desktop/a": "Desktop", "a/b/c": "a/b", "Desktop\\a": "Desktop", "..": "", "../..": "",
	}
	for dir, want := range cases {
		if got := remoteTransferParent(dir); got != want {
			t.Errorf("remoteTransferParent(%q) = %q, want %q", dir, got, want)
		}
	}
}

func TestRemoteTransferBreadcrumb(t *testing.T) {
	cases := map[string]string{
		"": "远程主目录", "Desktop": "主目录 / Desktop", "Desktop/项目": "主目录 / Desktop / 项目",
	}
	for dir, want := range cases {
		if got := remoteTransferBreadcrumb(dir); got != want {
			t.Errorf("remoteTransferBreadcrumb(%q) = %q, want %q", dir, got, want)
		}
	}
}
