//go:build !windows && (!linux || android)

package account

func collectSystemHost(string) (systemHost, *cpuTicks) { return systemHost{}, nil }
