package nat

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/webrtc/v4"
	"opengv/internal/proto"
)

const (
	viewSignalDomain  = "OpenGV paired viewing / 1"
	viewFragmentSize  = 1100
	viewMaxFragments  = 4096
	viewReceiveQueue  = 256
	viewDecisionSize  = 17
	viewMaxStreamInfo = 2048
	// Admit at most one more access unit above this SCTP queue watermark.
	// Dropping before fragmenting an access unit avoids growing a stale queue.
	viewSendWatermark = 128 << 10
	viewGrant         = byte(1)
	viewDeny          = byte(2)
	viewAck           = byte(3)
)

var (
	ErrViewClosed       = errors.New("viewing connection closed or failed")
	ErrViewNotApproved  = errors.New("screen sharing has not been approved")
	ErrViewDeclined     = errors.New("the sharing device declined this request")
	ErrViewBackpressure = errors.New("video send queue is full")
)

// ViewStreamInfo describes a capture that the local sharing user approved.
// Identity fields are display metadata, not account credentials.
type ViewStreamInfo struct {
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	FPS         int    `json:"fps"`
	DisplayName string `json:"displayName,omitempty"`
	DeviceName  string `json:"deviceName,omitempty"`
	DeviceID    string `json:"deviceId,omitempty"`
	Version     string `json:"version,omitempty"`
	OS          string `json:"os,omitempty"`
}

func (i ViewStreamInfo) valid() bool {
	return i.Width >= 16 && i.Width <= 8192 && i.Width%2 == 0 &&
		i.Height >= 16 && i.Height <= 4320 && i.Height%2 == 0 &&
		i.FPS > 0 && i.FPS <= 240
}

// ViewPeer carries H.264 video after an explicit local decision by the
// sharing device. The offerer is the viewer. It has no keyboard, clipboard,
// audio, or file operations and does not start a capture by itself.
// Use a fresh one-time key for each pair. The caller owns Close on all paths.
type ViewPeer struct {
	pc             *webrtc.PeerConnection
	consent, video *webrtc.DataChannel
	key            ProbeKey
	viewer         bool

	signalMu                  sync.Mutex
	id                        string
	signalUsed, answerApplied bool

	consentOpen, videoOpen, done chan struct{}
	failOnce, closeOnce          sync.Once
	decisionStarted, approved    atomic.Bool
	decisions                    chan []byte
	fragments                    chan []byte

	videoMu sync.Mutex
	frameID uint16
}

func NewViewPeer(key ProbeKey, viewer bool, options ProbeOptions) (*ViewPeer, error) {
	if _, err := probeAEAD(key); err != nil {
		return nil, err
	}
	pc, err := newPairedConnection(options)
	if err != nil {
		return nil, fmt.Errorf("create viewing peer: %w", err)
	}
	negotiated, unordered, noRetries := true, false, uint16(0)
	consentID, videoID := uint16(0), uint16(2)
	consent, err := pc.CreateDataChannel("opengv-view-consent-v1", &webrtc.DataChannelInit{Negotiated: &negotiated, ID: &consentID})
	if err != nil {
		_ = pc.Close()
		return nil, fmt.Errorf("create viewing consent channel: %w", err)
	}
	video, err := pc.CreateDataChannel("opengv-view-video-v1", &webrtc.DataChannelInit{
		Negotiated: &negotiated, ID: &videoID, Ordered: &unordered, MaxRetransmits: &noRetries,
	})
	if err != nil {
		_ = pc.Close()
		return nil, fmt.Errorf("create viewing video channel: %w", err)
	}
	p := &ViewPeer{
		pc: pc, consent: consent, video: video, key: key, viewer: viewer,
		consentOpen: make(chan struct{}), videoOpen: make(chan struct{}), done: make(chan struct{}),
		decisions: make(chan []byte, 1), fragments: make(chan []byte, viewReceiveQueue),
	}
	consent.OnOpen(sync.OnceFunc(func() { close(p.consentOpen) }))
	video.OnOpen(sync.OnceFunc(func() { close(p.videoOpen) }))
	consent.OnClose(p.fail)
	video.OnClose(p.fail)
	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		if s == webrtc.PeerConnectionStateFailed || s == webrtc.PeerConnectionStateClosed {
			p.fail()
		}
	})
	consent.OnMessage(p.receiveDecision)
	video.OnMessage(p.receiveFragment)
	return p, nil
}

func (p *ViewPeer) fail() { p.failOnce.Do(func() { close(p.done) }) }

func (p *ViewPeer) Close() { p.closeOnce.Do(func() { p.fail(); _ = p.pc.Close() }) }

func (p *ViewPeer) Done() <-chan struct{} { return p.done }

// CheckVideoSender checks the exact local DTLS sharing decision before the
// caller opens a native source. It never grants or changes the role.
func (p *ViewPeer) CheckVideoSender() error {
	if p == nil || p.viewer || !p.approved.Load() {
		return ErrViewNotApproved
	}
	select {
	case <-p.done:
		return ErrViewClosed
	default:
		return nil
	}
}

