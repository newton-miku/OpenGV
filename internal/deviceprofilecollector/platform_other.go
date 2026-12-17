//go:build !windows

package deviceprofilecollector

import "os"

// OS family, an independent OpenGV UUID and a single NIC description use
// portable sources. Leave other fields empty on unsupported platforms.
func platformProbes() []*probe { return nil }

func openUUID(path string) (*os.File, error) { return os.Open(path) }

func publishUUID(temp, path string) error { return os.Link(temp, path) }
