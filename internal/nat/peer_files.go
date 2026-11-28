package nat

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/webrtc/v4"
)

// FilePeer carries one user-selected file. It cannot list files, open paths,
// send inputs or receive media. Callers supply the key of the approved file
// invitation, cancel its context on revocation, and own Close on every path.
type FilePeer struct {
	pc                 *webrtc.PeerConnection
	dc                 *webrtc.DataChannel
	key                ProbeKey
	sender             bool
	signalMu           sync.Mutex
	id                 string
	signaled, answered bool
	used               atomic.Bool
	gotOffer           atomic.Bool
	rxToken            atomic.Pointer[fileToken]
	ready              chan struct{}
	life               context.Context
	fail               context.CancelCauseFunc
	closeOnce          sync.Once
	inbox              chan []byte
}

func NewFilePeer(key ProbeKey, sender bool, options ProbeOptions) (*FilePeer, error) {
	if _, err := probeAEAD(key); err != nil {
		return nil, err
	}
	pc, err := newPairedConnection(options)
	if err != nil {
		return nil, err
	}
	negotiated, ordered, id := true, true, uint16(0)
	dc, err := pc.CreateDataChannel("opengv-single-file-v1", &webrtc.DataChannelInit{Negotiated: &negotiated, Ordered: &ordered, ID: &id})
	if err != nil {
		_ = pc.Close()
		return nil, err
	}
	life, fail := context.WithCancelCause(context.Background())
	p := &FilePeer{pc: pc, dc: dc, key: key, sender: sender, ready: make(chan struct{}), life: life, fail: fail, inbox: make(chan []byte, fileWindow+2)}
	dc.OnOpen(sync.OnceFunc(func() { close(p.ready) }))
	dc.OnClose(func() { p.fail(ErrFileClosed) })
	dc.OnError(func(error) { p.fail(ErrFileClosed) })
	dc.OnMessage(p.onMessage)
	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		switch s {
		case webrtc.PeerConnectionStateClosed, webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateDisconnected:
			p.fail(ErrFileClosed)
		}
	})
	pc.OnDataChannel(func(extra *webrtc.DataChannel) { p.fail(errFileProtocol); _ = extra.Close() })
	return p, nil
}

func (p *FilePeer) Done() <-chan struct{} { return p.life.Done() }
func (p *FilePeer) Close()                { p.closeOnce.Do(func() { p.fail(ErrFileClosed); _ = p.pc.Close() }) }
func (p *FilePeer) onMessage(m webrtc.DataChannelMessage) {
	if p.life.Err() != nil {
		return
	}
	b := m.Data
	if m.IsString || !validFileRecord(b, p.sender) {
		p.fail(errFileProtocol)
		return
	}
	switch b[0] {
	case fileAbort:
		p.fail(ErrFileClosed)
		return
	case fileOffer:
		if !p.gotOffer.CompareAndSwap(false, true) {
			p.fail(errFileProtocol)
			return
		}
	case fileBytes, fileFinish, fileReceiptSeen:
		t := p.rxToken.Load()
		if t == nil || fileToken(b[1:1+fileTokenLen]) != *t {
			p.fail(errFileProtocol)
			return
		}
	}
	select {
	case p.inbox <- append([]byte(nil), b...):
	default:
		p.fail(errFileProtocol)
	}
}

func (p *FilePeer) check(ctx context.Context) error {
	if err := context.Cause(ctx); err != nil {
		return err
	}
	return context.Cause(p.life)
}
func (p *FilePeer) wait(ctx context.Context, ready <-chan struct{}) error {
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-p.Done():
		return context.Cause(p.life)
	case <-ready:
		return p.check(ctx)
	}
}
func (p *FilePeer) send(ctx context.Context, b []byte) error {
	if err := p.check(ctx); err != nil {
		return err
	}
	return p.dc.Send(b)
}
func (p *FilePeer) read(ctx context.Context) ([]byte, error) {
	if err := p.check(ctx); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	case <-p.Done():
		return nil, context.Cause(p.life)
	case b := <-p.inbox:
		return b, p.check(ctx)
	}
}

