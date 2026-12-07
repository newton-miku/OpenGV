package svc

import (
	"crypto/subtle"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"opengv/internal/logx"
)

// splitPair 解析 u32 fromLen + from + u32 toLen + to。
func splitPair(p []byte) (string, string, bool) {
	if len(p) < 4 {
		return "", "", false
	}
	n := int(binary.LittleEndian.Uint32(p))
	if n <= 0 || 4+n+4 > len(p) {
		return "", "", false
	}
	from := string(p[4 : 4+n])
	rest := p[4+n:]
	m := int(binary.LittleEndian.Uint32(rest))
	if m <= 0 || 4+m > len(rest) {
		return "", "", false
	}
	return from, string(rest[4 : 4+m]), true
}

// simpleResp 回一个 TypeSimpleResp（u8 ok + 说明）。
func (s *Server) simpleResp(send func(uint32, uint32, []byte) error, ch uint32, ok bool, msg string) {
	b := make([]byte, 1+len(msg))
	if ok {
		b[0] = 1
	}
	copy(b[1:], msg)
	_ = send(TypeSimpleResp, ch, b)
}

// Server 是服务通道的服务端：文件浏览/下载/上传 + TCP 端口映射。
type Server struct {
	Addr     string
	Password string
	Log      *logx.Logger
	// Allow optionally checks whether new auxiliary sessions are enabled.
	Allow func() bool
	// Trusted 表示调用方已完成鉴权（例如寄生在已认证的桌面会话控制通道上）：
	// 服务端跳过准入握手，不校验密码，首帧即请求。
	Trusted bool
}

func (s *Server) admissionOpen() bool {
	if s.Trusted {
		return true
	}
	return s.Password != "" && (s.Allow == nil || s.Allow())
}

// ListenAndServe 阻塞运行，直到 ln 被关闭。
func (s *Server) ListenAndServe() error {
	ln, err := net.Listen("tcp", s.Addr)
	if err != nil {
		return err
	}
	s.Log.Printf("Service channel listening on %s (file transfer + port mapping)", s.Addr)
	for {
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		go s.handle(c)
	}
}

// ServeConn 在调用方已 accept 的连接上跑一次服务会话（独立监听端口时使用）。
func (s *Server) ServeConn(c net.Conn) { s.serve(c, false) }

// ServeConnAfterMagic 与 ServeConn 相同，但首帧的 4 字节 magic 已被调用方读取，
// 用于把服务通道复用到控制端口（TCP 47000）上。
func (s *Server) ServeConnAfterMagic(c net.Conn) { s.serve(c, true) }

func (s *Server) handle(c net.Conn) { s.serve(c, false) }

func (s *Server) serve(c net.Conn, magicConsumed bool) {
	defer c.Close()
	var wmu sync.Mutex
	send := func(typ, chanID uint32, p []byte) error {
		wmu.Lock()
		defer wmu.Unlock()
		return WriteFrame(c, typ, chanID, p)
	}
	fail := func(code int32, msg string) {
		_ = send(TypeError, 0, ErrorPayload(code, msg))
	}

	readFirst := ReadFrame
	if magicConsumed {
		readFirst = ReadFrameAfterMagic
	}
	if s.Trusted {
		// 上层控制通道已完成鉴权：没有准入握手，首帧就是请求。
		s.requests(c, send, fail, readFirst)
		return
	}
	if !s.admissionOpen() || c.SetDeadline(time.Now().Add(10*time.Second)) != nil {
		return
	}
	h, p, err := readFirst(c)
	if err != nil || h.Type != TypeAuth {
		fail(ErrBadReq, "expected auth")
		return
	}
	if !s.admissionOpen() || subtle.ConstantTimeCompare(p, []byte(s.Password)) != 1 {
		_ = send(TypeAuthBad, 0, nil)
		s.Log.Printf("Svc auth failed from %s", c.RemoteAddr())
		return
	}
	if err := send(TypeAuthOK, 0, nil); err != nil || c.SetDeadline(time.Time{}) != nil {
		return
	}
	s.Log.Printf("Svc client authenticated: %s", c.RemoteAddr())
	s.requests(c, send, fail, ReadFrame)
}

