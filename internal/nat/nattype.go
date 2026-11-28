package nat

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"
)

// NATClass describes the mapping behavior observed on one local UDP socket.
type NATClass uint8

const (
	NATUnknown NATClass = iota
	NATCone
	NATLinearSymmetric
	NATRandomSymmetric
	NATBlocked
)

func (class NATClass) String() string {
	switch class {
	case NATCone:
		return "cone"
	case NATLinearSymmetric:
		return "linear-symmetric"
	case NATRandomSymmetric:
		return "random-symmetric"
	case NATBlocked:
		return "blocked"
	default:
		return "unknown"
	}
}

var (
	ErrNATServerPlan          = errors.New("NAT classification needs at least three distinct STUN servers")
	ErrNATInsufficientSamples = errors.New("NAT classification has insufficient STUN samples")
)

// ClassifyResult retains the observations needed to predict later mappings.
// Base is the most recently observed external port, not the next allocation.
type ClassifyResult struct {
	Class    NATClass
	Base     int
	Stride   int
	Samples  int
	Observed []netip.AddrPort
}

// STUNQueryFunc permits a deterministic transport fixture. Implementations must
// use conn for every request so all observations share one local socket.
type STUNQueryFunc func(ctx context.Context, conn *net.UDPConn, server netip.AddrPort, timeout time.Duration) (netip.AddrPort, error)

// ClassifyOptions controls NAT classification. Conn is optional; a supplied
// socket must be dedicated to this call because its deadlines are temporarily
// replaced. The default Query sends ordinary RFC 5389 Binding requests.
type ClassifyOptions struct {
	Servers []netip.AddrPort
	Conn    *net.UDPConn
	Timeout time.Duration
	Query   STUNQueryFunc
}

// ClassifyNAT returns only the class. Use ClassifyNATWithResult when port
// prediction parameters are needed by PlanPunch.
func ClassifyNAT(ctx context.Context, options ClassifyOptions) (NATClass, error) {
	result, err := ClassifyNATWithResult(ctx, options)
	return result.Class, err
}

// ClassifyNATWithResult queries at least three distinct STUN endpoints in order
// over one socket. Fewer than three answers degrade to NATUnknown; no answers
// indicate NATBlocked. Both cases retain any observations already collected.
func ClassifyNATWithResult(ctx context.Context, options ClassifyOptions) (ClassifyResult, error) {
	if err := validateClassifyServers(options.Servers); err != nil {
		return ClassifyResult{Class: NATUnknown}, err
	}
	if err := ctx.Err(); err != nil {
		return ClassifyResult{Class: NATUnknown}, err
	}
	conn := options.Conn
	owned := false
	if conn == nil {
		var err error
		conn, err = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
		if err != nil {
			return ClassifyResult{Class: NATUnknown}, fmt.Errorf("open NAT classification socket: %w", err)
		}
		owned = true
	}
	if owned {
		defer conn.Close()
	}
	timeout := options.Timeout
	if timeout <= 0 {
		timeout = 400 * time.Millisecond
	}
	query := options.Query
	if query == nil {
		query = querySTUNBinding
	}
	observed := make([]netip.AddrPort, 0, len(options.Servers))
	for _, server := range options.Servers {
		mapped, err := query(ctx, conn, server, timeout)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				result := summarizeNATObservations(observed)
				result.Class = NATUnknown
				return result, ctxErr
			}
			continue
		}
		if mapped.IsValid() && mapped.Port() != 0 {
			observed = append(observed, netip.AddrPortFrom(mapped.Addr().Unmap(), mapped.Port()))
		}
	}
	result := summarizeNATObservations(observed)
	if len(observed) == 0 {
		result.Class = NATBlocked
		return result, nil
	}
	if len(observed) < 3 {
		result.Class = NATUnknown
		return result, fmt.Errorf("%w: got %d of %d", ErrNATInsufficientSamples, len(observed), len(options.Servers))
	}
	allSamePort := true
	for _, mapped := range observed[1:] {
		if mapped.Port() != observed[0].Port() {
			allSamePort = false
			break
		}
	}
	if allSamePort {
		result.Class = NATCone
		return result, nil
	}
	stride := int(observed[1].Port()) - int(observed[0].Port())
	linear := stride > 0
	for index := 2; index < len(observed); index++ {
		if int(observed[index].Port())-int(observed[index-1].Port()) != stride {
			linear = false
			break
		}
	}
	if linear {
		result.Class = NATLinearSymmetric
		result.Stride = stride
		return result, nil
	}
	result.Class = NATRandomSymmetric
	result.Stride = 0
	return result, nil
}

