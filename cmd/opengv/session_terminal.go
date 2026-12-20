package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"charm.land/cvt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"opengv/internal/desktopui"
	"opengv/internal/proto"
)

type terminalMode uint8

const (
	terminalWaiting terminalMode = iota
	terminalDisabled
	terminalLegacy
	terminalMux
)

func negotiateTerminal(allowed, public, mux bool) terminalMode {
	switch {
	case !allowed:
		return terminalDisabled
	case public && mux:
		return terminalMux
	case !public:
		return terminalLegacy
	default:
		return terminalDisabled // no public fallback around the additional consent
	}
}

// One workspace belongs to one admitted transport. Manager and console
// windows are disposable views, not the owners of the remote shells.
type terminalWorkspace struct {
	mu             sync.Mutex
	mode           terminalMode
	name, notice   string
	closed, denied bool
	approved       bool
	managerOpening bool
	resizePending  bool
	next           uint32
	legacyID       uint32
	order          []uint32
	tabs           map[uint32]*terminalTab
	manager        *mygo.Window
	send           func(uint32, []byte) error
	out            chan terminalWrite
	done           chan struct{}
	workerDone     chan struct{}
}
type terminalWrite struct {
	id, typ uint32
	op      byte
	body    []byte
}
type terminalTab struct {
	id                             uint32
	name                           string
	created                        time.Time
	started, ending, ended, queued bool
	opening                        bool
	status                         string
	stopReason                     string
	window                         *mygo.Window
	legacy                         *terminalState
	legacyCR                       bool
	vt                             *cvt.Emulator
	lines                          []string
	partial                        string
	col, row                       int
	visible, dirty                 bool
	desired, resizing              []byte
}

const (
	terminalHistoryLimit = 16
	terminalEndedStatus  = "会话已结束"
	terminalDeniedStatus = "被控端未允许终端远控"
)

func newTerminalWorkspace(send func(uint32, []byte) error) *terminalWorkspace {
	t := &terminalWorkspace{send: send, tabs: make(map[uint32]*terminalTab), out: make(chan terminalWrite, 128), done: make(chan struct{}), workerDone: make(chan struct{})}
	go t.writeLoop()
	return t
}

func (t *terminalWorkspace) writeLoop() {
	defer close(t.workerDone)
	for {
		var w terminalWrite
		select {
		case <-t.done:
			return
		case w = <-t.out:
		}
		t.mu.Lock()
		if t.closed || t.mode < terminalLegacy {
			t.mu.Unlock()
			return
		}
		if t.resizePending {
			t.resizePending = false
			for _, tab := range t.tabs {
				t.flushSize(tab)
			}
		}
		v := t.tabs[w.id]
		if v == nil || v.ended || v.ending && w.op != proto.TerminalEnd {
			// End overtakes unsent input, including Enter. A create still
			// sitting in this FIFO never reached the peer; no prompt or
			// matching exit can follow it.
			if v != nil && !v.ended && w.op == proto.TerminalCreate {
				t.exited(v, terminalEndedStatus)
			}
			t.mu.Unlock()
			continue
		}
		if w.typ == proto.CtrlTerminalOpen {
			t.legacyID = v.id
		}
		t.mu.Unlock()

		// Neither the UI nor the reader may wait on transport I/O. The
		// peer can even answer synchronously before this call returns.
		if err := t.send(w.typ, w.body); err != nil {
			t.mu.Lock()
			if !t.closed && t.mode != terminalDisabled {
				t.disable("终端发送失败，请重新连接")
			}
			t.mu.Unlock()
			return
		}
		if w.typ == proto.CtrlTerminalClose {
			// Legacy has no close ACK and no session ID. Keep its slot
			// until the close has actually been written, even if the window
			// has gone away. Only now can it be removed or reopened.
			t.mu.Lock()
			if !v.ended {
				t.exited(v, terminalEndedStatus)
			}
			t.mu.Unlock()
		}
	}
}

// Called with mu held after revoking enqueue. Don't wait for an in-flight
// transport write on the UI thread or retain queued input after disconnect.
func (t *terminalWorkspace) stopWriter() {
	select {
	case <-t.done:
		return
	default:
		close(t.done)
	}
	for {
		select {
		case <-t.out:
		default:
			return
		}
	}
}

