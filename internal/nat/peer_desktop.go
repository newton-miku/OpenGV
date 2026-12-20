package nat

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/webrtc/v4"

	"opengv/internal/proto"
)

const (
	desktopSignalDomain = "OpenGV paired desktop / 1"
	desktopChallenge    = byte(1)
	desktopAck          = byte(2)
	desktopGrant        = byte(3)
	desktopControl      = byte(4)
	desktopProofSize    = 17
	desktopMaxControl   = 9 + 8192
	desktopControlLimit = 128 << 10
	desktopMediaLimit   = 128 << 10
	desktopChunk        = 1100
	desktopMaxChunks    = 4096
	// desktopToolChunk bounds one terminal or port-map data message. It stays
	// under the SCTP message limit so a single write never fragments.
	desktopToolChunk = 8 << 10
)

var (
	ErrDesktopClosed           = errors.New("desktop connection closed or failed")
	ErrDesktopNotAdmitted      = errors.New("desktop session has not been admitted")
	ErrDesktopBackpressure     = errors.New("desktop media queue is full")
	ErrDesktopNoCandidates     = errors.New("no local desktop ICE candidates gathered")
	errDesktopMessage          = errors.New("invalid desktop channel message")
	errDesktopRouteUnavailable = errors.New("no current desktop ICE candidate pair")
)

// LocalCandidateSet counts the local ICE candidates that were actually placed
// in the signed description. It carries no addresses and says nothing about
// the peer, the selected route, or why a connection failed.
type LocalCandidateSet struct {
	Host, ServerReflexive, PeerReflexive, Relay, IPv4, IPv6 int
}

// Reflexive reports candidates that describe an observed public mapping.
func (s LocalCandidateSet) Reflexive() int { return s.ServerReflexive + s.PeerReflexive }

// countLocalCandidates reads only the candidate attributes of one description.
// A description without candidates is reported as empty.
func countLocalCandidates(sdp string) LocalCandidateSet {
	var set LocalCandidateSet
	for line := range strings.SplitSeq(sdp, "\n") {
		line = strings.TrimSpace(line)
		value, ok := strings.CutPrefix(line, "a=candidate:")
		if !ok {
			continue
		}
		fields := strings.Fields(value)
		if len(fields) < 8 {
			continue
		}
		typ, address := "", ""
		if fields[4] != "" {
			address = fields[4]
		}
		for i := 0; i+1 < len(fields); i++ {
			if fields[i] == "typ" {
				typ = fields[i+1]
				break
			}
		}
		switch typ {
		case "host":
			set.Host++
		case "srflx":
			set.ServerReflexive++
		case "prflx":
			set.PeerReflexive++
		case "relay":
			set.Relay++
		default:
			continue
		}
		if ip := net.ParseIP(address); ip != nil {
			if ip.To4() != nil {
				set.IPv4++
			} else {
				set.IPv6++
			}
		}
	}
	return set
}

// LocalCandidates reports what this host signed into its own description.
func (p *DesktopPeer) LocalCandidates() LocalCandidateSet {
	if set := p.localCandidates.Load(); set != nil {
		return *set
	}
	return LocalCandidateSet{}
}

// DesktopMessage contains one complete protocol message, not an arbitrary
// byte stream. The caller owns Payload. The transport admits only the desktop
// message types for its direction; the session still owns protocol ordering.
type DesktopMessage struct {
	Type    uint32
	Payload []byte
}

// DesktopPeer carries only desktop control, video and audio. A negotiated ICE
// pair and authenticated SDP are not permission to send desktop traffic. On
// the receiving side Grant must succeed first; the controller uses WaitGrant.
// There is no listener, TCP forwarding, file transfer, or clipboard channel.
type DesktopPeer struct {
	pc                    *webrtc.PeerConnection
	control, video, audio *webrtc.DataChannel
	key                   ProbeKey
	controller            bool
	directOnly            bool
	localCandidates       atomic.Pointer[LocalCandidateSet]

	signalMu              sync.Mutex
	signalID              string
	signalUsed, answerSet bool

	controlOpen, videoOpen, audioOpen chan struct{}
	done                              chan struct{}
	failOnce, closeOnce               sync.Once
	grantStarted, grantSeen, granted  atomic.Bool
	proof                             chan [desktopProofSize]byte
	messages                          chan DesktopMessage
	controlDrained                    chan struct{}
	videoPackets, audioPackets        chan []byte
	controlMu, videoMu, audioMu       sync.Mutex
}

