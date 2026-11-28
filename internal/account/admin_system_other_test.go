//go:build !windows && (!linux || android)

package account

import "testing"

func TestSystemOtherPlatformNoHostCounters(t *testing.T) {
	host, ticks := collectSystemHost(t.TempDir())
	if host != (systemHost{}) || ticks != nil {
		t.Fatalf("unsupported host should supply explicit nulls: %+v, cpu=%v", host, ticks)
	}
}