// Keep enough room to end every shell, even during a large paste.
func (t *terminalWorkspace) enqueue(tab *terminalTab, op byte, data []byte) bool {
	if t.closed || t.mode < terminalLegacy || tab == nil || tab.ended || tab.ending {
		return false
	}
	if op != proto.TerminalEnd && len(t.out) >= cap(t.out)-proto.MaxTerminals {
		return false
	}
	w := terminalWrite{id: tab.id, typ: proto.CtrlTerminalMux, op: op}
	if tab.legacy == nil {
		w.body = proto.TerminalPacket{ID: tab.id, Op: op, Data: data}.Marshal()
	} else {
		switch op {
		case proto.TerminalCreate:
			w.typ, w.body = proto.CtrlTerminalOpen, make([]byte, 8)
			binary.LittleEndian.PutUint32(w.body, toolTerminalCols)
			binary.LittleEndian.PutUint32(w.body[4:], toolTerminalRows)
		case proto.TerminalWrite:
			w.typ, w.body = proto.CtrlTerminalInput, data
		case proto.TerminalEnd:
			w.typ = proto.CtrlTerminalClose
		default:
			return false
		}
	}
	select {
	case t.out <- w:
		return true
	default:
		return false
	}
}

func (t *terminalWorkspace) setLink(name string, mode terminalMode, status string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.mode == terminalDisabled || t.mode != terminalWaiting && mode == terminalWaiting {
		return
	}
	if t.name == name && t.mode == mode && status == "" {
		return
	}
	t.name = name
	// One admitted connection cannot change wire protocols. In
	// particular, a later capability report must not downgrade to LAN.
	if mode == terminalDisabled || t.mode != terminalWaiting && t.mode != mode {
		if status == "" {
			status = "此连接不支持终端远控，请确认两端版本和权限"
		}
		t.disable(status)
		return
	}
	if t.mode != mode || status != "" {
		t.mode, t.notice = mode, status
	}
	t.refresh()
}

func (t *terminalWorkspace) disable(reason string) {
	t.mode, t.notice = terminalDisabled, reason
	t.stopWriter()
	for _, v := range t.tabs {
		v.finish(reason)
	}
	t.refresh()
}

func (t *terminalWorkspace) refresh() {
	if t.manager != nil {
		desktopui.Invalidate(t.manager)
	}
}

// Derive the reason from the same state that gates Create. In particular,
// an exit on a different tab must not turn a pending open into a limit.
func (t *terminalWorkspace) createBlock() string {
	switch {
	case t.closed:
		return "已断开连接"
	case t.mode == terminalWaiting:
		return "正在协商终端能力…"
	case t.mode < terminalLegacy || t.send == nil:
		return "此连接的终端不可用"
	case t.denied:
		return terminalDeniedStatus
	case t.next == ^uint32(0):
		return "终端会话编号已用尽，请重新连接"
	}
	n := 0
	for _, v := range t.tabs {
		if v.ended {
			continue
		}
		if !v.started || (v.legacy != nil && v.ending) {
			return v.status
		}
		if v.legacy != nil {
			return "此兼容连接只支持一个终端会话"
		}
		n++
	}
	if n >= proto.MaxTerminals {
		return fmt.Sprintf("当前最多同时打开 %d 个终端会话", proto.MaxTerminals)
	}
	return ""
}

func (t *terminalWorkspace) canCreate() bool { return t.createBlock() == "" }

func (t *terminalWorkspace) create() uint32 {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.canCreate() {
		return 0
	}
	id := t.next + 1
	tab := &terminalTab{id: id, name: fmt.Sprintf("session%d", id), created: time.Now(), status: "正在等待被控端允许终端远控…"}
	if t.mode == terminalLegacy {
		tab.legacy = &terminalState{}
		tab.status = "正在打开兼容终端…"
	} else if t.approved {
		tab.status = "正在打开终端…"
	}
	if !t.enqueue(tab, proto.TerminalCreate, proto.TerminalGeometry(toolTerminalCols, toolTerminalRows)) {
		t.notice = "终端通道繁忙，请稍后重试"
		t.refresh()
		return 0
	}
	t.next = id
	// The first LAN session cannot have a predecessor. On reopen, don't
	// route late output to the new slot until its Open reaches the writer.
	if tab.legacy != nil && id == 1 {
		t.legacyID = id
	}
	t.tabs[id] = tab
	t.order = append(t.order, id)
	t.trimHistory()
	t.notice = ""
	t.refresh()
	return id
}

