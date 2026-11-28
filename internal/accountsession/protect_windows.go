package accountsession

import (
	"bytes"
	"unsafe"

	"golang.org/x/sys/windows"
)

const protectionAvailable = true

func protect(value, entropy []byte) ([]byte, error) {
	return dpapi(value, entropy, false)
}

func unprotect(value, entropy []byte) ([]byte, error) {
	return dpapi(value, entropy, true)
}

func dpapi(value, entropy []byte, decrypt bool) ([]byte, error) {
	input := windows.DataBlob{Size: uint32(len(value)), Data: unsafe.SliceData(value)}
	extra := windows.DataBlob{Size: uint32(len(entropy)), Data: unsafe.SliceData(entropy)}
	var out windows.DataBlob
	var err error
	if decrypt {
		err = windows.CryptUnprotectData(&input, nil, &extra, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptProtectData(&input, nil, &extra, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if out.Data != nil {
		defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data))))
	}
	if err != nil {
		return nil, err
	}
	if out.Data == nil || out.Size == 0 || out.Size > maxFileBytes {
		return nil, errInvalid
	}
	buffer := unsafe.Slice(out.Data, int(out.Size))
	defer clear(buffer)
	return bytes.Clone(buffer), nil
}

func replaceFile(from, to string) error {
	src, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	dst, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(src, dst, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
