//go:build ogv_traffic_test

package media

import "testing"

func TestAsyncDrainOnRejectedInput(t *testing.T) {
	if !preservesAsyncDrain() {
		t.Fatal("asynchronous output lost, repeated or attributed to a rejected input")
	}
}