func NewDesktopPeer(key ProbeKey, controller bool, options ProbeOptions) (*DesktopPeer, error) {
	if _, err := probeAEAD(key); err != nil {
		return nil, err
	}
	if options.DirectOnly {
		if err := validateDirectDesktopOptions(options); err != nil {
			return nil, err
		}
	}
	pc, err := newPairedConnection(options)
	if err != nil {
		return nil, fmt.Errorf("create desktop peer: %w", err)
	}
	negotiated, unordered, noRetries := true, false, uint16(0)
	channel := func(id uint16, label string, lossy bool) (*webrtc.DataChannel, error) {
		init := &webrtc.DataChannelInit{Negotiated: &negotiated, ID: &id}
		if lossy {
			init.Ordered, init.MaxRetransmits = &unordered, &noRetries
		}
		return pc.CreateDataChannel(label, init)
	}
	control, err := channel(0, "opengv-desktop-control-v1", false)
	if err != nil {
		_ = pc.Close()
		return nil, err
	}
	video, err := channel(2, "opengv-desktop-video-v1", true)
	if err != nil {
		_ = pc.Close()
		return nil, err
	}
	audio, err := channel(4, "opengv-desktop-audio-v1", true)
	if err != nil {
		_ = pc.Close()
		return nil, err
	}
	p := &DesktopPeer{
		pc: pc, control: control, video: video, audio: audio, key: key, controller: controller, directOnly: options.DirectOnly,
		controlOpen: make(chan struct{}), videoOpen: make(chan struct{}), audioOpen: make(chan struct{}),
		done: make(chan struct{}), proof: make(chan [desktopProofSize]byte, 2), messages: make(chan DesktopMessage, 64),
		controlDrained: make(chan struct{}, 1),
		videoPackets:   make(chan []byte, 256), audioPackets: make(chan []byte, 32),
	}
	for _, c := range []struct {
		dc   *webrtc.DataChannel
		open chan struct{}
	}{{control, p.controlOpen}, {video, p.videoOpen}, {audio, p.audioOpen}} {
		c.dc.OnOpen(sync.OnceFunc(func() { close(c.open) }))
		c.dc.OnClose(p.fail)
		c.dc.OnError(func(error) { p.fail() })
	}
	pc.OnDataChannel(func(*webrtc.DataChannel) { p.fail() }) // only the three negotiated IDs
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateFailed || state == webrtc.PeerConnectionStateClosed {
			p.fail()
		}
	})
	if p.directOnly {
		pc.SCTP().Transport().ICETransport().OnSelectedCandidatePairChange(func(pair *webrtc.ICECandidatePair) {
			if !desktopDirectPair(pair) {
				p.fail()
			}
		})
	}
	control.SetBufferedAmountLowThreshold(desktopControlLimit / 2)
	control.OnBufferedAmountLow(func() {
		select {
		case p.controlDrained <- struct{}{}:
		default:
		}
	})
	control.OnMessage(p.receiveControl)
	video.OnMessage(func(m webrtc.DataChannelMessage) { p.receiveMedia(m, true) })
	audio.OnMessage(func(m webrtc.DataChannelMessage) { p.receiveMedia(m, false) })
	return p, nil
}

func (p *DesktopPeer) fail() { p.failOnce.Do(func() { close(p.done) }) }

func (p *DesktopPeer) Close() { p.closeOnce.Do(func() { p.fail(); _ = p.pc.Close() }) }

func (p *DesktopPeer) Done() <-chan struct{} { return p.done }

// DirectOnly reports this peer's configured policy, not its selected path.
func (p *DesktopPeer) DirectOnly() bool { return p.directOnly }

func (p *DesktopPeer) check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-p.done:
		return ErrDesktopClosed
	default:
		return nil
	}
}

