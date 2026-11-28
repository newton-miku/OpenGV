package account

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

// adminSessionKey is a hashed admin session token, stored separately from device sessions.
type adminSessionKey [32]byte

// adminSession holds an authenticated admin connection.
type adminSession struct {
	expires time.Time
	web     bool // Browser cookies and API bearer tokens are not interchangeable.
}

// AdminLoginRequest is the request body for POST /v1/admin/login.
type AdminLoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// AdminLoginResponse is the response body from POST /v1/admin/login.
type AdminLoginResponse struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// AdminLogoutRequest is the request body for POST /v1/admin/logout.
type AdminLogoutRequest struct {
	Token string `json:"token"`
}

// adminBearerToken extracts Bearer token from Authorization header.
// Returns the hashed token and true if valid format.
func adminBearerToken(values []string) (adminSessionKey, bool) {
	if len(values) != 1 {
		return adminSessionKey{}, false
	}
	token, ok := strings.CutPrefix(values[0], "Bearer ")
	if !ok || len(token) != 64 { // 32 bytes hex-encoded
		return adminSessionKey{}, false
	}
	key, err := hashAdminToken(token)
	return key, err == nil
}

// generateAdminToken creates a new 32-byte random token (returned hex-encoded).
func generateAdminToken() (string, error) {
	token := make([]byte, 32)
	_, err := rand.Read(token)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(token), nil
}

// hashAdminToken hashes a hex-encoded admin token for storage.
func hashAdminToken(hexToken string) (adminSessionKey, error) {
	var decoded [32]byte
	if len(hexToken) != hex.EncodedLen(len(decoded)) {
		return adminSessionKey{}, errors.New("invalid admin token length")
	}
	_, err := hex.Decode(decoded[:], []byte(hexToken))
	if err != nil {
		return adminSessionKey{}, err
	}
	return sha256.Sum256(decoded[:]), nil
}