// requests 处理已鉴权连接上的服务请求。first 用于读首帧：控制端口复用场景下
// 首个 4 字节 magic 已被上层读取。
func (s *Server) requests(c net.Conn, send func(uint32, uint32, []byte) error, fail func(int32, string), first func(io.Reader) (Hdr, []byte, error)) {
	read := first
	for {
		h, p, err := read(c)
		if err != nil {
			return
		}
		read = ReadFrame
		switch h.Type {
		case TypeListReq:
			dir, err := ResolvePath(string(p))
			if err != nil {
				fail(ErrBadReq, err.Error())
				continue
			}
			entries, err := listDir(dir)
			if err != nil {
				fail(ErrNotFound, err.Error())
				continue
			}
			if err := send(TypeListResp, h.Chan, EncodeEntries(entries)); err != nil {
				return
			}
			s.Log.Printf("Svc list %s -> %d entries", string(p), len(entries))

		case TypeGetReq:
			name, err := ResolvePath(string(p))
			if err != nil {
				fail(ErrBadReq, err.Error())
				continue
			}
			if err := s.get(c, send, h.Chan, name, 0); err != nil {
				fail(ErrIO, err.Error())
			}

		case TypePutReq:
			name, err := ResolvePath(string(p))
			if err != nil {
				fail(ErrBadReq, err.Error())
				continue
			}
			n, err := s.put(c, send, h.Chan, name, 0)
			if err != nil {
				fail(ErrIO, err.Error())
				continue
			}
			s.Log.Printf("Svc put %s <- %d bytes", string(p), n)

		case TypeGetReq2:
			raw, off, ok := splitReq2(p)
			if !ok {
				fail(ErrBadReq, "bad get2 payload")
				continue
			}
			name, err := ResolvePath(raw)
			if err != nil {
				fail(ErrBadReq, err.Error())
				continue
			}
			if err := s.get(c, send, h.Chan, name, off); err != nil {
				fail(ErrIO, err.Error())
			}

		case TypePutReq2:
			raw, off, ok := splitReq2(p)
			if !ok {
				fail(ErrBadReq, "bad put2 payload")
				continue
			}
			name, err := ResolvePath(raw)
			if err != nil {
				fail(ErrBadReq, err.Error())
				continue
			}
			n, err := s.put(c, send, h.Chan, name, off)
			if err != nil {
				fail(ErrIO, err.Error())
				continue
			}
			s.Log.Printf("Svc put %s <- %d bytes (resume at %d)", name, n, off)

		case TypeMkdirReq:
			if strings.TrimSpace(string(p)) == "" {
				fail(ErrBadReq, "empty path")
				continue
			}
			name, err := ResolvePath(string(p))
			if err != nil {
				fail(ErrBadReq, err.Error())
				continue
			}
			if err := os.MkdirAll(name, 0o755); err != nil {
				s.simpleResp(send, h.Chan, false, err.Error())
				continue
			}
			s.Log.Printf("Svc mkdir %s", name)
			s.simpleResp(send, h.Chan, true, "mkdir "+name)

		case TypeDelReq:
			if strings.TrimSpace(string(p)) == "" {
				fail(ErrBadReq, "bad path")
				continue
			}
			name, err := ResolvePath(string(p))
			if err != nil {
				fail(ErrBadReq, err.Error())
				continue
			}
			if len(filepath.VolumeName(name)) >= len(name) {
				fail(ErrBadReq, "bad path")
				continue
			}
			if err := os.RemoveAll(name); err != nil {
				s.simpleResp(send, h.Chan, false, err.Error())
				continue
			}
			s.Log.Printf("Svc delete %s", name)
			s.simpleResp(send, h.Chan, true, "deleted "+name)

		case TypeRenameReq:
			rawFrom, rawTo, ok := splitPair(p)
			if !ok {
				fail(ErrBadReq, "bad rename payload")
				continue
			}
			from, err := ResolvePath(rawFrom)
			if err != nil {
				fail(ErrBadReq, err.Error())
				continue
			}
			to, err := ResolvePath(rawTo)
			if err != nil {
				fail(ErrBadReq, err.Error())
				continue
			}
			if err := os.Rename(from, to); err != nil {
				s.simpleResp(send, h.Chan, false, err.Error())
				continue
			}
			s.Log.Printf("Svc rename %s -> %s", from, to)
			s.simpleResp(send, h.Chan, true, "renamed")

		case TypeStatReq:
			resp := make([]byte, 17)
			name, rerr := ResolvePath(string(p))
			if rerr != nil {
				fail(ErrBadReq, rerr.Error())
				continue
			}
			if st, err := os.Stat(name); err == nil {
				resp[0] = 1
				binary.LittleEndian.PutUint64(resp[1:], uint64(st.Size()))
				binary.LittleEndian.PutUint64(resp[9:], uint64(st.ModTime().Unix()))
			}
			if err := send(TypeStatResp, h.Chan, resp); err != nil {
				return
			}

		case TypeTunnelOpen:
			s.tunnel(c, send, h.Chan, string(p))
			return

		case TypeData, TypeEnd:
			// 其他操作残留的分片，忽略

		default:
			fail(ErrBadReq, fmt.Sprintf("unknown type %d", h.Type))
		}
	}
}