func (p *DesktopPeer) wait(ctx context.Context, ready <-chan struct{}) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-p.done:
		return ErrDesktopClosed
	case <-ready:
		return p.check(ctx)
	}
}

func (p *DesktopPeer) Offer(ctx context.Context) (string, error) {
	p.signalMu.Lock()
	defer p.signalMu.Unlock()
	if !p.controller || p.signalUsed {
		return "", errDesktopMessage
	}
	if err := p.check(ctx); err != nil {
		return "", err
	}
	p.signalUsed = true
	id, err := newProbeID()
	if err != nil {
		return "", err
	}
	desc, err := p.pc.CreateOffer(nil)
	if err != nil {
		return "", err
	}
	blob, err := p.gather(ctx, desc, "offer", id)
	if err == nil {
		p.signalID = id
	}
	return blob, err
}

func (p *DesktopPeer) Answer(ctx context.Context, offer string) (string, error) {
	p.signalMu.Lock()
	defer p.signalMu.Unlock()
	if p.controller || p.signalUsed {
		return "", errDesktopMessage
	}
	if err := p.check(ctx); err != nil {
		return "", err
	}
	remote, err := openDesktopSignal(p.key, offer, "offer", "", p.directOnly)
	if err != nil {
		return "", err
	}
	p.signalUsed = true
	if err := p.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: remote.SDP}); err != nil {
		return "", errDesktopMessage
	}
	desc, err := p.pc.CreateAnswer(nil)
	if err != nil {
		return "", err
	}
	return p.gather(ctx, desc, "answer", remote.ID)
}

func (p *DesktopPeer) ApplyAnswer(answer string) error {
	p.signalMu.Lock()
	defer p.signalMu.Unlock()
	if !p.controller || p.signalID == "" || p.answerSet {
		return errDesktopMessage
	}
	if err := p.check(context.Background()); err != nil {
		return err
	}
	remote, err := openDesktopSignal(p.key, answer, "answer", p.signalID, p.directOnly)
	if err != nil {
		return err
	}
	if err := p.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: remote.SDP}); err != nil {
		return errDesktopMessage
	}
	p.answerSet = true
	return nil
}

func (p *DesktopPeer) gather(ctx context.Context, desc webrtc.SessionDescription, kind, id string) (string, error) {
	ready := webrtc.GatheringCompletePromise(p.pc)
	if err := p.pc.SetLocalDescription(desc); err != nil {
		return "", err
	}
	if err := p.wait(ctx, ready); err != nil {
		return "", err
	}
	local := p.pc.LocalDescription()
	if local == nil || !desktopOnlySDP(local.SDP) {
		return "", errDesktopMessage
	}
	// This signaling exchange is non-trickle. Gathering can complete after a
	// TURN allocation failure without putting a single candidate in the SDP.
	parsed, err := local.Unmarshal()
	if err != nil || len(parsed.MediaDescriptions) != 1 {
		return "", errDesktopMessage
	}
	if candidate, _ := parsed.MediaDescriptions[0].Attribute("candidate"); candidate == "" {
		return "", ErrDesktopNoCandidates
	}
	if p.directOnly {
		if err := validateDirectDesktopSDP(local.SDP); err != nil {
			return "", err
		}
	}
	set := countLocalCandidates(local.SDP)
	p.localCandidates.Store(&set)
	return sealPairedSignal(p.key, desktopSignalDomainFor(p.directOnly), probeSignal{Kind: kind, ID: id, At: time.Now().Unix(), SDP: local.SDP})
}

func desktopOnlySDP(s string) bool {
	found := false
	for line := range strings.SplitSeq(s, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "m=") {
			continue
		}
		f := strings.Fields(line)
		if found || len(f) != 4 || f[0] != "m=application" || f[2] != "UDP/DTLS/SCTP" || f[3] != "webrtc-datachannel" {
			return false
		}
		found = true
	}
	return found
}

func (p *DesktopPeer) waitOpen(ctx context.Context) error {
	for _, ch := range []<-chan struct{}{p.controlOpen, p.videoOpen, p.audioOpen} {
		if err := p.wait(ctx, ch); err != nil {
			return err
		}
	}
	return nil
}

