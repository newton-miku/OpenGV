// Package ident 提供设备身份（设备ID / 设备名 / 系统版本）。
// 对应 UU 远程账号体系里的本机身份：设备ID 首次运行生成并持久化，
// 握手时双方互换 PeerInfo，驱动连接信息面板与免密信任。
package ident

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// AppVersion 是当前软件版本号（UU 连接信息里展示双方版本）。
// Desktop builds may replace it once at entry, before starting any workers.
var AppVersion = "0.4.6"

// Info 是本机持久身份：首次运行生成 device.json，之后保持不变。
type Info struct {
	DeviceID   string `json:"deviceId"`
	DeviceName string `json:"deviceName"`
	CreatedAt  int64  `json:"createdAt"`
}

// PeerInfo 是握手时双方互换的信息（连接信息面板的数据源）。
type PeerInfo struct {
	DeviceID        string `json:"deviceId"`
	DeviceName      string `json:"deviceName"`
	Version         string `json:"version"`
	OS              string `json:"os"`
	Encoder         string `json:"encoder,omitempty"`
	Transport       string `json:"transport,omitempty"`
	Encryption      string `json:"encryption,omitempty"`
	VideoRepairV1   bool   `json:"videoRepairV1,omitempty"` // bounded retransmission, LAN control only
	StreamSizeV1    bool   `json:"streamSizeV1,omitempty"`
	DisplaySwitchV1 bool   `json:"displaySwitchV1,omitempty"`
	// Host-local completion times, not RTT. Omitted without enough samples.
	VideoWriteP95US   uint32 `json:"videoWriteP95Us,omitempty"`
	CaptureWriteP95US uint32 `json:"captureWriteP95Us,omitempty"`
	CaptureFPS10      uint32 `json:"captureFPS10,omitempty"`
	EncodeFPS10       uint32 `json:"encodeFPS10,omitempty"`
	VideoRatesV1      bool   `json:"videoRatesV1,omitempty"`
	DesktopCodecsV1   uint8  `json:"desktopCodecsV1,omitempty"`
	PublicVideoV1     bool   `json:"publicVideoV1,omitempty"` // host offers codec negotiation and a last-write watermark
	TextInputV1       bool   `json:"textInputV1,omitempty"`
	// Receive preference only. Absence keeps the legacy TCP image behavior.
	ClipboardTextOnly bool   `json:"clipboardTextOnly,omitempty"`
	GameLayoutV1      bool   `json:"gameLayoutV1,omitempty"`
	SmartMouseV1      bool   `json:"smartMouseV1,omitempty"`
	GameTag           string `json:"gameTag,omitempty"`
	// Zero means a free pointer; positive values are one-based display slots.
	RelativeDisplay  uint32 `json:"relativeDisplay,omitempty"`
	TerminalMuxV1    bool   `json:"terminalMuxV1,omitempty"`
	AppWindowPartsV1 bool   `json:"appWindowPartsV1,omitempty"` // ICE replies require bounded, ordered chunks
	AppWindowsV1     bool   `json:"appWindowsV1,omitempty"`
	LimitedAssist    bool   `json:"limitedAssist,omitempty"` // LAN receiver: no desktop tools or clipboard
	MediaBindingV1   bool   `json:"mediaBindingV1,omitempty"`
	Invite1080p60    bool   `json:"invite1080p60,omitempty"` // only consumed by the private invite host
	QualityControlV1 bool   `json:"qualityControlV1,omitempty"`
	// QualitySettingsV1 adds frame rate and color to the bitrate request.
	QualitySettingsV1 bool `json:"qualitySettingsV1,omitempty"`
	// RelayMaxKbps is the broker policy, not observed throughput or evidence of a relay route.
	RelayMaxKbps     uint32 `json:"relayMaxKbps,omitempty"`
	ActiveVideoKbps  uint32 `json:"activeVideoKbps,omitempty"`  // confirmed encoder target, not measured traffic
	ActiveVideoFPS   uint32 `json:"activeVideoFps,omitempty"`   // configured cadence, not rendered frames/s
	DisplayRefreshHz uint32 `json:"displayRefreshHz,omitempty"` // current selected output mode, not measured FPS

	// Last applied or restored V1 switch and its actual one-based capture slot.
	DisplaySwitchID uint32 `json:"displaySwitchId,omitempty"`
	CaptureDisplay  uint32 `json:"captureDisplay,omitempty"`

	// MaxQualityFPS is the highest cadence this host accepts. A host built
	// before 4K240 leaves it absent and still enforces the original 144 FPS
	// ceiling, so a controller must not send more than that without it.
	MaxQualityFPS uint32 `json:"maxQualityFps,omitempty"`

	// VideoTailV1 is the last fully written control video frame ID + 1
	// (1..65536; zero means unknown). It does not imply peer receipt.
	VideoTailV1 uint32 `json:"videoTailV1,omitempty"`
}

var (
	once sync.Once
	cur  *Info
)

func newUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("fallback-%d", time.Now().UnixNano())
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// Load 读取（或首次生成）本机身份，进程内只初始化一次。
func Load() *Info {
	once.Do(func() {
		cur = &Info{}
		dir := filepath.Join(os.Getenv("APPDATA"), "OpenGV")
		path := filepath.Join(dir, "device.json")
		if b, err := os.ReadFile(path); err == nil {
			_ = json.Unmarshal(b, cur)
		}
		if cur.DeviceID == "" {
			cur.DeviceID = newUUID()
			cur.CreatedAt = time.Now().Unix()
			_ = os.MkdirAll(dir, 0o755)
			if b, err := json.MarshalIndent(cur, "", "  "); err == nil {
				_ = os.WriteFile(path, b, 0o644)
			}
		}
		if cur.DeviceName == "" {
			cur.DeviceName, _ = os.Hostname()
		}
	})
	return cur
}

// SelfPeer 生成本机的握手信息（编码器/传输方式由具体侧补充）。
func SelfPeer() PeerInfo {
	me := Load()
	return PeerInfo{
		DeviceID:   me.DeviceID,
		DeviceName: me.DeviceName,
		Version:    AppVersion,
		OS:         OSVersion(),
	}
}

type osVersionInfoEx struct {
	size, major, minor, build, platform uint32
	csd                                 [128]uint16
	spMajor, spMinor, suiteMask         uint16
	productType, reserved               byte
}

// OSVersion 通过 ntdll RtlGetVersion 取真实系统版本（不受 manifest 影响）。
func OSVersion() string {
	var v osVersionInfoEx
	v.size = uint32(unsafe.Sizeof(v))
	proc := syscall.NewLazyDLL("ntdll.dll").NewProc("RtlGetVersion")
	r, _, _ := proc.Call(uintptr(unsafe.Pointer(&v)))
	if r != 0 {
		return "Windows"
	}
	name := "Windows"
	switch {
	case v.major == 10 && v.build >= 22000:
		name = "Windows 11"
	case v.major == 10:
		name = "Windows 10"
	case v.major == 6 && v.minor == 3:
		name = "Windows 8.1"
	case v.major == 6 && v.minor == 1:
		name = "Windows 7"
	}
	return fmt.Sprintf("%s (%d.%d.%d)", name, v.major, v.minor, v.build)
}
