package proto

import (
	"crypto/rand"
	"crypto/subtle"
	"fmt"
)

// MediaBinding is a new random value for each admitted control connection.
// It binds UDP endpoint registration to that TCP session; it is not encryption.
type MediaBinding [32]byte

const MediaBindingSize = len(MediaBinding{})

func NewMediaBinding() (MediaBinding, error) {
	var b MediaBinding
	if _, err := rand.Read(b[:]); err != nil {
		return MediaBinding{}, err
	}
	return ParseMediaBinding(b[:])
}

func ParseMediaBinding(raw []byte) (MediaBinding, error) {
	var b MediaBinding
	if len(raw) != len(b) {
		return b, fmt.Errorf("invalid media binding length")
	}
	copy(b[:], raw)
	if b == (MediaBinding{}) {
		return b, fmt.Errorf("empty media binding")
	}
	return b, nil
}

// Punch builds the datagram for a single medium. A zero value is only used
// for explicit compatibility with an older peer, which expects the marker.
func (b MediaBinding) Punch(marker byte) []byte {
	if b == (MediaBinding{}) {
		return []byte{marker}
	}
	return append([]byte{marker}, b[:]...)
}

func (b MediaBinding) MatchesPunch(marker byte, raw []byte) bool {
	if b == (MediaBinding{}) {
		return len(raw) == 1 && raw[0] == marker
	}
	return len(raw) == 1+len(b) && raw[0] == marker && subtle.ConstantTimeCompare(raw[1:], b[:]) == 1
}
