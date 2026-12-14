//go:build !openharmony

package mobileapi

import "runtime"

const controllerOS = runtime.GOOS
