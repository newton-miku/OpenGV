package svc

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Client 是服务通道的客户端（对齐 ogvx 的命令行能力）。
type Client struct {
	conn io.ReadWriteCloser
	mu   sync.Mutex
}

// NewClient 把一条已经授权的字节流包装成客户端：不发送密码握手帧，
// 直接把 rw 当作 svc 连接使用（例如寄生在已认证的桌面会话控制通道上）。
func NewClient(rw io.ReadWriteCloser) (*Client, error) {
	if rw == nil {
		return nil, fmt.Errorf("svc: nil connection")
	}
	return &Client{conn: rw}, nil
}

// Dial 建立连接并完成鉴权。
func Dial(addr, password string) (*Client, error) {
	c, err := net.DialTimeout("tcp", addr, 8*time.Second)
	if err != nil {
		return nil, err
	}
	cl, err := NewClient(c)
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	if err := WriteFrame(c, TypeAuth, 0, []byte(password)); err != nil {
		c.Close()
		return nil, err
	}
	h, p, err := ReadFrame(c)
	if err != nil {
		c.Close()
		return nil, err
	}
	switch h.Type {
	case TypeAuthOK:
		return cl, nil
	case TypeAuthBad:
		c.Close()
		return nil, fmt.Errorf("svc: authentication rejected")
	case TypeError:
		code, msg := ParseError(p)
		c.Close()
		return nil, fmt.Errorf("svc: error %d: %s", code, msg)
	}
	c.Close()
	return nil, fmt.Errorf("svc: unexpected reply %d", h.Type)
}

func (c *Client) Close() error { return c.conn.Close() }

func (c *Client) write(typ, chanID uint32, p []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return WriteFrame(c.conn, typ, chanID, p)
}

// List 列出远端目录。
func (c *Client) List(path string) ([]Entry, error) {
	if err := c.write(TypeListReq, 0, []byte(path)); err != nil {
		return nil, err
	}
	for {
		h, p, err := ReadFrame(c.conn)
		if err != nil {
			return nil, err
		}
		switch h.Type {
		case TypeListResp:
			return DecodeEntries(p)
		case TypeError:
			code, msg := ParseError(p)
			return nil, fmt.Errorf("svc: error %d: %s", code, msg)
		}
	}
}

// Get 下载远端文件到本地路径（local 为空则用远端 basename）。
// encodeReq2 组装 u32 nameLen + name + u64 offset。
func encodeReq2(name string, offset int64) []byte {
	b := make([]byte, 4+len(name)+8)
	binary.LittleEndian.PutUint32(b, uint32(len(name)))
	copy(b[4:], name)
	binary.LittleEndian.PutUint64(b[4+len(name):], uint64(offset))
	return b
}

// Stat 查询远端文件；不存在时 exists=false。
func (c *Client) Stat(remote string) (size int64, exists bool, err error) {
	if err := c.write(TypeStatReq, 0, []byte(remote)); err != nil {
		return 0, false, err
	}
	for {
		h, p, err := ReadFrame(c.conn)
		if err != nil {
			return 0, false, err
		}
		switch h.Type {
		case TypeStatResp:
			if len(p) < 9 || p[0] == 0 {
				return 0, false, nil
			}
			return int64(binary.LittleEndian.Uint64(p[1:])), true, nil
		case TypeError:
			code, msg := ParseError(p)
			return 0, false, fmt.Errorf("svc: error %d: %s", code, msg)
		}
	}
}

// simple 发送一个请求并等待 TypeSimpleResp。
func (c *Client) simple(typ uint32, payload []byte) error {
	if err := c.write(typ, 0, payload); err != nil {
		return err
	}
	for {
		h, p, err := ReadFrame(c.conn)
		if err != nil {
			return err
		}
		switch h.Type {
		case TypeSimpleResp:
			if len(p) >= 1 && p[0] != 0 {
				return nil
			}
			if len(p) > 1 {
				return fmt.Errorf("svc: %s", string(p[1:]))
			}
			return fmt.Errorf("svc: operation failed")
		case TypeError:
			code, msg := ParseError(p)
			return fmt.Errorf("svc: error %d: %s", code, msg)
		}
	}
}

// Mkdir 在远端创建目录（含多级）。
func (c *Client) Mkdir(remote string) error { return c.simple(TypeMkdirReq, []byte(remote)) }

// Delete 删除远端文件或目录（目录递归）。
func (c *Client) Delete(remote string) error { return c.simple(TypeDelReq, []byte(remote)) }

