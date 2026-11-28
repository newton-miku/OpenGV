//go:build !windows

package accountsession

const protectionAvailable = false

func protect(_, _ []byte) ([]byte, error)   { return nil, ErrUnsupported }
func unprotect(_, _ []byte) ([]byte, error) { return nil, ErrUnsupported }
func replaceFile(_, _ string) error         { return ErrUnsupported }
