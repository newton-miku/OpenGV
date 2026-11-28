package nat

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/huin/goupnp/dcps/internetgateway2"
)

// UPnPMapper handles UPnP port mapping discovery and cleanup.
type UPnPMapper struct {
	dev    internetgateway2.WANIPConnection1
	port   uint16
	mapped bool
}

// DiscoverGateway finds and returns a UPnP-capable gateway device within timeout.
// Returns nil if no UPnP device is found or if context is cancelled.
func DiscoverGateway(ctx context.Context, timeout time.Duration) (*UPnPMapper, error) {
	if timeout <= 0 {
		timeout = 500 * time.Millisecond
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	wac1, _, err := internetgateway2.NewWANIPConnection1ClientsCtx(ctx)
	if err != nil {
		return nil, fmt.Errorf("UPnP discovery failed: %w", err)
	}
	if len(wac1) == 0 {
		return nil, fmt.Errorf("no UPnP devices found")
	}

	return &UPnPMapper{dev: *wac1[0]}, nil
}

// MapPort requests a port mapping via UPnP.
// Returns the external port if successful.
func (m *UPnPMapper) MapPort(ctx context.Context, protocol string, internalPort, externalPort uint16, description string) (uint16, error) {
	if m == nil {
		return 0, fmt.Errorf("UPnPMapper is nil")
	}

	// Get local IP address for mapping
	localIP, err := getLocalIP()
	if err != nil {
		return 0, fmt.Errorf("failed to get local IP: %w", err)
	}

	// Request port mapping
	// Duration: 3600 seconds (1 hour)
	err = m.dev.AddPortMappingCtx(ctx, "", externalPort, protocol, internalPort, localIP, true, description, 3600)
	if err != nil {
		return 0, fmt.Errorf("UPnP port mapping failed: %w", err)
	}

	m.port = externalPort
	m.mapped = true
	return externalPort, nil
}

// Cleanup removes the port mapping.
func (m *UPnPMapper) Cleanup(ctx context.Context) error {
	if m == nil || !m.mapped {
		return nil
	}

	return m.dev.DeletePortMappingCtx(ctx, "", m.port, "UDP")
}

// getLocalIP returns the preferred local IP address
// by connecting to an external address (without actually sending data).
func getLocalIP() (string, error) {
	conn, err := net.Dial("udp", "8.8.8.8:80")
	if err != nil {
		return "", err
	}
	defer conn.Close()

	localAddr := conn.LocalAddr().(*net.UDPAddr)
	return localAddr.IP.String(), nil
}
