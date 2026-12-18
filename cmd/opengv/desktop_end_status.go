package main

import (
	"errors"
	"fmt"

	"opengv/internal/nat"
)

const (
	sessionEndICEConfigFailed   sessionEndReason = "ice_config_failed"
	sessionEndICESetupFailed    sessionEndReason = "ice_setup_failed"
	sessionEndICENoCandidates   sessionEndReason = "ice_no_candidates"
	sessionEndICEPolicyMismatch sessionEndReason = "ice_policy_mismatch"
	sessionEndICENonDirect      sessionEndReason = "ice_not_direct"
	sessionEndICENoReflexive    sessionEndReason = "ice_no_reflexive"
	sessionEndMediaSetupFailed  sessionEndReason = "media_setup_failed"
)

// A fixed category is the only pre-render diagnosis that crosses the local
// child pipe. More detailed causes remain in the child log.
func (r sessionEndReason) notice() string {
	switch r {
	case sessionEndICEConfigFailed:
		return "未能获取服务器公网连接配置，请检查服务状态后重试。"
	case sessionEndICESetupFailed:
		return "公网连接协商未完成，请检查双方网络和被控端状态。"
	case sessionEndICENoCandidates:
		return "本机未收集到公网连接所需的网络地址，请检查网络或中继服务后重试。"
	case sessionEndICEPolicyMismatch:
		return "双方的公网连接模式不一致。测试仅直连时，请两端都启用该模式。"
	case sessionEndICENonDirect:
		return "本次会话要求 UDP 直连，未选中符合要求的网络路径。"
	case sessionEndICENoReflexive:
		return "仅直连未成功。本机未获得反射地址，请检查网络或在两端退出后用默认模式重试。"
	case sessionEndMediaSetupFailed:
		return "公网链路已建立，但桌面媒体协商未完成，请检查被控端的屏幕采集。"
	case sessionEndFirstFrameTimeout:
		return errDesktopFirstFrameTimeout.Error()
	default:
		return ""
	}
}

// directSetupReason refines a failed direct setup with the candidates this
// host actually signed. A host-only inventory means no public mapping was
// observed locally; it does not prove why the peer did not answer, so the
// wording stays a local diagnosis rather than a NAT verdict.
func directSetupReason(directOnly bool, set nat.LocalCandidateSet) sessionEndReason {
	if directOnly && set.Host > 0 && set.Reflexive() == 0 {
		return sessionEndICENoReflexive
	}
	return sessionEndICESetupFailed
}

// desktopICESetupFailure must be used where only transport setup failed. A
// local decision or broker conflict keeps its own error.
// The cause keeps candidate counts for the child log; the visible notice stays
// one fixed category. Counts carry no addresses.
func desktopICESetupFailure(peer nat.DesktopLink, cause error) error {
	set := peer.LocalCandidates()
	detail := fmt.Errorf("%w; 本机候选 host=%d srflx=%d prflx=%d relay=%d ipv4=%d ipv6=%d",
		cause, set.Host, set.ServerReflexive, set.PeerReflexive, set.Relay, set.IPv4, set.IPv6)
	return &desktopSetupFailure{directSetupReason(peer.DirectOnly(), set), detail}
}

type desktopSetupFailure struct {
	reason sessionEndReason
	cause  error
}

func (e *desktopSetupFailure) Error() string { return e.cause.Error() }
func (e *desktopSetupFailure) Unwrap() error { return e.cause }

func desktopEndBeforeRender(err error) sessionEndReason {
	if errors.Is(err, errDesktopFirstFrameTimeout) {
		return sessionEndFirstFrameTimeout
	}
	if errors.Is(err, nat.ErrDesktopNoCandidates) {
		return sessionEndICENoCandidates
	}
	if errors.Is(err, nat.ErrDesktopICEPolicyMismatch) {
		return sessionEndICEPolicyMismatch
	}
	if errors.Is(err, nat.ErrDesktopNonDirectPath) {
		return sessionEndICENonDirect
	}
	var failure *desktopSetupFailure
	if errors.As(err, &failure) {
		return failure.reason
	}
	return ""
}
