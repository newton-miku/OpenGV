package main

import (
	"errors"
	"flag"
	"io"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/pion/webrtc/v4"

	"opengv/internal/account"
	"opengv/internal/nat"
)

// The UI and its desktop-window child use the same validated configuration.
// Launchers pass it through the inherited pipe, not via process arguments.
type desktopICE struct {
	STUN, TURN, TURNUser, TURNPassword string
	STUNURLs                           []string `json:"stunUrls,omitempty"`
	LoopbackOnly, RelayOnly            bool
	DirectOnly                         bool `json:",omitempty"`
}

type desktopICEFlags struct {
	value        desktopICE
	passwordFile string
}

func registerDesktopICEFlags(fs *flag.FlagSet) *desktopICEFlags {
	f := new(desktopICEFlags)
	fs.StringVar(&f.value.STUN, "desktop-stun", "", "同账号公网会话的 STUN 地址（主机:端口）")
	fs.StringVar(&f.value.TURN, "desktop-turn", "", "同账号公网会话的 UDP TURN 地址（主机:端口）")
	fs.StringVar(&f.value.TURNUser, "desktop-turn-user", "", "本机使用的 TURN 用户名")
	fs.StringVar(&f.passwordFile, "desktop-turn-password-file", "", "本机 TURN 密码文件路径")
	fs.BoolVar(&f.value.DirectOnly, "desktop-direct-only", false, "公网远控两端仅直连（使用服务器下发的 STUN，不使用 TURN）")
	fs.BoolVar(&f.value.RelayOnly, "desktop-relay-only", false, "仅用 TURN 验证公网中继链路")
	fs.BoolVar(&f.value.LoopbackOnly, "desktop-dev-loopback", false, "只使用数字回环 ICE 地址（本机开发测试）")
	return f
}

func (f *desktopICEFlags) read() (desktopICE, error) {
	value := f.value
	if value.DirectOnly && f.passwordFile != "" {
		return desktopICE{}, errors.New("仅直连模式不接受手工 ICE 配置")
	}
	if f.passwordFile != "" {
		info, err := os.Stat(f.passwordFile)
		if err != nil || !info.Mode().IsRegular() {
			return desktopICE{}, errors.New("TURN 密码路径须指向普通文件")
		}
		file, err := os.Open(f.passwordFile)
		if err != nil {
			return desktopICE{}, errors.New("读取 TURN 密码文件失败")
		}
		defer file.Close()
		raw, err := io.ReadAll(io.LimitReader(file, 515))
		defer clear(raw)
		if err != nil || len(raw) > 514 {
			return desktopICE{}, errors.New("TURN 密码文件应为一行，最多 512 字节（不含行尾）")
		}
		value.TURNPassword = strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	}
	if _, err := value.initialOptions(); err != nil {
		return desktopICE{}, err
	}
	return value, nil
}

func desktopICEAddress(s string, loopback bool) bool {
	if s == "" {
		return true
	}
	host, port, err := net.SplitHostPort(s)
	if err != nil || host == "" || len(host) > 253 || port == "" {
		return false
	}
	for i := range len(port) {
		if port[i] < '0' || port[i] > '9' {
			return false
		}
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Zone() == "" && (ip.IsLoopback() || (!loopback && ip.IsGlobalUnicast() && !ip.IsLinkLocalUnicast()))
	}
	if loopback || strings.ContainsAny(s, "[]") {
		return false
	}
	for _, label := range strings.Split(strings.TrimSuffix(host, "."), ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := range len(label) {
			b := label[i]
			if !(b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '-') {
				return false
			}
		}
	}
	return true
}

func validTURNCredential(s string, maxLen int) bool {
	return len(s) > 0 && len(s) <= maxLen && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

func (c desktopICE) hasManualICE() bool {
	return c.STUN != "" || len(c.STUNURLs) != 0 || c.hasTURN()
}

func (c desktopICE) hasTURN() bool {
	return c.TURN != "" || c.TURNUser != "" || c.TURNPassword != ""
}

// Startup can defer ICE resolution to the broker. DirectOnly is a control
// policy: it does not change the bootstrap options used by other features.
func (c desktopICE) initialOptions() (nat.ProbeOptions, error) {
	if c.DirectOnly {
		if c.LoopbackOnly || c.RelayOnly || c.hasManualICE() {
			return nat.ProbeOptions{}, errors.New("仅直连模式不能与仅中继、回环测试或手工 ICE 配置同时使用")
		}
		return nat.ProbeOptions{}, nil
	}
	if !c.LoopbackOnly && c.TURN == "" && c.TURNUser == "" && c.TURNPassword == "" {
		c.RelayOnly = false
	}
	return c.options()
}

// stunURLs is evaluated after broker/guest resolution, in the receiving UI or in
// the sending session child. One unavailable server is not a prerequisite for another.
func (c desktopICE) stunURLs() ([]string, error) {
	if c.RelayOnly {
		return nil, nil
	}
	var urls []string
	if c.STUN != "" {
		urls = append(urls, "stun:"+c.STUN)
	}
	if c.LoopbackOnly {
		return urls, nil
	}
	if !account.ValidSTUNURLs(c.STUNURLs) {
		return nil, errors.New("服务器 STUN 列表无效")
	}
	for _, url := range c.STUNURLs {
		addr, ok := strings.CutPrefix(url, "stun:")
		if !ok || addr == "" || !desktopICEAddress(addr, false) {
			return nil, errors.New("附加 STUN 地址必须为 stun:主机:端口")
		}
		if !slices.Contains(urls, url) {
			urls = append(urls, url)
		}
	}
	return urls, nil
}

func (c desktopICE) options() (nat.ProbeOptions, error) {
	var out nat.ProbeOptions
	if c.DirectOnly && (c.LoopbackOnly || c.RelayOnly || c.hasTURN()) {
		return out, errors.New("仅直连模式只接受服务端 STUN 配置")
	}
	if !desktopICEAddress(c.STUN, c.LoopbackOnly) || !desktopICEAddress(c.TURN, c.LoopbackOnly) {
		return out, errors.New("STUN/TURN 地址必须为主机:端口；回环测试只能使用数字回环地址")
	}
	if c.TURN == "" {
		if c.TURNUser != "" || c.TURNPassword != "" || c.RelayOnly {
			return out, errors.New("配置 TURN 凭据或仅中继模式前，请先设置 TURN 地址")
		}
	} else if !validTURNCredential(c.TURNUser, 256) || !validTURNCredential(c.TURNPassword, 512) {
		return out, errors.New("TURN 需要有效的用户名和本机密码文件")
	}
	out = nat.ProbeOptions{LoopbackOnly: c.LoopbackOnly, RelayOnly: c.RelayOnly, DirectOnly: c.DirectOnly}
	urls, err := c.stunURLs()
	if err != nil {
		return nat.ProbeOptions{}, err
	}
	if c.DirectOnly && len(urls) == 0 {
		return nat.ProbeOptions{}, errors.New("服务器尚未下发仅直连所需的 STUN 地址")
	}
	if len(urls) != 0 {
		out.ICEServers = append(out.ICEServers, webrtc.ICEServer{URLs: urls})
	}
	if c.TURN != "" {
		out.ICEServers = append(out.ICEServers, webrtc.ICEServer{
			URLs: []string{"turn:" + c.TURN + "?transport=udp"}, Username: c.TURNUser, Credential: c.TURNPassword,
		})
	}
	return out, nil
}
