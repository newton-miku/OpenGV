//go:build windows && !cgo

package nativevideo

import "errors"

type backend struct{}

var errRequiresCGO = errors.New("nativevideo: D3D11 rendering requires cgo")

func openBackend(uintptr) (*backend, error) { return nil, errRequiresCGO }
func (*backend) draw(Frame, int) error      { return errRequiresCGO }
func (*backend) close()                     {}