func (p *DesktopPeer) readProof(ctx context.Context) ([desktopProofSize]byte, error) {
	if err := p.check(ctx); err != nil {
		return [desktopProofSize]byte{}, err
	}
	select {
	case <-ctx.Done():
		return [desktopProofSize]byte{}, ctx.Err()
	case <-p.done:
		return [desktopProofSize]byte{}, ErrDesktopClosed
	case m := <-p.proof:
		return m, p.check(ctx)
	}
}

// Grant is receiver-only. It proves the controller applied the answer before
// running authorize (which may consume the broker's one-time SDP envelopes).
// authorize must recheck the receiving device's local policy for this attempt.
func (p *DesktopPeer) Grant(ctx context.Context, authorize func(context.Context) error) (err error) {
	if p.controller || authorize == nil || !p.grantStarted.CompareAndSwap(false, true) {
		return ErrDesktopNotAdmitted
	}
	defer func() {
		if err != nil {
			p.fail()
		}
	}()
	if err = p.waitOpen(ctx); err != nil {
		return err
	}
	if err = p.checkDirectPath(); err != nil {
		return err
	}
	var proof [desktopProofSize]byte
	proof[0] = desktopChallenge
	if _, err = rand.Read(proof[1:]); err != nil {
		return err
	}
	if err = p.control.Send(proof[:]); err != nil {
		return err
	}
	ack, err := p.readProof(ctx)
	if err != nil {
		return err
	}
	proof[0] = desktopAck
	if ack != proof {
		return errDesktopMessage
	}
	if err = p.checkDirectPath(); err != nil {
		return err
	}
	if err = authorize(ctx); err != nil {
		return err
	}
	if err = p.check(ctx); err != nil {
		return err
	}
	if err = p.checkDirectPath(); err != nil {
		return err
	}
	proof[0] = desktopGrant
	// Arm receipt before the controller can react to the grant. The receiver
	// still owns when the application and desktop resources start.
	p.granted.Store(true)
	return p.control.Send(proof[:])
}

func (p *DesktopPeer) WaitGrant(ctx context.Context) (err error) {
	if !p.controller || !p.grantStarted.CompareAndSwap(false, true) {
		return ErrDesktopNotAdmitted
	}
	defer func() {
		if err != nil {
			p.fail()
		}
	}()
	if err = p.waitOpen(ctx); err != nil {
		return err
	}
	proof, err := p.readProof(ctx)
	if err != nil {
		return err
	}
	if proof[0] != desktopChallenge {
		return errDesktopMessage
	}
	proof[0] = desktopAck
	if err = p.control.Send(proof[:]); err != nil {
		return err
	}
	grant, err := p.readProof(ctx)
	if err != nil {
		return err
	}
	proof[0] = desktopGrant
	if grant != proof {
		return errDesktopMessage
	}
	if err = p.checkDirectPath(); err != nil {
		return err
	}
	p.granted.Store(true)
	return nil
}

// Route observes the live ICE path. Pion may retain a nominated pair after
// connectivity is lost, even while DTLS is still connected. An observed
// route never grants access; strict mode also uses it to reject a relay.
func (p *DesktopPeer) Route() (ProbeResult, error) {
	if err := p.check(context.Background()); err != nil {
		return ProbeResult{}, err
	}
	t := p.pc.SCTP().Transport()
	if t.State() != webrtc.DTLSTransportStateConnected {
		return ProbeResult{}, ErrDesktopClosed
	}
	ice := t.ICETransport()
	current := func() bool {
		s := ice.State()
		return s == webrtc.ICETransportStateConnected || s == webrtc.ICETransportStateCompleted
	}
	if !current() {
		return ProbeResult{}, errDesktopRouteUnavailable
	}
	pair, err := ice.GetSelectedCandidatePair()
	if e := p.check(context.Background()); e != nil {
		return ProbeResult{}, e
	}
	if err != nil || pair == nil || pair.Local == nil || pair.Remote == nil || !current() {
		return ProbeResult{}, errDesktopRouteUnavailable
	}
	if p.directOnly && !desktopDirectPair(pair) {
		p.fail()
		return ProbeResult{}, ErrDesktopNonDirectPath
	}
	return classifyProbePair(pair, 0), nil
}