func listDir(path string) ([]Entry, error) {
	des, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(des))
	for _, de := range des {
		info, err := de.Info()
		if err != nil {
			continue
		}
		out = append(out, Entry{
			IsDir: de.IsDir(),
			Size:  uint64(info.Size()),
			Mtime: uint64(info.ModTime().UnixNano()/100 + 116444736000000000),
			Name:  de.Name(),
		})
	}
	return out, nil
}

// splitReq2 解析 u32 nameLen + name + u64 offset。
func splitReq2(p []byte) (string, int64, bool) {
	if len(p) < 12 {
		return "", 0, false
	}
	n := int(binary.LittleEndian.Uint32(p))
	if n <= 0 || 4+n+8 > len(p) {
		return "", 0, false
	}
	name := string(p[4 : 4+n])
	off := int64(binary.LittleEndian.Uint64(p[4+n:]))
	return name, off, true
}

func (s *Server) get(c net.Conn, send func(uint32, uint32, []byte) error, chanID uint32, path string, offset int64) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return err
		}
	}
	buf := make([]byte, 64*1024)
	var total int
	for {
		n, err := f.Read(buf)
		if n > 0 {
			if err := send(TypeData, chanID, buf[:n]); err != nil {
				return err
			}
			total += n
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if err := send(TypeEnd, chanID, nil); err != nil {
		return err
	}
	s.Log.Printf("Svc get %s -> %d bytes (from %d)", path, total, offset)
	return nil
}

func (s *Server) put(c net.Conn, send func(uint32, uint32, []byte) error, chanID uint32, path string, offset int64) (int, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return 0, err
	}
	flags := os.O_WRONLY | os.O_CREATE
	if offset <= 0 {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(path, flags, 0o644)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return 0, err
		}
	}
	var total int
	for {
		h, p, err := ReadFrame(c)
		if err != nil {
			return total, err
		}
		switch h.Type {
		case TypeData:
			if _, err := f.Write(p); err != nil {
				return total, err
			}
			total += len(p)
		case TypeEnd:
			return total, send(TypeEnd, chanID, nil)
		case TypeError:
			code, msg := ParseError(p)
			return total, fmt.Errorf("client error %d: %s", code, msg)
		}
	}
}

func (s *Server) tunnel(c net.Conn, send func(uint32, uint32, []byte) error, chanID uint32, target string) {
	if !strings.Contains(target, ":") {
		_ = send(TypeError, chanID, ErrorPayload(ErrBadReq, "target must be host:port"))
		return
	}
	rc, err := net.DialTimeout("tcp", target, 8*time.Second)
	if err != nil {
		_ = send(TypeError, chanID, ErrorPayload(ErrConnect, err.Error()))
		return
	}
	defer rc.Close()
	s.Log.Printf("Svc tunnel %s established (chan %d)", target, chanID)

	done := make(chan struct{}, 2)
	// 远端 -> 客户端
	go func() {
		buf := make([]byte, 64*1024)
		for {
			n, err := rc.Read(buf)
			if n > 0 {
				if send(TypeData, chanID, buf[:n]) != nil {
					break
				}
			}
			if err != nil {
				break
			}
		}
		_ = send(TypeEnd, chanID, nil)
		done <- struct{}{}
	}()
	// 客户端 -> 远端
	go func() {
		for {
			h, p, err := ReadFrame(c)
			if err != nil {
				break
			}
			if h.Type == TypeData {
				if _, err := rc.Write(p); err != nil {
					break
				}
			} else if h.Type == TypeEnd {
				break
			}
		}
		rc.Close()
		done <- struct{}{}
	}()
	<-done
}
