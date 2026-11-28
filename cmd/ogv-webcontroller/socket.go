package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"golang.org/x/net/websocket"
	"io"
	"opengv/internal/webinput"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const maxCommandBytes = 2048
const maxAccessUnit = 6 << 20

var errCommand = errors.New("浏览器消息格式错误")

// Require UTF-8 text for commands, and reject duplicate/case-mismatched fields.
var commandCodec = websocket.Codec{Unmarshal: func(p []byte, typ byte, v any) error {
	dst, ok := v.(*[]byte)
	if !ok || typ != websocket.TextFrame || !utf8.Valid(p) || len(p) > maxCommandBytes {
		return errCommand
	}
	*dst = p
	return nil
}}

func object(p []byte) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(p))
	t, e := d.Token()
	if e != nil || t != json.Delim('{') {
		return nil, errCommand
	}
	m := map[string]json.RawMessage{}
	for d.More() {
		t, e = d.Token()
		k, ok := t.(string)
		if e != nil || !ok || len(k) > 24 || len(m) > 12 {
			return nil, errCommand
		}
		if _, found := m[k]; found {
			return nil, errCommand
		}
		var v json.RawMessage
		if e = d.Decode(&v); e != nil || bytes.Equal(v, []byte("null")) {
			return nil, errCommand
		}
		m[k] = v
	}
	if t, e = d.Token(); e != nil || t != json.Delim('}') {
		return nil, errCommand
	}
	if _, e = d.Token(); e != io.EOF {
		return nil, errCommand
	}
	return m, nil
}
func only(m map[string]json.RawMessage, keys ...string) bool {
	if len(m) != len(keys) {
		return false
	}
	for _, k := range keys {
		if _, ok := m[k]; !ok {
			return false
		}
	}
	return true
}
func strVal(m map[string]json.RawMessage, k string) string {
	var s string
	if json.Unmarshal(m[k], &s) != nil {
		return ""
	}
	return s
}

type screenState struct {
	Type    string `json:"type"`
	State   string `json:"state"`
	Message string `json:"message,omitempty"`
	Peer    string `json:"peer,omitempty"`
	Width   int    `json:"width,omitempty"`
	Height  int    `json:"height,omitempty"`
	FPS     int    `json:"fps,omitempty"`
}
type socketWriter struct {
	mu sync.Mutex
	ws *websocket.Conn
}

func (w *socketWriter) send(v any) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if e := w.ws.SetWriteDeadline(time.Now().Add(2 * time.Second)); e != nil {
		return e
	}
	return websocket.Message.Send(w.ws, v)
}
func (w *socketWriter) state(s, msg string) error {
	return w.detail(screenState{State: s, Message: msg})
}
func (w *socketWriter) detail(s screenState) error {
	s.Type = "state"
	p, e := json.Marshal(s)
	if e != nil {
		return e
	}
	return w.send(string(p))
}

type command struct {
	kind    string
	raw     []byte
	enabled bool
}
type bucket struct {
	last   time.Time
	credit float64
}