func (p *DesktopPeer) checkDirectPath() error {
	if !p.directOnly {
		return nil
	}
	_, err := p.Route()
	return err
}

func (p *DesktopPeer) allowed(ctx context.Context) error {
	if err := p.check(ctx); err != nil {
		return err
	}
	if !p.granted.Load() {
		return ErrDesktopNotAdmitted
	}
	return nil
}

func (p *DesktopPeer) receiveControl(m webrtc.DataChannelMessage) {
	if p.check(context.Background()) != nil {
		return
	}
	if m.IsString || len(m.Data) == 0 {
		p.fail()
		return
	}
	kind := m.Data[0]
	if kind != desktopControl {
		if len(m.Data) != desktopProofSize || (p.controller && kind != desktopChallenge && kind != desktopGrant) ||
			(!p.controller && (kind != desktopAck || !p.grantStarted.Load())) {
			p.fail()
			return
		}
		if kind == desktopGrant {
			// Ordered delivery: application messages may arrive immediately
			// behind this frame. ReadControl remains gated by nonce validation.
			p.grantSeen.Store(true)
		}
		select {
		case p.proof <- [desktopProofSize]byte(m.Data):
		default:
			p.fail()
		}
		return
	}
	if len(m.Data) < 5 || (!p.granted.Load() && !(p.controller && p.grantSeen.Load())) {
		p.fail()
		return
	}
	typ, body := binary.LittleEndian.Uint32(m.Data[1:5]), m.Data[5:]
	if len(m.Data) > desktopMaxControl {
		// Older senders used the LAN text limit on this channel. After
		// admission, discard only a well-framed legacy copy in place.
		// Never queue it, grow the envelope or accept malformed blobs.
		if typ == proto.CtrlClipText && desktopBlob(body, 1<<20) {
			return
		}
		p.fail()
		return
	}
	if !validDesktopMessage(!p.controller, typ, body) {
		p.fail()
		return
	}
	msg := DesktopMessage{Type: typ, Payload: append([]byte(nil), body...)}
	if !enqueueDesktopControl(context.Background(), p.done, p.messages, msg) {
		p.fail()
	}
}

func (p *DesktopPeer) WriteControl(ctx context.Context, typ uint32, body []byte) error {
	if !validDesktopMessage(p.controller, typ, body) {
		return errDesktopMessage
	}
	p.controlMu.Lock()
	defer p.controlMu.Unlock()
	if err := p.allowed(ctx); err != nil {
		return err
	}
	if err := p.awaitControlSpace(ctx, p.control.BufferedAmount, uint64(5+len(body))); err != nil {
		return err
	}
	b := make([]byte, 5+len(body))
	b[0] = desktopControl
	binary.LittleEndian.PutUint32(b[1:], typ)
	copy(b[5:], body)
	if err := p.control.Send(b); err != nil {
		p.fail()
		return err
	}
	return nil
}

func (p *DesktopPeer) ReadControl(ctx context.Context) (DesktopMessage, error) {
	if err := p.allowed(ctx); err != nil {
		return DesktopMessage{}, err
	}
	select {
	case m := <-p.messages:
		return m, p.check(ctx)
	case <-ctx.Done():
		return DesktopMessage{}, ctx.Err()
	case <-p.done:
		return DesktopMessage{}, ErrDesktopClosed
	}
}

