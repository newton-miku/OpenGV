//go:build !windows

package main

import "log"

func startupNotice(message string) { log.Print(message) }
