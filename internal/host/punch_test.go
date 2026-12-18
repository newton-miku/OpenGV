package host

import (
	"net/netip"
	"testing"

	"opengv/internal/nat"
)

func TestFormatParsePunchOfferRoundTrip(t *testing.T) {
	var token nat.ProbeKey
	for i := range token {
		token[i] = byte(i + 1)
	}
	stun := []string{"stun:203.0.113.7:3478", "stun:203.0.113.9:3479"}
	endpoints := []netip.AddrPort{
		netip.MustParseAddrPort("203.0.113.7:41000"),
		netip.MustParseAddrPort("192.168.1.9:41000"),
	}
	text := FormatPunchOffer(token, stun, endpoints)
	gotToken, gotSTUN, gotEndpoints, err := ParsePunchOffer(text)
	if err != nil {
		t.Fatal("无法解析本端报价")
	}
	if gotToken != token {
		t.Fatal("令牌不一致")
	}
	if len(gotSTUN) != 2 || gotSTUN[0] != stun[0] || gotSTUN[1] != stun[1] {
		t.Fatal("STUN 列表不一致")
	}
	if len(gotEndpoints) != 2 || gotEndpoints[0] != endpoints[0] || gotEndpoints[1] != endpoints[1] {
		t.Fatal("端点不一致")
	}
	// A controller with only a local mapping sends "-" and no servers.
	if _, gotSTUN, _, err := ParsePunchOffer(FormatPunchOffer(token, nil, endpoints)); err != nil || gotSTUN != nil {
		t.Fatalf("无 STUN 的报价应解析为 nil 列表：%v %v", gotSTUN, err)
	}
}

func TestParsePunchOfferRejectsMalformed(t *testing.T) {
	valid := FormatPunchOffer(nat.ProbeKey{1}, nil, []netip.AddrPort{netip.MustParseAddrPort("203.0.113.7:41000")})
	bad := []string{
		"",
		"v1",
		"v1 " + valid[3:],
		"v3 " + valid[3:],
		valid + " extra",
		"v2 zz - 203.0.113.7:41000",
		"v2 0102 - 203.0.113.7:41000",
		punchVersion + " " + valid[3:len(valid)-20] + " -",
	}
	for _, text := range bad {
		if _, _, _, err := ParsePunchOffer(text); err == nil {
			t.Fatal("应拒绝畸形或版本不匹配的报价")
		}
	}
}

func TestParsePunchAnswerRefusalAndEndpoints(t *testing.T) {
	if got := ParsePunchAnswer(FormatPunchAnswer(nil)); got != nil {
		t.Fatalf("拒绝应答应解析为 nil：%v", got)
	}
	for _, text := range []string{"", "v1 -", "v2", "v3 -", "v2 invalid", "v2 - extra"} {
		if got := ParsePunchAnswer(text); got != nil {
			t.Fatal("无效应答应解析为 nil")
		}
	}
	endpoints := []netip.AddrPort{netip.MustParseAddrPort("198.51.100.4:42000")}
	got := ParsePunchAnswer(FormatPunchAnswer(endpoints))
	if len(got) != 1 || got[0] != endpoints[0] {
		t.Fatal("应答端点不一致")
	}
	if got := ParsePunchAnswer("v1 " + nat.FormatPunchEndpoints(endpoints)); got != nil {
		t.Fatal("不能用旧版全链路应答协商媒体切换")
	}
	if got := ParsePunchAnswer(PunchMediaReady); got != nil {
		t.Fatal("能力声明不能作为打洞应答")
	}
}

func TestPunchOfferIsGatedByTheExplicitSwitch(t *testing.T) {
	EnablePunch(false)
	t.Cleanup(func() { EnablePunch(false) })
	s := &session{}
	// Off: even a malformed offer is ignored, so no peer can make the receiver
	// spend a STUN query without the operator turning the path on.
	if err := s.punchOffer("not an offer"); err != nil {
		t.Fatalf("关闭时不应处理报价：%v", err)
	}
	EnablePunch(true)
	if err := s.punchOffer("not an offer"); err == nil {
		t.Fatal("开启时畸形报价应报错")
	}
	offer := FormatPunchOffer(nat.ProbeKey{7}, nil, []netip.AddrPort{netip.MustParseAddrPort("203.0.113.7:41000")})
	if err := s.punchOffer(offer); err == nil {
		t.Fatal("没有可切换传输的会话应拒绝报价")
	}
}