func validDesktopMessage(fromController bool, typ uint32, b []byte) bool {
	if typ == proto.CtrlTerminalMux {
		if !desktopBlob(b, proto.MaxTerminalPacket) {
			return false
		}
		_, err := proto.ParseTerminalPacket(b[4:], fromController)
		return err == nil
	}
	if fromController {
		switch typ {
		case proto.CtrlPing, proto.CtrlKeyframe, proto.CtrlVideoAVC:
			return len(b) == 0
		case proto.CtrlAppWindowRequest:
			if !desktopBlob(b, proto.MaxAppWindowRequest) {
				return false
			}
			_, err := proto.ParseAppWindowRequest(b[4:])
			return err == nil
		case proto.CtrlSelectDisplay:
			return len(b) == 4
		case proto.CtrlClientInfo:
			return desktopBlob(b, 8192)
		case proto.CtrlStreamSize:
			_, err := proto.ParseStreamSizeRequest(b)
			return err == nil
		case proto.CtrlDisplaySwitch:
			return len(b) == 8
		case proto.CtrlQualityRequest:
			q, err := proto.ParseQualityChange(b)
			return err == nil && q.Kbps != 0
		case proto.CtrlQualitySettings:
			q, err := proto.ParseQualitySettings(b)
			return err == nil && q.Kbps != 0
		case proto.CtrlInputEvent:
			if len(b) != 20 {
				return false
			}
			switch binary.LittleEndian.Uint32(b) {
			case proto.InMouseAbs, proto.InMouseRel, proto.InMouseBtn, proto.InMouseWheel, proto.InKey:
				return true
			}
		case proto.CtrlClipText:
			return desktopBlob(b, proto.DesktopClipboardBytes)
		case proto.CtrlTextInput:
			return desktopBlob(b, proto.MaxTextInputBytes)
		case proto.CtrlSetMouseMode, proto.CtrlPrivacy, proto.CtrlSAS, proto.CtrlPowerAction:
			return len(b) == 4
		case proto.CtrlTerminalOpen, proto.CtrlTerminalResize, proto.CtrlPortMapClose:
			return desktopBlobExact(b, 8)
		case proto.CtrlTerminalClose:
			return desktopBlobExact(b, 0)
		case proto.CtrlPunchOffer:
			return desktopBlob(b, 512)
		case proto.CtrlTerminalInput:
			return desktopBlob(b, desktopToolChunk)
		case proto.CtrlPortMapOpen:
			return desktopBlob(b, 256)
		case proto.CtrlPortMapData:
			return desktopBlob(b, 4+desktopToolChunk)
		case proto.CtrlSvcData:
			return desktopBlob(b, desktopToolChunk)
		}
		return false
	}
	switch typ {
	case proto.CtrlPong:
		return len(b) == 0
	case proto.CtrlAppWindowPart:
		return proto.ValidAppWindowPart(b)
	case proto.CtrlHostInfo:
		return desktopBlob(b, 256)
	case proto.CtrlPeerInfo, proto.CtrlVideoCodecData:
		return desktopBlob(b, 8192)
	case proto.CtrlServerInfo:
		return len(b) == proto.ServerInfoSize && binary.LittleEndian.Uint64(b) == 0 // no advertised media ports
	case proto.CtrlDisplayList:
		if len(b) < 4 {
			return false
		}
		n := binary.LittleEndian.Uint32(b)
		return n > 0 && n <= 32 && len(b) == 4+int(n)*proto.DisplayDescSize
	case proto.CtrlDisplaySwitched:
		return len(b) == 24
	case proto.CtrlQualityResult:
		_, err := proto.ParseQualityChange(b)
		return err == nil
	case proto.CtrlQualityApplied:
		_, err := proto.ParseQualitySettings(b)
		return err == nil
	case proto.CtrlClipText:
		return desktopBlob(b, proto.DesktopClipboardBytes)
	case proto.CtrlPrivacyOK:
		return len(b) == 8
	case proto.CtrlSASResult, proto.CtrlPowerResult:
		return len(b) == 4
	case proto.CtrlPunchAnswer:
		return desktopBlob(b, 512)
	case proto.CtrlTerminalData:
		return desktopBlob(b, desktopToolChunk)
	case proto.CtrlTerminalClose:
		return desktopBlobExact(b, 0)
	case proto.CtrlPortMapData:
		return desktopBlob(b, 4+desktopToolChunk)
	case proto.CtrlPortMapClose, proto.CtrlPortMapResult:
		return desktopBlobExact(b, 8)
	case proto.CtrlSvcData:
		return desktopBlob(b, desktopToolChunk)
	}
	return false
}

func desktopBlob(b []byte, max int) bool {
	return len(b) >= 4 && len(b) <= 4+max && binary.LittleEndian.Uint32(b) == uint32(len(b)-4)
}

// desktopBlobExact matches a fixed-size payload; the tool messages that carry
// no variable data still travel with the blob prefix the LAN path needs.
func desktopBlobExact(b []byte, n int) bool {
	return len(b) == 4+n && binary.LittleEndian.Uint32(b) == uint32(n)
}