func (q *bucket) allow(now time.Time) bool {
	const rate = 240.
	const burst = 96.
	if q.last.IsZero() {
		q.credit = burst
	} else {
		q.credit = min(burst, q.credit+now.Sub(q.last).Seconds()*rate)
	}
	q.last = now
	if q.credit < 1 {
		return false
	}
	q.credit--
	return true
}
func readCommands(ctx context.Context, ws *websocket.Conn, ready, first *atomic.Bool, out chan<- command) error {
	var limit bucket
	for {
		var p []byte
		if e := commandCodec.Receive(ws, &p); e != nil {
			return e
		}
		if !limit.allow(time.Now()) {
			return errors.New("输入太快，会话已结束")
		}
		m, e := object(p)
		if e != nil {
			return errCommand
		}
		q := command{kind: strVal(m, "type"), raw: p}
		switch q.kind {
		case "disconnect":
			if !only(m, "type") {
				return errCommand
			}
			return nil
		case "input-mode":
			if !only(m, "type", "enabled") || json.Unmarshal(m["enabled"], &q.enabled) != nil {
				return errCommand
			}
		case "input":
		case "keyframe":
			if !only(m, "type") {
				return errCommand
			}
		default:
			return errCommand
		}
		if !ready.Load() {
			continue
		}
		if q.kind != "keyframe" && !first.Load() {
			continue
		}
		select {
		case out <- q:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

type dialResult struct {
	s   nativeSession
	err error
}

func (b *bridge) handleSocket(ws *websocket.Conn) {
	ctx, stop := context.WithTimeout(b.ctx, 2*time.Hour)
	defer stop()
	interrupt := context.AfterFunc(ctx, func() { _ = ws.SetReadDeadline(time.Now()) })
	defer interrupt()
	ws.MaxPayloadBytes = maxCommandBytes
	_ = ws.SetReadDeadline(time.Now().Add(4 * time.Second))
	w := &socketWriter{ws: ws}
	var hello []byte
	if e := commandCodec.Receive(ws, &hello); e != nil {
		return
	}
	m, e := object(hello)
	if e != nil || !only(m, "type", "token", "host", "password") || strVal(m, "type") != "connect" || subtle.ConstantTimeCompare([]byte(strVal(m, "token")), []byte(b.token)) != 1 {
		_ = w.state("error", "启动链接无效，请从网关重新打开")
		return
	}
	raw, pass := strVal(m, "host"), strVal(m, "password")
	if len(pass) == 0 || len(pass) > 63 || pass == "-" || strings.IndexByte(pass, 0) >= 0 {
		_ = w.state("error", "请输入本轮协助码")
		return
	}
	ap, e := targetAddress(raw)
	if e != nil || !reachable(ap.Addr(), b.cfg.prefixes) || (b.cfg.target != "" && ap.String() != b.cfg.target) {
		_ = w.state("error", "被控端地址不在本轮许可的局域网范围")
		return
	}
	target := ap.String()
	if e = b.acquire(); e != nil {
		_ = w.state("error", e.Error())
		return
	}
	defer b.release()
	if ctx.Err() != nil {
		return
	}
	_ = ws.SetReadDeadline(time.Time{})
	if e = w.state("connecting", "正在连接被控端"); e != nil {
		return
	}
	var ready, first atomic.Bool
	commands := make(chan command, 8)
	reader := make(chan struct{})
	var readErr error
	go func() { defer close(reader); readErr = readCommands(ctx, ws, &ready, &first, commands) }()
	defer func() { stop(); _ = ws.SetReadDeadline(time.Now()); <-reader }()
	dres := make(chan dialResult, 1)
	go func(password string) {
		s, e := b.dial(ctx, target, password, func() {
			if w.state("waiting", "请等待被控端核对并同意本次控制") != nil {
				stop()
			}
		})
		dres <- dialResult{s, e}
	}(pass)
	pass = ""
	clear(hello)
	clear(m)
	var dr dialResult
	select {
	case dr = <-dres:
	case <-reader:
		stop()
		dr = <-dres
		if dr.s != nil {
			dr.s.Close()
		}
		return
	case <-ctx.Done():
		dr = <-dres
		if dr.s != nil {
			dr.s.Close()
		}
		return
	}
	if dr.err != nil {
		if ctx.Err() == nil {
			_ = w.state("error", dr.err.Error())
		}
		return
	}
	s := dr.s
	if s == nil {
		_ = w.state("error", "宿主尚未就绪")
		return
	}
	select {
	case <-reader:
		s.Close()
		return
	default:
	}
	if ctx.Err() != nil {
		s.Close()
		return
	}
	info := s.Info()
	if w.detail(screenState{State: "connected", Message: "对方已同意，等待首帧", Peer: info.Peer, Width: info.Width, Height: info.Height, FPS: info.FPS}) != nil {
		s.Close()
		return
	}
	ready.Store(true)
	var keys webinput.Tracker
	var armed bool
	var lastKeyframe time.Time
	pump := make(chan struct{})
	go func() {
		defer close(pump)
		_ = s.Pump(ctx, func(key bool, au []byte) error {
			if len(au) == 0 || len(au) > maxAccessUnit {
				return errors.New("无效视频帧")
			}
			if !key && !first.Load() {
				return nil
			}
			frame := make([]byte, 1+len(au))
			if key {
				frame[0] = 1
			}
			copy(frame[1:], au)
			if e := w.send(frame); e != nil {
				return e
			}
			if key {
				first.Store(true)
			}
			return nil
		})
	}()
	defer func() { ready.Store(false); _ = keys.Reset(s.Input); s.Close(); stop(); <-pump }()
	for {
		select {
		case <-ctx.Done():
			return
		case <-reader:
			if readErr == nil {
				_ = w.state("closed", "已结束本次协助")
			} else if errors.Is(readErr, errCommand) {
				_ = w.state("error", errCommand.Error())
			}
			return
		case <-pump:
			_ = w.state("closed", "被控端已结束或网络已断开")
			return
		case q := <-commands:
			switch q.kind {
			case "input-mode":
				if !q.enabled {
					armed = false
					if e = keys.Reset(s.Input); e != nil {
						return
					}
				} else if first.Load() {
					armed = true
				}
			case "keyframe":
				if time.Since(lastKeyframe) >= 600*time.Millisecond {
					lastKeyframe = time.Now()
					if e = s.RequestKeyframe(); e != nil {
						return
					}
				}
			case "input":
				if !armed || !first.Load() {
					continue
				}
				var msg webinput.Message
				if json.Unmarshal(q.raw, &msg) != nil || keys.Apply(msg, s.Input) != nil {
					_ = w.state("error", "键鼠事件无效或连接已断开")
					return
				}
			}
		}
	}
}
