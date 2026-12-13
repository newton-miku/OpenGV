// Package nat 提供 STUN 探测与简单房间信令，用于把 OpenGV 从局域网扩展到公网直连。
package nat

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"time"
)

const (
	stunMagic    uint32 = 0x2112A442
	bindRequest         = 0x0001
	bindResponse        = 0x0101
	attrXorMap          = 0x0020
	attrMap             = 0x0001
)

// Query 向 STUN 服务器发一次 Binding 请求，返回这条 socket 看到的公网映射地址。
// conn 会短暂设置读超时，调用方应在会话空闲期使用（或用独立 socket）。
func Query(conn *net.UDPConn, server *net.UDPAddr, timeout time.Duration) (string, int, error) {
	return queryBinding(conn, server, timeout, 1)
}

func queryBinding(conn *net.UDPConn, server *net.UDPAddr, timeout time.Duration, attempts int) (string, int, error) {
	var tx [12]byte
	if _, err := rand.Read(tx[:]); err != nil {
		return "", 0, err
	}
	req := make([]byte, 20)
	binary.BigEndian.PutUint16(req[0:], bindRequest)
	binary.BigEndian.PutUint16(req[2:], 0)
	binary.BigEndian.PutUint32(req[4:], stunMagic)
	copy(req[8:], tx[:])
	deadline := time.Now().Add(timeout)
	buf := make([]byte, 512)
	defer conn.SetReadDeadline(time.Time{})
	for i := 0; i < attempts; i++ {
		if !time.Now().Before(deadline) {
			break
		}
		if _, err := conn.WriteToUDP(req, server); err != nil {
			return "", 0, err
		}
		until := deadline
		if i+1 < attempts {
			until = time.Now().Add(300 * time.Millisecond << i)
			if until.After(deadline) {
				until = deadline
			}
		}
		if err := conn.SetReadDeadline(until); err != nil {
			return "", 0, err
		}
		for {
			n, from, err := conn.ReadFromUDP(buf)
			if errors.Is(err, os.ErrDeadlineExceeded) {
				break
			}
			if err != nil {
				return "", 0, err
			}
			if from.Port != server.Port || !from.IP.Equal(server.IP) {
				continue
			}
			if ip, port, ok := parseBinding(buf[:n], tx); ok {
				return ip, port, nil
			}
		}
	}
	return "", 0, os.ErrDeadlineExceeded
}

// parseBinding 解析 Binding Response，取出 XOR-MAPPED-ADDRESS（兼容老式 MAPPED-ADDRESS）。
func parseBinding(b []byte, tx [12]byte) (string, int, bool) {
	if len(b) < 20 {
		return "", 0, false
	}
	if binary.BigEndian.Uint16(b[0:]) != bindResponse {
		return "", 0, false
	}
	if binary.BigEndian.Uint32(b[4:]) != stunMagic {
		return "", 0, false
	}
	for i := 8; i < 20; i++ {
		if b[i] != tx[i-8] {
			return "", 0, false
		}
	}
	total := int(binary.BigEndian.Uint16(b[2:]))
	pos := 20
	end := 20 + total
	if end > len(b) {
		end = len(b)
	}
	for pos+4 <= end {
		typ := binary.BigEndian.Uint16(b[pos:])
		alen := int(binary.BigEndian.Uint16(b[pos+2:]))
		val := pos + 4
		if val+alen > end {
			break
		}
		if typ == attrXorMap && alen >= 8 && b[val+1] == 0x01 {
			port := int(binary.BigEndian.Uint16(b[val+2:]) ^ uint16(stunMagic>>16))
			ip := make(net.IP, 4)
			for k := 0; k < 4; k++ {
				ip[k] = b[val+4+k] ^ byte(stunMagic>>(24-8*k))
			}
			return ip.String(), port, true
		}
		if typ == attrMap && alen >= 8 && b[val+1] == 0x01 {
			port := int(binary.BigEndian.Uint16(b[val+2:]))
			ip := net.IPv4(b[val+4], b[val+5], b[val+6], b[val+7])
			return ip.String(), port, true
		}
		pos = val + alen
		pos += (4 - alen%4) % 4
	}
	return "", 0, false
}

// BuildBindingResponse 供自建 STUN 服务器使用：把客户端地址回成 XOR-MAPPED-ADDRESS。
func BuildBindingResponse(req []byte, from *net.UDPAddr) []byte {
	if len(req) < 20 {
		return nil
	}
	b := make([]byte, 32)
	binary.BigEndian.PutUint16(b[0:], bindResponse)
	binary.BigEndian.PutUint16(b[2:], 12)
	binary.BigEndian.PutUint32(b[4:], stunMagic)
	copy(b[8:20], req[8:20])
	binary.BigEndian.PutUint16(b[20:], attrXorMap)
	binary.BigEndian.PutUint16(b[22:], 8)
	b[24] = 0
	b[25] = 0x01
	binary.BigEndian.PutUint16(b[26:], uint16(from.Port)^uint16(stunMagic>>16))
	ip4 := from.IP.To4()
	if ip4 == nil {
		return nil
	}
	for k := 0; k < 4; k++ {
		b[28+k] = ip4[k] ^ byte(stunMagic>>(24-8*k))
	}
	return b
}

// Peer 是 rendezvous 返回的对端信息。
type Peer struct {
	IP       string
	CtrlPort int
	Video    string // 已映射的 ip:port
	Audio    string
	SvcPort  int
}

func (p Peer) CtrlAddr() string { return fmt.Sprintf("%s:%d", p.IP, p.CtrlPort) }