func validateClassifyServers(servers []netip.AddrPort) error {
	if len(servers) < 3 {
		return ErrNATServerPlan
	}
	seen := make(map[netip.AddrPort]struct{}, len(servers))
	for _, server := range servers {
		if !server.IsValid() || server.Port() == 0 {
			return fmt.Errorf("%w: invalid endpoint %v", ErrNATServerPlan, server)
		}
		server = netip.AddrPortFrom(server.Addr().Unmap(), server.Port())
		if _, duplicate := seen[server]; duplicate {
			return fmt.Errorf("%w: duplicate endpoint %v", ErrNATServerPlan, server)
		}
		seen[server] = struct{}{}
	}
	return nil
}

func summarizeNATObservations(observed []netip.AddrPort) ClassifyResult {
	result := ClassifyResult{
		Class:    NATUnknown,
		Samples:  len(observed),
		Observed: append([]netip.AddrPort(nil), observed...),
	}
	if len(observed) == 0 {
		return result
	}
	result.Base = int(observed[len(observed)-1].Port())
	if len(observed) > 1 {
		stride := int(observed[1].Port()) - int(observed[0].Port())
		if stride > 0 {
			stable := true
			for index := 2; index < len(observed); index++ {
				if int(observed[index].Port())-int(observed[index-1].Port()) != stride {
					stable = false
					break
				}
			}
			if stable {
				result.Stride = stride
			}
		}
	}
	return result
}

func querySTUNBinding(ctx context.Context, conn *net.UDPConn, server netip.AddrPort, timeout time.Duration) (netip.AddrPort, error) {
	if err := ctx.Err(); err != nil {
		return netip.AddrPort{}, err
	}
	var transaction [12]byte
	if _, err := rand.Read(transaction[:]); err != nil {
		return netip.AddrPort{}, err
	}
	request := make([]byte, 20)
	binary.BigEndian.PutUint16(request[0:], bindRequest)
	binary.BigEndian.PutUint32(request[4:], stunMagic)
	copy(request[8:], transaction[:])

	deadline := time.Now().Add(timeout)
	if contextDeadline, ok := ctx.Deadline(); ok && contextDeadline.Before(deadline) {
		deadline = contextDeadline
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return netip.AddrPort{}, err
	}
	stopWatch := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-ctx.Done():
			_ = conn.SetDeadline(time.Now())
		case <-stopWatch:
		}
	}()
	defer func() {
		close(stopWatch)
		<-watchDone
		_ = conn.SetDeadline(time.Time{})
	}()

	server = netip.AddrPortFrom(server.Addr().Unmap(), server.Port())
	if _, err := conn.WriteToUDPAddrPort(request, server); err != nil {
		return netip.AddrPort{}, err
	}
	buffer := make([]byte, 1500)
	for {
		read, from, err := conn.ReadFromUDPAddrPort(buffer)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return netip.AddrPort{}, ctxErr
			}
			return netip.AddrPort{}, err
		}
		from = netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
		if from != server {
			continue
		}
		ip, port, ok := parseBinding(buffer[:read], transaction)
		if !ok || port <= 0 {
			continue
		}
		address, err := netip.ParseAddr(ip)
		if err != nil {
			continue
		}
		return netip.AddrPortFrom(address.Unmap(), uint16(port)), nil
	}
}
