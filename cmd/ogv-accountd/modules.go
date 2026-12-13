package main

import (
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"strconv"
	"strings"

	"opengv/internal/account"
	"opengv/internal/invitesignal"
	"opengv/internal/turnrelay"
)

type modules struct {
	relay       turnrelay.Config
	invite      invitesignal.Config
	hostKeyFile string
}

func moduleFlags(f *flag.FlagSet) *modules {
	m := modules{relay: turnrelay.Defaults(), invite: invitesignal.Defaults()}
	c := &m.relay
	f.StringVar(&c.Listen, "turn-listen", "", "启用内置 UDP TURN，指定 IPv4:端口")
	f.StringVar(&c.PublicIP, "turn-public-ip", "", "内置 TURN 公网 IPv4")
	f.IntVar(&c.MinPort, "turn-min-port", c.MinPort, "UDP 中继起始端口")
	f.IntVar(&c.MaxPort, "turn-max-port", c.MaxPort, "UDP 中继结束端口")
	f.IntVar(&c.TotalBPS, "turn-total-bps", c.TotalBPS, "媒体总出口 B/s")
	f.IntVar(&c.MaxAllocations, "turn-max-allocations", c.MaxAllocations, "服务器分配总数上限")
	f.IntVar(&c.PerUser, "turn-per-user", c.PerUser, "每账号或邀请凭证分配上限")
	f.IntVar(&c.PerIP, "turn-per-ip", c.PerIP, "每来源 IP 分配上限")
	f.StringVar(&m.invite.SignalHost, "invite-host", "", "启用同端口邀请信令，指定精确 HTTP Host")
	f.StringVar(&m.invite.ViewerOrigin, "invite-origin", "", "邀请网页的精确 Origin")
	f.StringVar(&m.hostKeyFile, "invite-host-key-file", "", "独立的邀请宿主授权文件")
	f.BoolVar(&m.invite.CompactInvites, "invite-compact", false, "启用新版网页短邀请")
	f.Func("invite-stun-url", "邀请 STUN URL（可重复）", func(v string) error { m.invite.STUNURLs = append(m.invite.STUNURLs, v); return nil })
	f.Func("invite-turn-url", "邀请 TURN URL（可重复；需要宿主授权）", func(v string) error { m.invite.TURNURLs = append(m.invite.TURNURLs, v); return nil })
	return &m
}

func (m *modules) validate(f *flag.FlagSet, bps *string, explicit bool) error {
	var relay, invite bool
	f.Visit(func(v *flag.Flag) {
		explicit = explicit || v.Name == "max-bps"
		relay = relay || strings.HasPrefix(v.Name, "turn-") && v.Name != "turn-secret-file"
		invite = invite || strings.HasPrefix(v.Name, "invite-")
	})
	if invite && (m.invite.SignalHost == "" || m.invite.ViewerOrigin == "") {
		return errors.New("邀请信令需要 --invite-host 和 --invite-origin")
	}
	if relay {
		if !explicit {
			*bps = strconv.Itoa(m.relay.UserBPS)
		}
		n, err := strconv.Atoi(*bps)
		if err != nil || n <= 0 {
			return errors.New("内置 TURN 必须设置有效的 --max-bps，不能为 0")
		}
		m.relay.UserBPS = n
		return m.relay.Validate()
	}
	return nil
}

func (m modules) start(db *account.Server, secret []byte) (http.Handler, func(), error) {
	var handler http.Handler = db
	var broker *invitesignal.Broker
	var relay *turnrelay.Server
	closeAll := func() {
		if broker != nil {
			broker.Close()
		}
		if relay != nil {
			_ = relay.Close()
		}
	}
	if m.invite.SignalHost != "" {
		if m.hostKeyFile != "" {
			key, err := readSecretFile(m.hostKeyFile, 43, 43)
			if err != nil {
				return nil, nil, err
			}
			m.invite.HostKey = key
		}
		if len(m.invite.TURNURLs) > 0 {
			m.invite.TURNSecret = secret
		}
		var err error
		broker, err = invitesignal.New(m.invite)
		if err != nil {
			return nil, nil, err
		}
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/host", "/v1/viewer":
				broker.ServeHTTP(w, r)
			default:
				db.ServeHTTP(w, r)
			}
		})
	}
	if m.relay.Listen != "" {
		var err error
		relay, err = turnrelay.Start(m.relay, secret, db.TURNEnabled)
		if err != nil {
			closeAll()
			return nil, nil, err
		}
		db.HandleRelayStats(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(relay.Snapshot())
		}))
	}
	return handler, closeAll, nil
}