// Merge the lifetime of the authenticated channel and the invitation. In
// particular, closing the other endpoint cancels an outstanding save dialog.
func (p *FilePeer) operation(parent context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(parent)
	stop := context.AfterFunc(p.life, func() { cancel(context.Cause(p.life)) })
	return ctx, func() { stop(); cancel(context.Canceled) }
}
func (p *FilePeer) abort() {
	if p.dc.ReadyState() == webrtc.DataChannelStateOpen {
		_ = p.dc.Send([]byte{fileAbort})
	}
	p.Close()
}

// No media or auxiliary channel is requested when negotiating a file exchange.
func fileOnlySDP(s string) bool {
	n := 0
	for _, line := range strings.Split(s, "\n") {
		if !strings.HasPrefix(line, "m=") {
			continue
		}
		v := strings.Fields(line)
		if len(v) != 4 || v[0] != "m=application" || v[1] == "0" || v[2] != "UDP/DTLS/SCTP" || v[3] != "webrtc-datachannel" {
			return false
		}
		n++
	}
	return n == 1
}
func (p *FilePeer) Offer(ctx context.Context) (string, error) {
	p.signalMu.Lock()
	defer p.signalMu.Unlock()
	if !p.sender || p.signaled {
		return "", errFileUsed
	}
	if err := p.check(ctx); err != nil {
		return "", err
	}
	p.signaled = true
	id, err := newProbeID()
	if err != nil {
		return "", err
	}
	desc, err := p.pc.CreateOffer(nil)
	if err != nil {
		return "", err
	}
	offer, err := p.gather(ctx, desc, "offer", id)
	if err == nil {
		p.id = id
	}
	return offer, err
}
func (p *FilePeer) Answer(ctx context.Context, offer string) (string, error) {
	p.signalMu.Lock()
	defer p.signalMu.Unlock()
	if p.sender || p.signaled {
		return "", errFileUsed
	}
	if err := p.check(ctx); err != nil {
		return "", err
	}
	s, err := openPairedSignal(p.key, fileSignalDomain, offer, "offer", "", time.Now())
	if err != nil {
		return "", err
	}
	if !fileOnlySDP(s.SDP) {
		return "", errFileProtocol
	}
	p.signaled = true
	if err = p.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: s.SDP}); err != nil {
		return "", errFileProtocol
	}
	desc, err := p.pc.CreateAnswer(nil)
	if err != nil {
		return "", err
	}
	return p.gather(ctx, desc, "answer", s.ID)
}
func (p *FilePeer) ApplyAnswer(answer string) error {
	p.signalMu.Lock()
	defer p.signalMu.Unlock()
	if !p.sender || p.id == "" || p.answered {
		return errFileUsed
	}
	if err := context.Cause(p.life); err != nil {
		return err
	}
	s, err := openPairedSignal(p.key, fileSignalDomain, answer, "answer", p.id, time.Now())
	if err != nil {
		return err
	}
	if !fileOnlySDP(s.SDP) {
		return errFileProtocol
	}
	if err = p.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: s.SDP}); err != nil {
		return errFileProtocol
	}
	p.answered = true
	return nil
}
func (p *FilePeer) gather(ctx context.Context, desc webrtc.SessionDescription, kind, id string) (string, error) {
	ready := webrtc.GatheringCompletePromise(p.pc)
	if err := p.pc.SetLocalDescription(desc); err != nil {
		return "", err
	}
	if err := p.wait(ctx, ready); err != nil {
		return "", err
	}
	d := p.pc.LocalDescription()
	if d == nil || !fileOnlySDP(d.SDP) {
		return "", errFileProtocol
	}
	return sealPairedSignal(p.key, fileSignalDomain, probeSignal{Kind: kind, ID: id, At: time.Now().Unix(), SDP: d.SDP})
}
func (p *FilePeer) Route() (ProbeResult, error) {
	if err := context.Cause(p.life); err != nil {
		return ProbeResult{}, err
	}
	s := p.pc.SCTP()
	if s == nil || s.Transport() == nil || s.Transport().State() != webrtc.DTLSTransportStateConnected {
		return ProbeResult{}, ErrFileClosed
	}
	pair, err := s.Transport().ICETransport().GetSelectedCandidatePair()
	if err != nil || pair == nil || pair.Local == nil || pair.Remote == nil {
		return ProbeResult{}, errors.New("尚无已选定的文件连接路径")
	}
	return classifyProbePair(pair, 0), nil
}
