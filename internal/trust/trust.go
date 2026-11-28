// trust.go —— 记住设备（被控端信任列表）：按对端 IP 持久化，命中后跳过人工确认。
package trust

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

type store struct {
	IPs     []string `json:"ips"`
	Devices []string `json:"devices,omitempty"`
}

var (
	mu     sync.Mutex
	ips    map[string]bool
	loaded bool
)

func filePath() string {
	dir := os.Getenv("APPDATA")
	if dir == "" {
		dir = "."
	}
	return filepath.Join(dir, "OpenGV", "trusted.json")
}

func load() {
	if loaded {
		return
	}
	loaded = true
	ips = map[string]bool{}
	b, err := os.ReadFile(filePath())
	if err != nil {
		return
	}
	var s store
	if json.Unmarshal(b, &s) != nil {
		return
	}
	for _, ip := range s.IPs {
		ips[ip] = true
	}
}

func saveLocked() {
	s := store{}
	for ip := range ips {
		s.IPs = append(s.IPs, ip)
	}
	b, err := json.MarshalIndent(&s, "", "  ")
	if err != nil {
		return
	}
	p := filePath()
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	tmp := p + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		_ = os.Rename(tmp, p)
	}
}

// IsTrusted 报告该 IP 是否已被「记住此设备」信任。
func IsTrusted(ip string) bool {
	mu.Lock()
	defer mu.Unlock()
	load()
	return ips[ip]
}

// Add 记录信任并落盘。
func Add(ip string) {
	mu.Lock()
	defer mu.Unlock()
	load()
	if ips[ip] {
		return
	}
	ips[ip] = true
	saveLocked()
}

// Remove 撤销信任。
func Remove(ip string) {
	mu.Lock()
	defer mu.Unlock()
	load()
	if ips[ip] {
		delete(ips, ip)
		saveLocked()
	}
}
