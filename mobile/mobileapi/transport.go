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
		switchSupported: v.SwitchSupported, activeDisplay: v.ActiveDisplay, displays: v.Displays,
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