func (t *terminalWorkspace) input(id uint32, text string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	v := t.tabs[id]
	if t.closed || v == nil || !v.started || v.ended || v.ending || text == "" || !utf8.ValidString(text) {
		return false
	}
	// Commit an entire paste to the queue or none of it. An overflowing
	// keystroke must not leave a different, executable command on the host.
	if len(text) > 32<<10 {
		t.endLocked(v, "输入过长或积压，会话已停止以避免执行不完整的命令")
		return false
	}
	// Count the actual UTF-8 chunks. In particular 4096 ASCII bytes
	// still fit when there is just one non-reserved slot left.
	var chunks []string
	for len(text) > 0 {
		n := min(toolInputBytes, len(text))
		for n < len(text) && !utf8.RuneStart(text[n]) {
			n--
		}
		chunks = append(chunks, text[:n])
		text = text[n:]
	}
	if len(chunks) > cap(t.out)-len(t.out)-proto.MaxTerminals {
		t.endLocked(v, "输入积压，已停止终端会话")
		return false
	}
	for _, chunk := range chunks {
		if !t.enqueue(v, proto.TerminalWrite, []byte(chunk)) {
			t.endLocked(v, "输入积压，已停止终端会话")
			return false
		}
	}
	return true
}

func (t *terminalWorkspace) endLocked(v *terminalTab, reason string) {
	if !t.enqueue(v, proto.TerminalEnd, nil) {
		return
	}
	v.ending, v.stopReason, v.status = true, reason, "正在结束会话…"
	if reason != "" {
		v.status = reason
		t.notice = reason
	}
	v.redraw(t)
	t.refresh()
}

func (t *terminalWorkspace) end(id uint32) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.endLocked(t.tabs[id], "")
}

func (t *terminalWorkspace) resize(id uint32, cols, rows int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if v := t.tabs[id]; v != nil && v.legacy == nil && !v.ended && !v.ending && cols > 0 && rows > 0 {
		v.desired = proto.TerminalGeometry(cols, rows)
		t.flushSize(v)
	}
}

func (t *terminalWorkspace) flushSize(v *terminalTab) {
	if v.vt == nil || v.ending || v.resizing != nil || v.desired == nil {
		return
	}
	if bytes.Equal(v.desired, proto.TerminalGeometry(v.vt.Width(), v.vt.Height())) {
		v.desired = nil
		return
	}
	if !t.enqueue(v, proto.TerminalResize, v.desired) {
		t.resizePending = true // retry the latest grid as soon as the writer frees space
		return
	}
	v.resizing, v.desired = v.desired, nil
}

func (t *terminalWorkspace) rename(id uint32, name string) {
	name = livePeerText(name, 48)
	t.mu.Lock()
	v := t.tabs[id]
	if t.closed || v == nil || name == "" {
		t.mu.Unlock()
		return
	}
	v.name = name
	w := v.window
	t.refresh()
	t.mu.Unlock()
	if w != nil && !w.IsDestroyed() {
		w.SetTitle(name)
	}
}

// The list is bounded except for windows deliberately left open to copy
// their last output. Prune those too as soon as their view closes.
func (t *terminalWorkspace) trimHistory() {
	for len(t.order) > terminalHistoryLimit {
		before := len(t.order)
		for _, k := range t.order {
			if v := t.tabs[k]; v.ended && v.window == nil && !v.opening {
				t.forget(k)
				break
			}
		}
		if len(t.order) == before {
			break
		}
	}
}

func (t *terminalWorkspace) forget(id uint32) {
	delete(t.tabs, id)
	for i, key := range t.order {
		if id == key {
			t.order = append(t.order[:i], t.order[i+1:]...)
			return
		}
	}
}
func (t *terminalWorkspace) remove(id uint32) {
	t.mu.Lock()
	v := t.tabs[id]
	if v == nil || !v.ended {
		t.mu.Unlock()
		return
	}
	t.forget(id)
	if t.notice == v.status && !t.denied && t.mode >= terminalLegacy {
		t.notice = ""
	}
	w := v.window
	t.refresh()
	t.mu.Unlock()
	if w != nil && !w.IsDestroyed() {
		w.Close()
	}
}

func (t *terminalWorkspace) exited(v *terminalTab, status string) {
	if v.stopReason != "" {
		status = v.stopReason
	}
	v.finish(status)
	if t.legacyID == v.id {
		t.legacyID = 0
	}
	t.trimHistory()
	if status != terminalEndedStatus {
		t.notice = status
	}
	t.refresh()
}

