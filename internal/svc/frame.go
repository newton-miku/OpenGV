// Package svc 实现 OpenGV 服务通道（文件传输 + 端口映射），帧格式与 ogv_channel.h 一致。
package svc

import (
	"encoding/binary"
	"fmt"
	"io"
)

const (
	Magic       = 0x5347564F // 'OGVS'
	DefaultPort = 47003
	MaxPayload  = 1 << 20
	HdrSize     = 16
	EntrySize   = 276
)

const (
	TypeAuth       = 1
	TypeAuthOK     = 2
	TypeAuthBad    = 3
	TypeListReq    = 10
	TypeListResp   = 11
	TypeGetReq     = 12
	TypePutReq     = 13
	TypeGetReq2    = 15 // u32 nameLen + name + u64 offset（断点续传下载）
	TypePutReq2    = 16 // u32 nameLen + name + u64 offset（断点续传上传）
	TypeStatReq    = 17 // name
	TypeStatResp   = 18 // u8 exists + u64 size + u64 mtime
	TypeMkdirReq   = 22 // 裸 UTF-8 远端路径
	TypeDelReq     = 23 // 裸 UTF-8 远端路径（文件或目录）
	TypeRenameReq  = 24 // u32 fromLen + from + u32 toLen + to
	TypeSimpleResp = 25 // u8 ok + UTF-8 说明
	TypeData       = 20
	TypeEnd        = 21
	TypeTunnelOpen = 30
	TypeError      = 40
)

const (
	ErrOK       = 0
	ErrDenied   = 1
	ErrNotFound = 2
	ErrIO       = 3
	ErrBadReq   = 4
	ErrConnect  = 5
)

// Hdr 16 字节帧头。
type Hdr struct {
	Magic, Type, Chan, Len uint32
}

// Entry 276 字节目录项。
type Entry struct {
	IsDir bool
	Size  uint64
	Mtime uint64
	Name  string
}

func ReadFrame(r io.Reader) (Hdr, []byte, error) { return readFrame(r, false) }

// ReadFrameAfterMagic 用于首 4 字节 magic 已被上层读取（控制端口多路复用）的连接。
func ReadFrameAfterMagic(r io.Reader) (Hdr, []byte, error) { return readFrame(r, true) }

func readFrame(r io.Reader, magicRead bool) (Hdr, []byte, error) {
	var b [HdrSize]byte
	off := 0
	if magicRead {
		off = 4
		binary.LittleEndian.PutUint32(b[0:], Magic)
	}
	if _, err := io.ReadFull(r, b[off:]); err != nil {
		return Hdr{}, nil, err
	}
	h := Hdr{
		Magic: binary.LittleEndian.Uint32(b[0:]),
		Type:  binary.LittleEndian.Uint32(b[4:]),
		Chan:  binary.LittleEndian.Uint32(b[8:]),
		Len:   binary.LittleEndian.Uint32(b[12:]),
	}
	if h.Magic != Magic {
		return h, nil, fmt.Errorf("svc: bad magic 0x%08x", h.Magic)
	}
	if h.Len > MaxPayload {
		return h, nil, fmt.Errorf("svc: payload too large: %d", h.Len)
	}
	var p []byte
	if h.Len > 0 {
		p = make([]byte, h.Len)
		if _, err := io.ReadFull(r, p); err != nil {
			return h, nil, err
		}
	}
	return h, p, nil
}

func WriteFrame(w io.Writer, typ, chanID uint32, payload []byte) error {
	var b [HdrSize]byte
	binary.LittleEndian.PutUint32(b[0:], Magic)
	binary.LittleEndian.PutUint32(b[4:], typ)
	binary.LittleEndian.PutUint32(b[8:], chanID)
	binary.LittleEndian.PutUint32(b[12:], uint32(len(payload)))
	if _, err := w.Write(b[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := w.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

func EncodeEntries(list []Entry) []byte {
	b := make([]byte, 4+len(list)*EntrySize)
	binary.LittleEndian.PutUint32(b[0:], uint32(len(list)))
	for i, e := range list {
		o := 4 + i*EntrySize
		if e.IsDir {
			binary.LittleEndian.PutUint32(b[o:], 1)
		}
		binary.LittleEndian.PutUint64(b[o+4:], e.Size)
		binary.LittleEndian.PutUint64(b[o+12:], e.Mtime)
		copy(b[o+20:o+20+255], e.Name)
	}
	return b
}

func DecodeEntries(b []byte) ([]Entry, error) {
	if len(b) < 4 {
		return nil, fmt.Errorf("svc: short list response")
	}
	n := int(binary.LittleEndian.Uint32(b[0:]))
	if n < 0 || 4+n*EntrySize > len(b) {
		return nil, fmt.Errorf("svc: bad entry count %d", n)
	}
	out := make([]Entry, 0, n)
	for i := 0; i < n; i++ {
		o := 4 + i*EntrySize
		name := b[o+20 : o+EntrySize]
		end := 0
		for end < len(name) && name[end] != 0 {
			end++
		}
		out = append(out, Entry{
			IsDir: binary.LittleEndian.Uint32(b[o:]) != 0,
			Size:  binary.LittleEndian.Uint64(b[o+4:]),
			Mtime: binary.LittleEndian.Uint64(b[o+12:]),
			Name:  string(name[:end]),
		})
	}
	return out, nil
}

func ErrorPayload(code int32, msg string) []byte {
	b := make([]byte, 4+len(msg))
	binary.LittleEndian.PutUint32(b[0:], uint32(code))
	copy(b[4:], msg)
	return b
}

func ParseError(b []byte) (int32, string) {
	if len(b) < 4 {
		return ErrBadReq, ""
	}
	return int32(binary.LittleEndian.Uint32(b[0:])), string(b[4:])
}
