// Command sign-update creates a detached signature for the official Windows
// executable. Build this command before providing its step-scoped secret.
package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"

	"opengv/internal/appupdate"
	"opengv/internal/updatesig"
)

func sign(tag, encoded string, pub ed25519.PublicKey, image io.Reader) ([]byte, error) {
	seed, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(seed) != ed25519.SeedSize || !appupdate.ValidVersion(tag) {
		return nil, errors.New("invalid update version or signing key")
	}
	private := ed25519.NewKeyFromSeed(seed)
	if !pub.Equal(private.Public()) {
		return nil, errors.New("signing key does not match the Windows update public key")
	}
	h := sha256.New()
	n, err := io.Copy(h, image)
	if err != nil || n <= 0 {
		return nil, errors.New("cannot read Windows executable")
	}
	message := updatesig.Message(tag, n, [sha256.Size]byte(h.Sum(nil)))
	return ed25519.Sign(private, message), nil
}

func run() error {
	f, err := os.Open("OpenGV.exe")
	if err != nil {
		return err
	}
	defer f.Close()
	sig, err := sign(os.Getenv("GITHUB_REF_NAME"), os.Getenv("OGV_UPDATE_ED25519_SEED"), updatesig.PublicKey(), f)
	if err != nil {
		return err
	}
	return os.WriteFile("OpenGV.exe.sig", sig, 0600)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