func (v *terminalTab) finish(status string) {
	if v.ended {
		return
	}
	v.ended, v.ending, v.status = true, false, status
	v.desired, v.resizing = nil, nil
	if v.vt != nil {
		if v.window != nil {
			v.snapshot()
		}
		v.vt.Close()
		v.vt = nil
	}
	v.visible = false
	if v.window != nil {
		desktopui.Invalidate(v.window)
	} else {
		v.releaseOutput()
	}
}

func (v *terminalTab) releaseOutput() {
	v.lines, v.partial, v.legacy = nil, "", nil
}

// The old line parser treats a lone CR as a progress update. Keep a
// trailing CR until the next packet distinguishes it from a split CRLF.
func (v *terminalTab) appendLegacy(data []byte) {
	if v.legacyCR {
		data = append([]byte{'\r'}, data...)
	}
	v.legacyCR = len(data) != 0 && data[len(data)-1] == '\r'
	if v.legacyCR {
		data = data[:len(data)-1]
	}
	if len(data) != 0 {
		v.legacy.appendData(data)
	}
}

func (v *terminalTab) redraw(t *terminalWorkspace) {
	if v.window == nil || v.queued {
		return
	}
	v.queued = true
	w := v.window
	desktopui.Update(w, func() {
		t.mu.Lock()
		if v.window == w {
			v.queued = false
		}
		t.mu.Unlock()
	})
}

// Snapshot on demand, not per transport fragment. VT replies are drained
// locally and discarded. No remote OSC can set a local title or clipboard.
func (v *terminalTab) snapshot() {
	if v.legacy != nil {
		v.lines, v.partial, _ = v.legacy.snapshot()
		return
	}
	e := v.vt
	if e == nil || !v.dirty {
		return
	}
	v.dirty = false
	c := e.CursorPosition()
	history := 0
	if !e.IsAltScreen() {
		history = e.ScrollbackLen()
	}
	rows := make([]string, 0, history+e.Height())
	for i := 0; i < history; i++ {
		rows = append(rows, e.Scrollback().Line(i).String())
	}
	last := c.Y
	for y := 0; y < e.Height(); y++ {
		var line strings.Builder
		for x := 0; x < e.Width(); x++ {
			cell := e.CellAt(x, y)
			if cell == nil || cell.IsZero() {
				continue
			}
			line.WriteString(cell.String())
		}
		text := strings.TrimRight(line.String(), " ")
		if text != "" {
			last = max(last, y)
		}
		rows = append(rows, text)
	}
	v.row, v.col, v.visible = history+c.Y, c.X, !e.CursorHidden()
	last = history + min(max(last, 0), e.Height()-1)
	v.lines, v.partial = rows[:last], rows[last]
}

func (t *terminalWorkspace) receive(msg proto.TerminalPacket, legacy bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.mode < terminalLegacy || legacy != (t.mode == terminalLegacy) {
		return
	}
	id := msg.ID
	if legacy {
		if msg.Op != proto.TerminalData && msg.Op != proto.TerminalExited {
			return
		}
		id = t.legacyID
	}
	v := t.tabs[id]
	if v == nil || v.ended || legacy != (v.legacy != nil) || legacy && v.ending {
		return
	}
	switch msg.Op {
	case proto.TerminalStarted:
		if legacy || v.started || v.ending {
			return
		}
		e := cvt.NewEmulator(msg.Size())
		e.SetScrollbackSize(toolScrollback)
		go io.Copy(io.Discard, e)
		v.vt, v.started, v.status, v.dirty = e, true, "", true
		t.approved = true
		t.flushSize(v) // first layout often precedes the host's approval
		t.refresh()
	case proto.TerminalResized:
		if v.ending || v.vt == nil || v.resizing == nil || !bytes.Equal(v.resizing, msg.Data) {
			return
		}
		v.vt.Resize(msg.Size())
		v.dirty, v.resizing = true, nil
		t.flushSize(v)
	case proto.TerminalData:
		if len(msg.Data) == 0 || v.ending {
			return
		}
		if legacy {
			if !v.started {
				v.started, v.status = true, ""
				t.refresh()
			}
			v.appendLegacy(msg.Data)
		} else if v.vt != nil {
			_, _ = v.vt.Write(msg.Data)
			v.dirty = true
		}
	case proto.TerminalExited, proto.TerminalDenied, proto.TerminalLimit, proto.TerminalBusy, proto.TerminalUnavailable:
		status := terminalEndedStatus
		switch msg.Op {
		case proto.TerminalDenied:
			status = terminalDeniedStatus
			t.denied = true
		case proto.TerminalLimit:
			status = "达到被控端的会话数量上限"
		case proto.TerminalBusy:
			status = "被控端正在处理其他授权，请稍后重试"
		case proto.TerminalUnavailable:
			status = "被控端无法启动 PowerShell，请检查系统版本及用户会话"
		}
		t.exited(v, status)
		return
	default:
		return
	}
	v.redraw(t)
}

