package wallpaper

import (
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var systemParametersInfo = windows.NewLazySystemDLL("user32.dll").NewProc("SystemParametersInfoW")

// CurrentJPEG returns a JPEG of the current Windows wallpaper, at most
// 640 by 360 pixels and 30 KiB. No local paths are returned, even on error.
// A successful lookup with no wallpaper clears a previous thumbnail.
func CurrentJPEG() ([]byte, error) {
	const spiGetDeskWallpaper = 0x0073
	if systemParametersInfo.Find() != nil {
		return nil, errUnavailable
	}
	var path [windows.MAX_LONG_PATH]uint16
	ok, _, _ := systemParametersInfo.Call(spiGetDeskWallpaper, uintptr(len(path)), uintptr(unsafe.Pointer(&path[0])), 0)
	return currentResult(ok != 0, path[:])
}

func currentResult(ok bool, path []uint16) ([]byte, error) {
	if !ok || len(path) < 2 || path[len(path)-2] != 0 {
		return nil, errUnavailable
	}
	if path[0] == 0 {
		return nil, nil
	}
	// The system can point at the original or a transcoded cache file. Never
	// scan the theme directory, which can contain previous wallpapers.
	return jpegFromPath(windows.UTF16ToString(path))
}

func jpegFromPath(path string) ([]byte, error) {
	path = filepath.FromSlash(path)
	if !localPath(path) {
		return nil, errUnavailable
	}
	// Resolve only the drive letter, without touching the filesystem. Open
	// the resulting disk volume directly so remapping the drive cannot
	// redirect the open to a network share.
	drive, _ := windows.UTF16PtrFromString(path[:2])
	var devices [1024]uint16
	if _, err := windows.QueryDosDevice(drive, &devices[0], uint32(len(devices))); err != nil {
		return nil, errUnavailable
	}
	volume := windows.UTF16ToString(devices[:])
	if !diskVolume(volume) {
		return nil, errUnavailable
	}
	name, err := windows.NewNTUnicodeString(volume + path[2:])
	if err != nil {
		return nil, errUnavailable
	}
	// Refuse junctions and symlinks anywhere in the path, including parent
	// directories. Keep the same read-only handle through config and decode.
	attrs := windows.OBJECT_ATTRIBUTES{
		ObjectName: name,
		Attributes: windows.OBJ_CASE_INSENSITIVE | windows.OBJ_DONT_REPARSE,
	}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	const options = windows.FILE_NON_DIRECTORY_FILE | windows.FILE_SYNCHRONOUS_IO_NONALERT |
		windows.FILE_OPEN_REPARSE_POINT | windows.FILE_OPEN_NO_RECALL
	var handle windows.Handle
	if windows.NtCreateFile(&handle, windows.FILE_GENERIC_READ, &attrs, &windows.IO_STATUS_BLOCK{},
		nil, 0, windows.FILE_SHARE_READ, windows.FILE_OPEN, options, 0, 0) != nil {
		return nil, errUnavailable
	}
	f := os.NewFile(uintptr(handle), "wallpaper")
	defer f.Close()
	const skip = windows.FILE_ATTRIBUTE_DIRECTORY | windows.FILE_ATTRIBUTE_DEVICE |
		windows.FILE_ATTRIBUTE_REPARSE_POINT | windows.FILE_ATTRIBUTE_OFFLINE |
		windows.FILE_ATTRIBUTE_RECALL_ON_OPEN | windows.FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(handle, &info) != nil || info.FileAttributes&skip != 0 || info.FileSizeHigh != 0 {
		return nil, errUnavailable
	}
	return thumbnailJPEG(f, int64(info.FileSizeLow))
}

func localPath(path string) bool {
	if len(path) < 4 || path[1:3] != `:\` || !filepath.IsLocal(path[3:]) || filepath.Clean(path) != path {
		return false
	}
	letter := path[0]
	return 'A' <= letter && letter <= 'Z' || 'a' <= letter && letter <= 'z'
}

func diskVolume(device string) bool {
	id, ok := strings.CutPrefix(device, `\Device\HarddiskVolume`)
	return ok && id != "" && strings.Trim(id, "0123456789") == ""
}
