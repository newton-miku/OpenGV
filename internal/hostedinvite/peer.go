package hostedinvite

import (
	"context"
	"io"
	"maps"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/logging"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

func rtcSettings(loop bool) webrtc.SettingEngine {
	var s webrtc.SettingEngine
	logs := logging.NewDefaultLoggerFactory()
	logs.Writer = io.Discard
	s.LoggerFactory = logs
	s.SetICETimeouts(5*time.Second, 10*time.Second, 2*time.Second)
	s.SetSTUNGatherTimeout(5 * time.Second)
	s.SetSCTPMaxMessageSize(maxInput)
	s.SetSCTPMaxReceiveBufferSize(64 << 10)
	if loop {
		exact := func(ip net.IP) bool { return ip.Equal(net.IPv4(127, 0, 0, 1)) }
		s.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
		s.SetIncludeLoopbackCandidate(true)
		s.SetIPFilter(exact)
		s.SetRemoteIPFilter(exact)
		s.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	}
	return s
}

// WriteSample can report nil before a track is bound and the SRTP writer can
// return (0,nil) until keys are ready. Count at the writer, not at WriteSample.
type measuredTrack struct {
	*webrtc.TrackLocalStaticSample
	packets, skipped atomic.Uint64
}
type binding struct {
	webrtc.TrackLocalContext
	writer webrtc.TrackLocalWriter
}

func (b binding) WriteStream() webrtc.TrackLocalWriter { return b.writer }

type countedWriter struct {
	webrtc.TrackLocalWriter
	track *measuredTrack
}

func (w countedWriter) WriteRTP(h *rtp.Header, payload []byte) (int, error) {
	n, err := w.TrackLocalWriter.WriteRTP(h, payload)
	if err == nil && n > 0 {
		w.track.packets.Add(1)
	} else {
		w.track.skipped.Add(1)
	}
	return n, err
}
func (t *measuredTrack) Bind(c webrtc.TrackLocalContext) (webrtc.RTPCodecParameters, error) {
	return t.TrackLocalStaticSample.Bind(binding{c, countedWriter{c.WriteStream(), t}})
}

type peerConn struct {
	pc                         *webrtc.PeerConnection
	track                      *measuredTrack
	sender                     *webrtc.RTPSender
	gate                       *inputGate
	media                      Media
	ctx                        context.Context
	cancel                     context.CancelCauseFunc
	connected, channel, first  chan struct{}
	connectedOnce, channelOnce sync.Once
	accepted, live             atomic.Bool
	published                  bool // serialized by native Pump, which is the only frame producer
	duration                   time.Duration
	feedback                   sync.WaitGroup
	reqMu                      sync.Mutex
	lastRequest                time.Time
}

func newPeer(ctx context.Context, cancel context.CancelCauseFunc, m Media, g *inputGate, codec webrtc.RTPCodecParameters, servers []webrtc.ICEServer, loop bool) (*peerConn, error) {
	engine := &webrtc.MediaEngine{}
	if engine.RegisterCodec(codec, webrtc.RTPCodecTypeVideo) != nil {
		return nil, errRTC
	}
	api := webrtc.NewAPI(webrtc.WithMediaEngine(engine), webrtc.WithSettingEngine(rtcSettings(loop)))
	pc, err := api.NewPeerConnection(webrtc.Configuration{ICEServers: servers, BundlePolicy: webrtc.BundlePolicyMaxBundle, RTCPMuxPolicy: webrtc.RTCPMuxPolicyRequire})
	if err != nil {
		return nil, errRTC
	}
	p := &peerConn{pc: pc, gate: g, ctx: ctx, cancel: cancel, media: m, connected: make(chan struct{}), channel: make(chan struct{}), first: make(chan struct{}), duration: time.Second / time.Duration(m.Info().FPS)}
	tr, err := webrtc.NewTrackLocalStaticSample(codec.RTPCodecCapability, "video", "assist")
	if err != nil {
		pc.Close()
		return nil, errRTC
	}
	p.track = &measuredTrack{TrackLocalStaticSample: tr}
	tx, err := pc.AddTransceiverFromTrack(p.track, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly})
	if err != nil || tx.SetCodecPreferences([]webrtc.RTPCodecParameters{codec}) != nil {
		pc.Close()
		return nil, errRTC
	}
	p.sender = tx.Sender()
	pc.OnTrack(func(*webrtc.TrackRemote, *webrtc.RTPReceiver) { cancel(errInvalid) })
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		switch state {
		case webrtc.PeerConnectionStateConnected:
			p.connectedOnce.Do(func() { close(p.connected) })
		case webrtc.PeerConnectionStateDisconnected, webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
			cancel(errRTC)
		}
	})
	pc.OnDataChannel(p.dataChannel)
	return p, nil
}