func (p *livePresenter) receiveTerminal(msg proto.TerminalPacket, legacy bool) {
	p.mu.Lock()
	t := p.term
	p.mu.Unlock()
	if t != nil {
		t.receive(msg, legacy)
	}
}

func (p *livePresenter) updateTerminal(m liveSessionModel) {
	p.mu.Lock()
	t := p.term
	p.mu.Unlock()
	if t == nil {
		return
	}
	if m.ended {
		t.close()
		return
	}
	mode := m.terminalMode
	if m.limitedAssist {
		mode = terminalDisabled
	}
	t.setLink(m.peerName, mode, "")
}

func (t *terminalWorkspace) close() {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed, t.notice = true, "已断开连接"
	t.stopWriter()
	var windows []*mygo.Window
	for _, v := range t.tabs {
		if v.window != nil {
			windows = append(windows, v.window)
			v.window = nil
		}
		v.finish(t.notice)
		v.releaseOutput()
	}
	if t.manager != nil {
		windows = append(windows, t.manager)
	}
	t.tabs, t.order = nil, nil
	t.mu.Unlock()
	for _, w := range windows {
		if !w.IsDestroyed() {
			w.Close()
		}
	}
}

// The view's model can lag the transport (e.g. while minimized). Recheck
// the presenter's admission before handing queued input to the tool link.
func (p *livePresenter) sendTerminal(typ uint32, body []byte) error {
	p.mu.Lock()
	send, mode := p.toolControl, p.model.terminalMode
	blocked := p.closed || p.model.ended || p.model.limitedAssist
	p.mu.Unlock()
	legacy := typ == proto.CtrlTerminalOpen || typ == proto.CtrlTerminalInput || typ == proto.CtrlTerminalClose
	if blocked || send == nil || !(mode == terminalLegacy && legacy || mode == terminalMux && typ == proto.CtrlTerminalMux) {
		return fmt.Errorf("此连接的终端不可用")
	}
	return send(typ, body)
}

func (p *livePresenter) openTerminal() {
	p.mu.Lock()
	if p.closed || p.model.ended {
		p.mu.Unlock()
		return
	}
	if p.term == nil {
		p.term = newTerminalWorkspace(p.sendTerminal)
	}
	t, m := p.term, p.model
	p.mu.Unlock()
	p.updateTerminal(m)
	t.openManager(nil)
}

func terminalKey(id string) uint32 {
	n, err := strconv.ParseUint(id, 10, 32)
	if err != nil {
		return 0
	}
	return uint32(n)
}

func (t *terminalWorkspace) fillManager(view *desktopui.TerminalManager) {
	t.mu.Lock()
	defer t.mu.Unlock()
	view.DeviceName, view.Status, view.Connected = t.name, t.notice, !t.closed && t.mode >= terminalLegacy
	view.OnCreate = nil
	if reason := t.createBlock(); reason == "" {
		view.OnCreate = func() {
			if id := t.create(); id != 0 {
				t.openTab(id)
			}
		}
	} else if view.Status == "" || view.Connected && t.denied {
		view.Status = reason
	}
	view.Sessions = make([]desktopui.TerminalSession, 0, len(t.order))
	// Keep live consoles above their history, including after reopening
	// the manager with a long list of completed sessions.
	for _, key := range t.order {
		v := t.tabs[key]
		if !v.ended {
			view.Sessions = append(view.Sessions, v.card())
		}
	}
	for i := len(t.order) - 1; i >= 0; i-- {
		if v := t.tabs[t.order[i]]; v.ended {
			view.Sessions = append(view.Sessions, v.card())
		}
	}
}

func (v *terminalTab) card() desktopui.TerminalSession {
	return desktopui.TerminalSession{ID: strconv.FormatUint(uint64(v.id), 10), Name: v.name,
		CreatedAt: v.created, Ending: v.ending, Ended: v.ended}
}