func (p *ViewPeer) Offer(ctx context.Context) (string, error) {
	p.signalMu.Lock()
	defer p.signalMu.Unlock()
	if !p.viewer || p.signalUsed {
		return "", errors.New("offer is unavailable for this viewing peer")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	p.signalUsed = true
	id, err := newProbeID()
	if err != nil {
		return "", err
	}
	desc, err := p.pc.CreateOffer(nil)
	if err != nil {
		return "", fmt.Errorf("create viewing offer: %w", err)
	}
	token, err := p.gather(ctx, desc, "offer", id)
	if err == nil {
		p.id = id
	}
	return token, err
}

func (p *ViewPeer) Answer(ctx context.Context, offer string) (string, error) {
	p.signalMu.Lock()
	defer p.signalMu.Unlock()
	if p.viewer || p.signalUsed {
		return "", errors.New("answer is unavailable for this viewing peer")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	s, err := openPairedSignal(p.key, viewSignalDomain, offer, "offer", "", time.Now())
	if err != nil {
		return "", err
	}
	p.signalUsed = true
	if err := p.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: s.SDP}); err != nil {
		return "", errors.New("invalid viewing offer")
	}
	desc, err := p.pc.CreateAnswer(nil)
	if err != nil {
		return "", fmt.Errorf("create viewing answer: %w", err)
	}
	return p.gather(ctx, desc, "answer", s.ID)
}

func (p *ViewPeer) ApplyAnswer(answer string) error {
	p.signalMu.Lock()
	defer p.signalMu.Unlock()
	if !p.viewer || p.id == "" || p.answerApplied {
		return errors.New("answer does not match an active viewing offer")
	}
	s, err := openPairedSignal(p.key, viewSignalDomain, answer, "answer", p.id, time.Now())
	if err != nil {
		return err
	}
	if err := p.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: s.SDP}); err != nil {
		return errors.New("invalid viewing answer")
	}
	p.answerApplied = true
	return nil
}

func (p *ViewPeer) gather(ctx context.Context, desc webrtc.SessionDescription, kind, id string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	ready := webrtc.GatheringCompletePromise(p.pc)
	if err := p.pc.SetLocalDescription(desc); err != nil {
		return "", fmt.Errorf("set local viewing description: %w", err)
	}
	if err := p.wait(ctx, ready); err != nil {
		return "", err
	}
	local := p.pc.LocalDescription()
	if local == nil {
		return "", errors.New("local viewing description is missing")
	}
	return sealPairedSignal(p.key, viewSignalDomain, probeSignal{Kind: kind, ID: id, At: time.Now().Unix(), SDP: local.SDP})
}

func (p *ViewPeer) wait(ctx context.Context, ready <-chan struct{}) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-p.done:
		return ErrViewClosed
	case <-ready:
		return ctx.Err()
	}
}

func (p *ViewPeer) waitOpen(ctx context.Context) error {
	if err := p.wait(ctx, p.consentOpen); err != nil {
		return err
	}
	return p.wait(ctx, p.videoOpen)
}

func (p *ViewPeer) receiveDecision(m webrtc.DataChannelMessage) {
	if m.IsString || len(m.Data) < viewDecisionSize || len(m.Data) > viewDecisionSize+viewMaxStreamInfo {
		return
	}
	kind, hasInfo := m.Data[0], len(m.Data) > viewDecisionSize
	if p.viewer {
		if !(kind == viewGrant && hasInfo || kind == viewDeny && !hasInfo) {
			return
		}
	} else if kind != viewAck || hasInfo || !p.decisionStarted.Load() {
		return
	}
	select {
	case p.decisions <- append([]byte(nil), m.Data...):
	default:
	}
}

func (p *ViewPeer) readDecision(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.done:
		// A peer can close after delivering its last reliable message.
		select {
		case m := <-p.decisions:
			return m, nil
		default:
			return nil, ErrViewClosed
		}
	case m := <-p.decisions:
		return m, nil
	}
}

// DecideSharing waits for the viewer to acknowledge this one local decision.
// Call it only after the sharing device's user has accepted or declined.
// Receiving a valid offer, connecting ICE, or receiving an ack alone never
// enables sharing. Close the peer if this operation fails or denies access.
func (p *ViewPeer) DecideSharing(ctx context.Context, allow bool, info ViewStreamInfo) error {
	var body []byte
	if allow {
		var err error
		body, err = json.Marshal(info)
		if err != nil || len(body) > viewMaxStreamInfo || !info.valid() {
			return errors.New("invalid sharing video parameters")
		}
	}
	if p.viewer || !p.decisionStarted.CompareAndSwap(false, true) {
		return errors.New("sharing decision is unavailable")
	}
	if err := p.waitOpen(ctx); err != nil {
		return err
	}
	var m [viewDecisionSize]byte
	m[0] = viewDeny
	if allow {
		m[0] = viewGrant
	}
	if _, err := rand.Read(m[1:]); err != nil {
		return err
	}
	if err := p.consent.Send(append(m[:viewDecisionSize:viewDecisionSize], body...)); err != nil {
		return fmt.Errorf("send sharing decision: %w", err)
	}
	m[0] = viewAck
	for {
		ack, err := p.readDecision(ctx)
		if err != nil {
			return err
		}
		if [viewDecisionSize]byte(ack) == m {
			if err := ctx.Err(); err != nil {
				return err
			}
			p.approved.Store(allow)
			return nil
		}
	}
}

