//go:build windows && cgo

package main

/*
#cgo CXXFLAGS: -std=c++17
#cgo LDFLAGS: -lstdc++ -lwinpthread -ldxgi -ld3d11 -lmfplat -lmfuuid -lole32 -luuid
int ogv_probe_inventory(void);
*/
import "C"

import "errors"

func printInventory() error {
	if C.ogv_probe_inventory() != 0 {
		return errors.New("inventory incomplete; inspect the enumeration HRESULTs above")
	}
	return nil
}
