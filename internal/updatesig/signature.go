// Package updatesig defines the signed Windows release format. The private
// key is available only to the release signer, never to the client build.
package updatesig

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

const publicKeyHex = "ff12bc6577918a59ecb330766b2bb25e74c41b8625e481628af02d95616c28b4"

func PublicKey() ed25519.PublicKey {
	key, _ := hex.DecodeString(publicKeyHex)
	return key
}

// Message binds the release channel, platform and exact tag as well as the
// bytes. A signature from a previous release cannot authorize a new tag.
func Message(tag string, size int64, digest [sha256.Size]byte) []byte {
	return fmt.Appendf(nil, "newton-miku/OpenGV/update/v1\nwindows-amd64\n%s\n%d\n%x\n", tag, size, digest)
}
