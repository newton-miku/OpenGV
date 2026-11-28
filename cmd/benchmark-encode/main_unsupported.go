//go:build !windows || !cgo

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "benchmark-encode requires Windows and CGO_ENABLED=1 (Windows Media Foundation)")
	os.Exit(1)
}
