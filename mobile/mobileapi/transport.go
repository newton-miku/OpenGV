package mobileapi

import (
	"context"
	"errors"

	"opengv/internal/account"
	"opengv/internal/mobiledial"
	"opengv/internal/mobilelive"
	"opengv/internal/nat"
)

type sessionAdapter struct{ *mobilelive.Session }

func (s sessionAdapter) state() liveState {
	v := s.State()
	return liveState{
		epoch: v.Epoch, presented: v.Presented, inputEnabled: v.InputEnabled,
		switchSupported: v.SwitchSupported, activeDisplay: v.ActiveDisplay, textInputV1: v.TextInputV1, gameTag: v.GameTag, relativeMouse: v.RelativeMouse(), displays: v.Displays,
		videoRates: v.VideoRatesV1, captureFPS10: v.CaptureFPS10, encodeFPS10: v.EncodeFPS10,
		qualitySupported: v.QualitySupported, qualityPending: v.QualityPending,
		peerMaxFPS: v.PeerMaxFPS, peerHz: v.PeerHz,
		appliedKbps: v.AppliedKbps, appliedFPS: v.AppliedFPS, appliedColor: v.AppliedColor,
		requestedKbps: v.RequestedKbps, requestedFPS: v.RequestedFPS, requestedColor: v.RequestedColor,
		width: v.ReceivedW, height: v.ReceivedH,
	}
}

func (s sessionAdapter) nextFrame() *Frame {
	f := s.NextFrame()
	if f == nil {
		return nil
	}
	return &Frame{epoch: f.Epoch, pts: f.TimeUs, width: int64(f.Width), height: int64(f.Height), key: f.Key, data: f.Data, sps: f.SPS, pps: f.PPS}
}

// Audio and clipboard access is scoped to the presented epoch, exactly like
// input: a stale grant cannot turn on a microphone-path surface.
func (s sessionAdapter) audioState() audioView {
	v := s.Audio()
	return audioView{Enabled: v.Enabled, Ready: v.Ready, Muted: v.Muted, Rate: v.Rate,
		Channels: v.Channels, Blocks: v.Blocks, Dropped: v.Dropped, Queued: v.Queued}
}

func (s sessionAdapter) clipState() clipView {
	v := s.ClipboardSync()
	return clipView{Enabled: v.Enabled, Pending: v.Pending, Sent: v.Sent,
		Received: v.Received, Rejected: v.Rejected, Limit: v.Limit}
}

func (s sessionAdapter) setAudio(epoch int64, on bool) bool {
	if s.State().Epoch != epoch || !s.State().Presented {
		return false
	}
	return s.SetAudioEnabled(on)
}

func (s sessionAdapter) muteAudio(epoch int64, muted bool) bool {
	if s.State().Epoch != epoch || !s.State().Presented {
		return false
	}
	return s.SetAudioMuted(muted)
}

func (s sessionAdapter) nextAudio() []byte { return s.NextAudio() }

func (s sessionAdapter) setClipboard(epoch int64, on bool) bool {
	if s.State().Epoch != epoch || !s.State().Presented {
		return false
	}
	return s.SetClipboardSync(on)
}

func (s sessionAdapter) nextClipboard() string { return s.NextClipboard() }

func (s sessionAdapter) sendClipboard(epoch int64, text string) bool {
	if s.State().Epoch != epoch || !s.State().Presented {
		return false
	}
	return s.SendClipboard(text)
}

func (s sessionAdapter) SendText(epoch int64, text string) bool {
	if s.State().Epoch != epoch || !s.State().Presented {
		return false
	}
	return s.Session.SendText(epoch, text)
}

func productDial(ctx context.Context, api *account.Client, token, self, target, method, credential string, phase func(string), ready func(context.Context, liveStream) error) error {
	return mobiledial.Run(ctx, api, token, self, target, method, credential, phase, func(admitted context.Context, link *nat.DesktopPeer) error {
		s, err := mobilelive.Open(admitted, link)
		if err != nil {
			return err
		}
		return ready(admitted, sessionAdapter{s})
	})
}

// Never propagate signaling blobs, raw transport/HTTP errors, credentials or account tokens.
func failureMessage(err error) string {
	switch {
	case errors.Is(err, mobiledial.ErrDenied):
		return "对方已拒绝本次协助"
	case errors.Is(err, mobiledial.ErrExpired):
		return "请求已过期或对方已离线"
	case errors.Is(err, mobiledial.ErrRevoked):
		return "授权已撤销或无法继续验证"
	case errors.Is(err, mobiledial.ErrPeerClosed):
		return "对端已断开"
	case errors.Is(err, mobiledial.ErrICE):
		return "无法建立桌面网络连接，请检查网络与中继服务"
	case errors.Is(err, mobiledial.ErrInvalidRequest):
		return "连接参数无效"
	case errors.Is(err, account.ErrDesktopUnavailable):
		return "设备不可用或未开启远程协助"
	case errors.Is(err, account.ErrDesktopConflict):
		return "授权状态发生变化，请重新发起协助"
	case errors.Is(err, account.ErrBusy):
		return "请求过于频繁，请稍后重试"
	case errors.Is(err, account.ErrService):
		return "账户服务暂不可用"
	case errors.Is(err, context.DeadlineExceeded):
		return "等待对端超时"
	default:
		return "连接中断或媒体格式不受支持"
	}
}

// failureReason is the stable classification behind failureMessage. The UI picks
// its action from these codes, so a rejected or revoked grant is never offered a
// silent retry, and a transient transport failure is never shown as final.
func failureReason(err error) string {
	switch {
	case errors.Is(err, mobiledial.ErrDenied):
		return "denied"
	case errors.Is(err, mobiledial.ErrExpired):
		return "expired"
	case errors.Is(err, mobiledial.ErrRevoked):
		return "revoked"
	case errors.Is(err, mobiledial.ErrPeerClosed):
		return "interrupted"
	case errors.Is(err, mobiledial.ErrICE):
		return "network"
	case errors.Is(err, mobiledial.ErrInvalidRequest):
		return "invalid"
	case errors.Is(err, account.ErrDesktopUnavailable):
		return "unavailable"
	case errors.Is(err, account.ErrDesktopConflict):
		return "changed"
	case errors.Is(err, account.ErrBusy):
		return "busy"
	case errors.Is(err, account.ErrService):
		return "service"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	default:
		return "interrupted"
	}
}