// WriteVideoFrame sends one Annex B access unit. The caller owns frame IDs
// (including gaps when a frame is dropped) so display switch barriers are not
// affected by transport packetization.
func (p *DesktopPeer) WriteVideoFrame(ctx context.Context, id uint16, frame []byte) error {
	if p.controller || len(frame) == 0 || len(frame) > desktopChunk*desktopMaxChunks {
		return errDesktopMessage
	}
	p.videoMu.Lock()
	defer p.videoMu.Unlock()
	if err := p.allowed(ctx); err != nil {
		return err
	}
	if p.video.BufferedAmount() > desktopMediaLimit {
		return ErrDesktopBackpressure
	}
	count := (len(frame) + desktopChunk - 1) / desktopChunk
	var b [10 + desktopChunk]byte
	binary.LittleEndian.PutUint16(b[:], proto.VideoMagic)
	binary.LittleEndian.PutUint16(b[2:], id)
	binary.LittleEndian.PutUint16(b[6:], uint16(count))
	for i := 0; i < count; i++ {
		if err := p.check(ctx); err != nil {
			return err
		}
		part := frame[i*desktopChunk : min(len(frame), (i+1)*desktopChunk)]
		binary.LittleEndian.PutUint16(b[4:], uint16(i))
		binary.LittleEndian.PutUint16(b[8:], uint16(len(part)))
		copy(b[10:], part)
		if err := p.video.Send(b[:10+len(part)]); err != nil {
			p.fail()
			return err
		}
	}
	return nil
}

func (p *DesktopPeer) WriteAudioPacket(ctx context.Context, b []byte) error {
	if p.controller || !validDesktopAudio(b) {
		return errDesktopMessage
	}
	p.audioMu.Lock()
	defer p.audioMu.Unlock()
	if err := p.allowed(ctx); err != nil {
		return err
	}
	if p.audio.BufferedAmount() > 16<<10 {
		return ErrDesktopBackpressure
	}
	if err := p.audio.Send(b); err != nil {
		p.fail()
		return err
	}
	return nil
}

func validDesktopAudio(b []byte) bool {
	return len(b) > 6 && len(b) <= 1500 && binary.LittleEndian.Uint16(b) == proto.AudioMagic &&
		int(binary.LittleEndian.Uint16(b[4:])) == len(b)-6
}

func validDesktopVideo(b []byte) bool {
	if len(b) <= 10 || len(b) > 10+desktopChunk || binary.LittleEndian.Uint16(b) != proto.VideoMagic {
		return false
	}
	frag, count, size := binary.LittleEndian.Uint16(b[4:]), binary.LittleEndian.Uint16(b[6:]), binary.LittleEndian.Uint16(b[8:])
	return count > 0 && count <= desktopMaxChunks && frag < count && int(size) == len(b)-10
}

func (p *DesktopPeer) receiveMedia(m webrtc.DataChannelMessage, video bool) {
	if !p.controller || !p.granted.Load() || m.IsString || p.check(context.Background()) != nil {
		return
	}
	packets := p.audioPackets
	if video {
		if !validDesktopVideo(m.Data) {
			return
		}
		packets = p.videoPackets
	} else if !validDesktopAudio(m.Data) {
		return
	}
	if len(packets) < cap(packets) {
		select {
		case packets <- append([]byte(nil), m.Data...):
		default:
		}
	}
}

func (p *DesktopPeer) ReadVideoFragment(ctx context.Context) ([]byte, error) {
	return p.readMedia(ctx, p.videoPackets)
}

func (p *DesktopPeer) ReadAudioPacket(ctx context.Context) ([]byte, error) {
	return p.readMedia(ctx, p.audioPackets)
}

func (p *DesktopPeer) readMedia(ctx context.Context, packets <-chan []byte) ([]byte, error) {
	if !p.controller {
		return nil, errDesktopMessage
	}
	if err := p.allowed(ctx); err != nil {
		return nil, err
	}
	select {
	case b := <-packets:
		return b, p.check(ctx)
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.done:
		return nil, ErrDesktopClosed
	}
}