// Rename 重命名/移动远端条目。
func (c *Client) Rename(from, to string) error {
	b := make([]byte, 4+len(from)+4+len(to))
	binary.LittleEndian.PutUint32(b, uint32(len(from)))
	copy(b[4:], from)
	binary.LittleEndian.PutUint32(b[4+len(from):], uint32(len(to)))
	copy(b[4+len(from)+4:], to)
	return c.simple(TypeRenameReq, b)
}

// Get 下载远端文件；本地已有部分时从断点续传。
func (c *Client) Get(remote, local string) (int64, error) {
	if local == "" {
		local = filepath.Base(remote)
	}
	rsize, exists, err := c.Stat(remote)
	if err != nil {
		return 0, err
	}
	var offset int64
	if st, serr := os.Stat(local); serr == nil {
		offset = st.Size()
		if exists && offset >= rsize {
			return 0, nil
		}
	}
	if err := c.write(TypeGetReq2, 1, encodeReq2(remote, offset)); err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Dir(local), 0o755); err != nil {
		return 0, err
	}
	flags := os.O_WRONLY | os.O_CREATE
	if offset > 0 {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(local, flags, 0o644)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	var total int64
	for {
		h, p, err := ReadFrame(c.conn)
		if err != nil {
			return total, err
		}
		switch h.Type {
		case TypeData:
			n, err := f.Write(p)
			if err != nil {
				return total, err
			}
			total += int64(n)
		case TypeEnd:
			return total, nil
		case TypeError:
			code, msg := ParseError(p)
			return total, fmt.Errorf("svc: error %d: %s", code, msg)
		}
	}
}

// Put 上传本地文件到远端路径；远端已有前缀时从断点续传。
func (c *Client) Put(local, remote string) (int64, error) {
	f, err := os.Open(local)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	var offset int64
	if rsize, exists, serr := c.Stat(remote); serr == nil && exists {
		if rsize >= st.Size() {
			return 0, nil
		}
		offset = rsize
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return 0, err
		}
	}
	if err := c.write(TypePutReq2, 2, encodeReq2(remote, offset)); err != nil {
		return 0, err
	}
	buf := make([]byte, 64*1024)
	var total int64
	for {
		n, err := f.Read(buf)
		if n > 0 {
			if werr := c.write(TypeData, 2, buf[:n]); werr != nil {
				return total, werr
			}
			total += int64(n)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return total, err
		}
	}
	if err := c.write(TypeEnd, 2, nil); err != nil {
		return total, err
	}
	for {
		h, p, err := ReadFrame(c.conn)
		if err != nil {
			return total, err
		}
		if h.Type == TypeEnd {
			return total, nil
		}
		if h.Type == TypeError {
			code, msg := ParseError(p)
			return total, fmt.Errorf("svc: error %d: %s", code, msg)
		}
	}
}

// Tunnel 在本地监听 localAddr，把连接转发到远端可访问的 target（host:port）。
// 每个入站连接使用一条独立的服务通道连接。
func Tunnel(addr, password, localAddr, target string) error {
	ln, err := net.Listen("tcp", localAddr)
	if err != nil {
		return err
	}
	fmt.Printf("tunnel listening %s -> %s via %s\n", localAddr, target, addr)
	chanID := uint32(3)
	for {
		lc, err := ln.Accept()
		if err != nil {
			return err
		}
		chanID++
		go func(lc net.Conn, ch uint32) {
			defer lc.Close()
			rc, err := Dial(addr, password)
			if err != nil {
				fmt.Printf("tunnel dial failed: %v\n", err)
				return
			}
			defer rc.Close()
			if err := rc.write(TypeTunnelOpen, ch, []byte(target)); err != nil {
				return
			}
			done := make(chan struct{}, 2)
			go func() {
				buf := make([]byte, 64*1024)
				for {
					n, err := lc.Read(buf)
					if n > 0 {
						if rc.write(TypeData, ch, buf[:n]) != nil {
							break
						}
					}
					if err != nil {
						break
					}
				}
				rc.write(TypeEnd, ch, nil)
				done <- struct{}{}
			}()
			go func() {
				for {
					h, p, err := ReadFrame(rc.conn)
					if err != nil {
						break
					}
					if h.Type == TypeData {
						if _, err := lc.Write(p); err != nil {
							break
						}
					} else if h.Type == TypeEnd || h.Type == TypeError {
						break
					}
				}
				lc.Close()
				done <- struct{}{}
			}()
			<-done
		}(lc, chanID)
	}
}
