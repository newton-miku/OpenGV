//go:build !windows

package systemproxy

import "net/http"

func Transport() http.RoundTripper { return nil }
