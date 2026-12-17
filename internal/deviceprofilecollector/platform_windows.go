package deviceprofilecollector

import (
	"context"
	"fmt"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"opengv/internal/account"
)

var (
	platformRole    = windows.NewLazySystemDLL("powrprof.dll").NewProc("PowerDeterminePlatformRoleEx")
	kernel          = windows.NewLazySystemDLL("kernel32.dll")
	installedMemory = kernel.NewProc("GetPhysicallyInstalledSystemMemory")
	memoryStatus    = kernel.NewProc("GlobalMemoryStatusEx")
	displayDevices  = windows.NewLazySystemDLL("user32.dll").NewProc("EnumDisplayDevicesW")
)

func platformProbes() []*probe {
	const bios = "HARDWARE\\DESCRIPTION\\System\\BIOS"
	return []*probe{
		{read: func(context.Context) sample {
			v := windows.RtlGetVersion()
			version := fmt.Sprintf("%d.%d.%d", v.MajorVersion, v.MinorVersion, v.BuildNumber)
			return func(p *account.DeviceProfile) { p.OSVersion = version }
		}},
		{read: func(context.Context) sample {
			// Only named descriptive values; never enumerate BIOS serials,
			// MachineGuid, PnP instance identifiers or user registry data.
			key, err := registry.OpenKey(registry.LOCAL_MACHINE, bios, registry.QUERY_VALUE)
			if err != nil {
				return nil
			}
			defer key.Close()
			board := description(hardwareText(regText(key, "BaseBoardManufacturer")) + " " + hardwareText(regText(key, "BaseBoardProduct")))
			return func(p *account.DeviceProfile) { p.Motherboard = board }
		}},
		{read: func(context.Context) sample {
			// A stalled power-role provider must not discard a completed board label.
			var model string
			if key, err := registry.OpenKey(registry.LOCAL_MACHINE, bios, registry.QUERY_VALUE); err == nil {
				model = regText(key, "SystemProductName")
				key.Close()
			}
			var role uintptr
			if platformRole.Find() == nil {
				role, _, _ = platformRole.Call(2)
			}
			kind := windowsDeviceType(model, role)
			return func(p *account.DeviceProfile) { p.Type = kind }
		}},
		{read: func(context.Context) sample {
			const cpu = "HARDWARE\\DESCRIPTION\\System\\CentralProcessor\\0"
			key, err := registry.OpenKey(registry.LOCAL_MACHINE, cpu, registry.QUERY_VALUE)
			var name string
			if err == nil {
				name = hardwareText(regText(key, "ProcessorNameString"))
				key.Close()
			}
			return func(p *account.DeviceProfile) { p.CPU = name }
		}},
		{read: func(context.Context) sample {
			mib := physicalMiB()
			return func(p *account.DeviceProfile) { p.MemoryMiB = mib }
		}},
		{read: func(ctx context.Context) sample {
			gpu := primaryGPU(ctx)
			return func(p *account.DeviceProfile) { p.GPU = gpu }
		}},
	}
}

func regText(key registry.Key, name string) string {
	s, _, err := key.GetStringValue(name)
	if err != nil {
		return ""
	}
	return s
}

func hardwareText(s string) string {
	s = description(s)
	switch strings.ToLower(s) {
	case "none", "unknown", "default string", "not specified", "to be filled by o.e.m.", "base board product name":
		return ""
	}
	return s
}

func windowsDeviceType(model string, role uintptr) string {
	// Explicit virtual product names override the guest OS's power role.
	// Do not infer a type from RAM, a CPU architecture or an unknown model.
	switch strings.ToLower(strings.TrimSpace(model)) {
	case "virtual machine", "vmware virtual platform", "virtualbox", "kvm", "qemu", "parallels virtual platform":
		return "vm"
	}
	// POWER_PLATFORM_ROLE (version V2). Mobile and Slate are distinct roles.
	switch role {
	case 1, 3:
		return "desktop" // Desktop, Workstation
	case 2:
		return "laptop" // Mobile
	case 4, 5, 7:
		return "server" // EnterpriseServer, SOHOServer, PerformanceServer
	case 8:
		return "tablet" // Slate
	}
	return ""
}

// MEMORYSTATUSEX layout from sysinfoapi.h. ullTotalPhys is OS-visible
// physical RAM, not available RAM, virtual memory, or the page file.
type memoryStatusEx struct {
	length, load uint32
	totalPhys    uint64
	_            [6]uint64
}

// Skip impossible firmware values rather than losing the other optional fields.
func boundedMiB(total, unitsPerMiB uint64) uint64 {
	mib := total / unitsPerMiB
	if mib > 1<<30 {
		return 0
	} // wire format ceiling: 1 PiB
	return mib
}

func physicalMiB() uint64 {
	var kib uint64
	if installedMemory.Find() == nil {
		ok, _, _ := installedMemory.Call(uintptr(unsafe.Pointer(&kib)))
		if ok != 0 {
			if mib := boundedMiB(kib, 1024); mib != 0 {
				return mib
			}
		}
	}
	if memoryStatus.Find() == nil {
		var st memoryStatusEx
		st.length = uint32(unsafe.Sizeof(st))
		ok, _, _ := memoryStatus.Call(uintptr(unsafe.Pointer(&st)))
		if ok != 0 {
			return boundedMiB(st.totalPhys, 1<<20)
		}
	}
	return 0
}

// DISPLAY_DEVICEW (wingdi.h). Only DeviceString is used; DeviceID and
// DeviceKey may identify an instance and are intentionally never decoded.
type displayDevice struct {
	size  uint32
	_     [32]uint16 // DeviceName
	label [128]uint16
	flags uint32
	_     [256]uint16 // DeviceID, DeviceKey
}

func primaryGPU(ctx context.Context) string {
	if displayDevices.Find() != nil {
		return ""
	}
	const attached, primary, mirror = 1, 4, 8
	var first string
	for i := uintptr(0); i < 64 && ctx.Err() == nil; i++ {
		var d displayDevice
		d.size = uint32(unsafe.Sizeof(d))
		ok, _, _ := displayDevices.Call(0, i, uintptr(unsafe.Pointer(&d)), 0)
		if ok == 0 {
			break
		}
		if d.flags&attached == 0 || d.flags&mirror != 0 {
			continue
		}
		name := hardwareText(windows.UTF16ToString(d.label[:]))
		if name != "" && d.flags&primary != 0 {
			return name
		}
		if first == "" {
			first = name
		}
	}
	return first
}

// MoveFileEx can expose the name while its DELETE handle is still open.
// Share that access with the publisher, but request only read access.
func openUUID(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	h, err := windows.CreateFile(name, windows.GENERIC_READ, share, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}

// Atomic same-directory rename without MOVEFILE_REPLACE_EXISTING; works on
// common Windows filesystems without relying on hard-link support.
func publishUUID(temp, path string) error {
	src, err := windows.UTF16PtrFromString(temp)
	if err != nil {
		return err
	}
	dst, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(src, dst, 0)
}
