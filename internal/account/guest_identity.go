package account

import "crypto/ecdh"

// NewGuestViewKey restores the device key for guest ID and password exchange.
// The caller must supply its separate, randomly generated private seed. Session
// invitations must continue to use a fresh NewViewKey for their media keys.
func NewGuestViewKey(seed [32]byte) (*ViewKey, error) {
	k, err := ecdh.X25519().NewPrivateKey(seed[:])
	clear(seed[:])
	if err != nil {
		return nil, err
	}
	return &ViewKey{private: k}, nil
}