// WaitForSharing is the viewer side of the consent handshake. Enable receipt
// before the acknowledgment crosses the independent video channel.
func (p *ViewPeer) WaitForSharing(ctx context.Context) (ViewStreamInfo, error) {
	var info ViewStreamInfo
	if !p.viewer || !p.decisionStarted.CompareAndSwap(false, true) {
		return info, errors.New("viewer consent wait is unavailable")
	}
	if err := p.waitOpen(ctx); err != nil {
		return info, err
	}
	m, err := p.readDecision(ctx)
	if err != nil {
		return info, err
	}
	allow := m[0] == viewGrant
	if allow && (json.Unmarshal(m[viewDecisionSize:], &info) != nil || !info.valid()) {
		return ViewStreamInfo{}, errors.New("invalid peer video parameters")
	}
	if err := ctx.Err(); err != nil {
		return ViewStreamInfo{}, err
	}
	ack := [viewDecisionSize]byte(m)
	ack[0] = viewAck
	p.approved.Store(allow)
	if err := p.consent.Send(ack[:]); err != nil {
		p.approved.Store(false)
		return ViewStreamInfo{}, fmt.Errorf("acknowledge sharing decision: %w", err)
	}
	if !allow {
		return ViewStreamInfo{}, ErrViewDeclined
	}
	return info, nil
}

func (p *ViewPeer) receiveFragment(m webrtc.DataChannelMessage) {
	if !p.viewer || !p.approved.Load() || m.IsString {
		return
	}
	h, ok := proto.ParseVideoFrag(m.Data)
	if !ok || h.FragCount == 0 || h.FragCount > viewMaxFragments || h.FragIdx >= h.FragCount ||
		h.PayloadLen == 0 || h.PayloadLen > viewFragmentSize || len(m.Data) != 10+int(h.PayloadLen) {
		return
	}
	select {
	case p.fragments <- append([]byte(nil), m.Data...):
	default:
	}
}

// ReadVideoFragment returns an owned legacy-format video fragment. The
// caller can use the existing bounded assembler, including out-of-order input.
func (p *ViewPeer) ReadVideoFragment(ctx context.Context) ([]byte, error) {
	if !p.viewer || !p.approved.Load() {
		return nil, ErrViewNotApproved
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.done:
		return nil, ErrViewClosed
	case data := <-p.fragments:
		return data, nil
	}
}

// WriteVideoFrame fragments an Annex B H.264 access unit. There is no
// retransmission on the video channel; the receiver handles missing frames.
// The caller may skip frames after ErrViewBackpressure and recover at an IDR.
func (p *ViewPeer) WriteVideoFrame(ctx context.Context, au []byte) error {
	if p.viewer || !p.approved.Load() {
		return ErrViewNotApproved
	}
	if len(au) < 4 || len(au) > viewMaxFragments*viewFragmentSize ||
		au[0] != 0 || au[1] != 0 || (au[2] != 1 && (au[2] != 0 || au[3] != 1)) {
		return errors.New("invalid Annex B video access unit")
	}
	p.videoMu.Lock()
	defer p.videoMu.Unlock()
	p.frameID++
	if p.video.BufferedAmount() > viewSendWatermark {
		return ErrViewBackpressure
	}
	count := (len(au) + viewFragmentSize - 1) / viewFragmentSize
	for i := range count {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.done:
			return ErrViewClosed
		default:
		}
		payload := au[i*viewFragmentSize : min((i+1)*viewFragmentSize, len(au))]
		h := proto.VideoFragHdr{FrameID: p.frameID, FragIdx: uint16(i), FragCount: uint16(count), PayloadLen: uint16(len(payload))}
		if err := p.video.Send(append(h.Marshal(), payload...)); err != nil {
			return fmt.Errorf("send viewing video fragment: %w", err)
		}
	}
	return nil
}

// Route reports the selected ICE candidate pair, not remote metadata. The
// result has no application echo timing; this transport does not measure it.
func (p *ViewPeer) Route() (ProbeResult, error) {
	t := p.pc.SCTP().Transport()
	if t.State() != webrtc.DTLSTransportStateConnected {
		return ProbeResult{}, ErrViewClosed
	}
	ice := t.ICETransport()
	live := func() bool {
		s := ice.State()
		return s == webrtc.ICETransportStateConnected || s == webrtc.ICETransportStateCompleted
	}
	if !live() {
		return ProbeResult{}, ErrViewClosed
	}
	pair, err := ice.GetSelectedCandidatePair()
	if err != nil || pair == nil || pair.Local == nil || pair.Remote == nil || !live() {
		return ProbeResult{}, errors.New("no nominated viewing ICE candidate pair")
	}
	return classifyProbePair(pair, 0), nil
}
