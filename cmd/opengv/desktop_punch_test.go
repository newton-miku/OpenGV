package main

import (
	"context"
	"strings"
	"testing"

	"github.com/pion/webrtc/v4"

	"opengv/internal/host"
	"opengv/internal/nat"
)

func TestStunServersFromKeepsOnlySTUN(t *testing.T) {
	options := nat.ProbeOptions{ICEServers: []webrtc.ICEServer{
		{URLs: []string{"stun:203.0.113.7:3478", "turn:203.0.113.7:3478"}},
		{URLs: []string{"stuns:203.0.113.9:5349"}},
	}}
	got := stunServersFrom(options)
	want := []string{"stun:203.0.113.7:3478", "stuns:203.0.113.9:5349"}
	if len(got) != len(want) {
		t.Fatalf("STUN 列表：%v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("STUN 列表第 %d 项：%q != %q", i, got[i], want[i])
		}
	}
	if len(stunServersFrom(nat.ProbeOptions{})) != 0 {
		t.Fatal("没有 ICE 服务器时不应给出 STUN 地址")
	}
}

func TestDesktopPunchStartWithoutSTUNStaysOnICE(t *testing.T) {
	p := newDesktopPunch(nil)
	sent := false
	p.start(context.Background(), nil, func(uint32, []byte) error {
		sent = true
		return nil
	})
	if sent {
		t.Fatal("没有映射时不应发送报价")
	}
	if status := p.Status(); !strings.Contains(status, "STUN 映射失败") {
		t.Fatalf("状态应说明留在 ICE：%q", status)
	}
}

func TestDesktopPunchAnswerRefusalKeepsICE(t *testing.T) {
	p := newDesktopPunch(nil)
	p.answer(context.Background(), host.FormatPunchAnswer(nil))
	if status := p.Status(); !strings.Contains(status, "对端未接受") {
		t.Fatalf("拒绝应答应说明留在 ICE：%q", status)
	}
	p.answer(context.Background(), "v1 203.0.113.7:41000")
	if status := p.Status(); !strings.Contains(status, "没有可用映射") {
		t.Fatalf("缺少本端映射时应留在 ICE：%q", status)
	}
}
