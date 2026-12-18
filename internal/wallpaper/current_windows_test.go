package wallpaper

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWallpaperClearRequiresExplicitEmptyResult(t *testing.T) {
	if data, err := currentResult(true, make([]uint16, 32)); err != nil || data != nil {
		t.Fatal("a solid background should remove any previous preview")
	}
	for _, tc := range []struct {
		ok   bool
		path []uint16
	}{
		{false, make([]uint16, 32)},
		{true, nil},
		{true, []uint16{'C', ':', 0}},
	} {
		if data, err := currentResult(tc.ok, tc.path); err == nil || data != nil {
			t.Fatal("failed or truncated lookup must not be treated as a clear")
		}
	}
}

// Start below the system query. Tests must never read the user's wallpaper.
func TestTranscodedWallpaper(t *testing.T) {
	dir := t.TempDir()
	var src bytes.Buffer
	if err := jpeg.Encode(&src, image.NewGray(image.Rect(0, 0, 800, 600)), nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"TranscodedWallpaper", "Transcoded_000", "CachedImage_800_600_POS4.jpg", "背景.png"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, src.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		data, err := jpegFromPath(path)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		img, err := DecodeJPEG(data)
		if err != nil || img.Bounds().Size() != image.Pt(480, 360) {
			t.Fatalf("%s: expected 480x360 thumbnail, err=%v", name, err)
		}
	}
	for _, path := range []string{dir, filepath.Join(dir, "missing")} {
		if data, err := jpegFromPath(path); err != errUnavailable || data != nil {
			t.Fatal("expected a path-free error for an unavailable file")
		}
	}
}

func TestLocalPath(t *testing.T) {
	for _, path := range []string{
		"", "C:", `D:\`, "file.jpg", `C:relative.jpg`, `\rooted.jpg`, `C:\a\..\b`,
		`\\server\share\file`, `//server/share/file`, `\\?\UNC\server\share\file`,
		`\\?\C:\file`, `\\.\pipe\file`, `C:\NUL`, `D:\file:stream`, `1:\file`,
	} {
		if localPath(filepath.FromSlash(path)) {
			t.Errorf("accepted non-local or ambiguous path %q", path)
		}
	}
	if !localPath(`c:\Themes\TranscodedWallpaper`) || !diskVolume(`\Device\HarddiskVolume10`) {
		t.Fatal("rejected local disk path")
	}
	for _, target := range []string{
		`\Device\Mup\server\share`, `\Device\LanmanRedirector\server\share`,
		`\??\C:\dir`, `\Device\HarddiskVolume`, `\Device\HarddiskVolume1\other`,
	} {
		if diskVolume(target) {
			t.Errorf("accepted drive mapping %q", target)
		}
	}
}

func TestRejectJunction(t *testing.T) {
	dir, link := t.TempDir(), t.TempDir()
	var src bytes.Buffer
	if err := jpeg.Encode(&src, image.NewGray(image.Rect(0, 0, 8, 8)), nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "wallpaper"), src.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	// A temporary directory junction exercises parent traversal without
	// requiring the privilege to create symbolic links.
	name, err := windows.UTF16PtrFromString(link)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	target, err := windows.UTF16FromString(`\??\` + dir)
	if err != nil {
		t.Fatal(err)
	}
	// Mount-point REPARSE_DATA_BUFFER, with an empty print name.
	buf := make([]byte, 16+2*len(target)+2)
	binary.LittleEndian.PutUint32(buf, windows.IO_REPARSE_TAG_MOUNT_POINT)
	binary.LittleEndian.PutUint16(buf[4:], uint16(len(buf)-8))
	binary.LittleEndian.PutUint16(buf[10:], uint16(2*len(target)-2))
	binary.LittleEndian.PutUint16(buf[12:], uint16(2*len(target)))
	for i, r := range target {
		binary.LittleEndian.PutUint16(buf[16+i*2:], r)
	}
	var n uint32
	if err := windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT, &buf[0], uint32(len(buf)), nil, 0, &n, nil); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(link, "wallpaper")
	if info, err := os.Stat(path); err != nil || info.Size() != int64(src.Len()) {
		t.Fatal("test junction did not resolve to the fixture")
	}
	if data, err := jpegFromPath(path); err != errUnavailable || data != nil {
		t.Fatal("followed a parent junction")
	}
}
