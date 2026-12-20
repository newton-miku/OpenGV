//go:build ignore

// Generate reproducible, synthetic QR images for the Android JVM check.
// Use the desktop client's encoder and module size. Never read a real ticket.
package main

import (
	"encoding/base64"
	"fmt"
	"math/rand/v2"

	"github.com/skip2/go-qrcode"
)

func main() {
	r := rand.New(rand.NewPCG(42, 7))
	for i := range 256 {
		var raw [16]byte
		for j := range raw {
			raw[j] = byte(r.Uint32())
			if i < 16 { // repetitive input also exercises QR segment changes
				raw[j] = byte(17 * i)
			}
		}
		payload := "OpenGV:qr-login:v1:" + base64.RawURLEncoding.EncodeToString(raw[:])
		png, err := qrcode.Encode(payload, qrcode.Medium, -4)
		if err != nil {
			panic(err)
		}
		fmt.Println(payload, base64.StdEncoding.EncodeToString(png))
	}
}