func (p *peerConn) dataChannel(dc *webrtc.DataChannel) {
	if !p.accepted.CompareAndSwap(false, true) || dc.Label() != "ogv-input-v1" || dc.Protocol() != "" || dc.Negotiated() || !dc.Ordered() || dc.MaxPacketLifeTime() != nil || dc.MaxRetransmits() != nil {
		p.cancel(errInvalid)
		return
	}
	dc.OnError(func(error) { p.cancel(errRTC) })
	dc.OnClose(func() { p.cancel(errRTC) })
	dc.OnMessage(func(msg webrtc.DataChannelMessage) {
		if err := p.gate.message(msg.IsString, msg.Data); err != nil {
			p.cancel(err)
		}
	})
	dc.OnOpen(func() { p.channelOnce.Do(func() { close(p.channel) }) })
}

func (p *peerConn) answer(ctx context.Context, offer string, codec webrtc.RTPCodecParameters) (string, error) {
	if ctx.Err() != nil {
		return "", context.Cause(ctx)
	}
	if p.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer}) != nil {
		return "", errInvalid
	}
	// SetRemoteDescription can replace transceiver preferences with remote
	// fmtp. Reapply our validated, local sendonly configuration, without
	// modifying the authenticated offer or munging the generated answer.
	tx := p.pc.GetTransceivers()
	if len(tx) != 1 || tx[0].SetCodecPreferences([]webrtc.RTPCodecParameters{codec}) != nil {
		return "", errRTC
	}
	answer, err := p.pc.CreateAnswer(nil)
	if err != nil {
		return "", errRTC
	}
	complete := webrtc.GatheringCompletePromise(p.pc)
	if p.pc.SetLocalDescription(answer) != nil {
		return "", errRTC
	}
	select {
	case <-ctx.Done():
		return "", context.Cause(ctx)
	case <-complete:
	}
	desc := p.pc.LocalDescription()
	if desc == nil || len(desc.SDP) > maxSDP || !answerOK(desc.SDP, codec) {
		return "", errRTC
	}
	p.feedback.Add(1)
	go p.readRTCP()
	return desc.SDP, nil
}

// Reject a generated answer with a disabled section, multiple negotiable
// payloads, or a direction other than sendonly, rather than sending it anyway.
func answerOK(raw string, codec webrtc.RTPCodecParameters) bool {
	var d sdp.SessionDescription
	if d.UnmarshalString(raw) != nil || len(d.MediaDescriptions) != 2 {
		return false
	}
	var video, data bool
	for _, m := range d.MediaDescriptions {
		if m.MediaName.Port.Value == 0 {
			return false
		}
		switch m.MediaName.Media {
		case "video":
			v, n := attr(m.Attributes, "sendonly")
			if video || n != 1 || v != "" || len(m.MediaName.Formats) != 1 || m.MediaName.Formats[0] != payloadString(codec.PayloadType) {
				return false
			}
			pt := m.MediaName.Formats[0]
			rtp, nr := attr(m.Attributes, "rtpmap")
			format, nf := attr(m.Attributes, "fmtp")
			text, present := strings.CutPrefix(format, pt+" ")
			f, ok := fmtParams(text)
			want, valid := fmtParams(codec.SDPFmtpLine)
			if nr != 1 || !strings.EqualFold(rtp, pt+" H264/90000") || nf != 1 || !present || !ok || !valid || !maps.Equal(f, want) {
				return false
			}
			video = true
		case "application":
			if data {
				return false
			}
			data = true
		default:
			return false
		}
	}
	return video && data
}

func (p *peerConn) requestIDR() error {
	p.reqMu.Lock()
	defer p.reqMu.Unlock()
	if p.ctx.Err() != nil {
		return errClosed
	}
	now := time.Now()
	if now.Sub(p.lastRequest) < 500*time.Millisecond {
		return nil
	}
	p.lastRequest = now
	if p.media.RequestKeyframe() != nil {
		return errMedia
	}
	return nil
}

func (p *peerConn) readRTCP() {
	defer p.feedback.Done()
	for p.ctx.Err() == nil {
		pkts, _, err := p.sender.ReadRTCP()
		if err != nil {
			p.cancel(errRTC)
			return
		}
		for _, pkt := range pkts {
			switch pkt.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				if e := p.requestIDR(); e != nil {
					p.cancel(e)
					return
				}
			}
		}
	}
}

func (p *peerConn) frame(key bool, au []byte) error {
	if p.ctx.Err() != nil {
		return errClosed
	}
	if !p.live.Load() || (!p.published && !key) {
		return nil
	}
	before, drop := p.track.packets.Load(), p.track.skipped.Load()
	if p.track.WriteSample(media.Sample{Data: au, Duration: p.duration}) != nil {
		return errRTC
	}
	if p.track.packets.Load() == before || p.track.skipped.Load() != drop {
		if p.published {
			return errRTC
		}
		return nil
	}
	if !p.published && key {
		p.published = true
		p.gate.idrWritten()
		close(p.first)
	}
	return nil
}

func (p *peerConn) close() { p.live.Store(false); _ = p.pc.GracefulClose(); p.feedback.Wait() }