// onClose is set only when the manager is the top-level window of a
// dedicated terminal connection. In a desktop it is safe to reopen it.
func (t *terminalWorkspace) openManager(onClose func()) *mygo.Window {
	t.mu.Lock()
	if t.closed || t.managerOpening {
		t.mu.Unlock()
		return nil
	}
	w := t.manager
	if w != nil && !w.IsDestroyed() {
		t.mu.Unlock()
		showAppWindow(w)
		return w
	}
	// NewWindow may mount the view (and call Snapshot) synchronously.
	// Reserve the slot, but never hold mu across native window calls.
	t.managerOpening = true
	t.mu.Unlock()
	v := &desktopui.TerminalManager{
		OnOpen:   func(id string) { t.openTab(terminalKey(id)) },
		OnRename: func(id, s string) { t.rename(terminalKey(id), s) },
		OnEnd:    func(id string) { t.end(terminalKey(id)) },
		OnRemove: func(id string) { t.remove(terminalKey(id)) },
	}
	v.Snapshot = func() { t.fillManager(v) }
	v.Window = desktopui.WindowControls{Minimize: func() { w.Minimize() }, Close: func() { w.Close() }}
	w = mygo.NewWindow(mygo.WindowOptions{Title: "终端远控", Width: 680, Height: 480, MinWidth: 480, MinHeight: 300, UseContentSize: true,
		TitleBarStyle: mygo.TitleBarHidden, HideWindowButtons: true, TitleBarHeight: desktopui.TerminalManagerTitleBarHeight,
		Content: ui.View(func() { ui.Current().SetTheme(ui.LightTheme()); v.View() })})
	w.OnClosed(func() {
		t.mu.Lock()
		owner := t.manager == w
		if owner {
			t.manager = nil
		}
		t.mu.Unlock()
		if owner && onClose != nil {
			onClose()
		}
	})
	t.mu.Lock()
	t.managerOpening = false
	if t.closed || w.IsDestroyed() {
		t.mu.Unlock()
		w.Close()
		return nil
	}
	t.manager = w
	t.mu.Unlock()
	desktopui.Invalidate(w)
	return w
}

func (t *terminalWorkspace) openTab(id uint32) *mygo.Window {
	t.mu.Lock()
	v := t.tabs[id]
	if t.closed || v == nil || v.ended || v.ending || v.opening {
		t.mu.Unlock()
		return nil
	}
	w, name, legacy := v.window, v.name, v.legacy != nil
	if w != nil && !w.IsDestroyed() {
		t.mu.Unlock()
		showAppWindow(w)
		return w
	}
	v.opening = true
	t.mu.Unlock()
	view := t.tabView(v, name, legacy)
	view.OnClose = func() { w.Close() }
	w = mygo.NewWindow(mygo.WindowOptions{Title: name, Width: 960, Height: 640, MinWidth: 360, MinHeight: 200, UseContentSize: true, Content: ui.View(view.View)})
	w.OnClosed(func() {
		t.mu.Lock()
		if v.window == w {
			v.window, v.queued = nil, false
			if v.ended {
				v.releaseOutput()
				t.trimHistory()
				t.refresh()
			}
		}
		t.mu.Unlock()
	})
	t.mu.Lock()
	v.opening = false
	if t.closed || t.tabs[id] != v || v.ended || v.ending || w.IsDestroyed() {
		t.trimHistory()
		t.mu.Unlock()
		w.Close()
		return nil
	}
	v.window, v.queued = w, false
	current := v.name
	t.mu.Unlock()
	if current != name {
		w.SetTitle(current)
	}
	desktopui.Invalidate(w)
	return w
}

// Each window gets its own IME/selection and draft. Reopening reads the
// current output, title and status without requesting a second shell.
func (t *terminalWorkspace) tabView(v *terminalTab, name string, legacy bool) *desktopui.Terminal {
	id := v.id
	view := &desktopui.Terminal{Title: name}
	view.Snapshot = func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		v.snapshot()
		view.Lines, view.Partial, view.Status = v.lines, v.partial, v.status
		view.CursorColumn, view.CursorRow, view.CursorVisible = v.col, v.row, v.visible
	}
	view.OnInterrupt = func() { t.input(id, "\x03") }
	if legacy {
		view.OnSubmit = func() {
			if t.input(id, strings.TrimRight(view.Input, "\r\n")+"\r") {
				view.Input = ""
			}
		}
	} else {
		view.OnInput = func(text string) bool { return t.input(id, text) }
		view.OnResize = func(cols, rows int) { t.resize(id, cols, rows) }
	}
	return view
}
