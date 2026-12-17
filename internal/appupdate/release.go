// Package appupdate checks the official OpenGV Windows release channel.
// Only an HTTPS release record can supply the expected asset digest.
package appupdate

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"opengv/internal/systemproxy"
	"opengv/internal/updatesig"
)

const (
	repository  = "newton-miku/OpenGV"
	releasesURL = "https://api.github.com/repos/" + repository + "/releases?per_page=100"
	maxMetadata = 4 << 20
	maxAsset    = 160 << 20
)

var (
	ErrMetadata  = errors.New("invalid OpenGV release metadata")
	ErrIntegrity = errors.New("OpenGV update integrity check failed")
	// Releases have used both beta1 and beta.1. Treat them identically
	// and compare beta10 numerically, including across the two spellings.
	versions = regexp.MustCompile(`^(v[0-9]+\.[0-9]+\.[0-9]+)(?:-(alpha|beta|rc)\.?([0-9]+))?$`)
)

func ValidVersion(tag string) bool { return normalized(tag) != "" }

func normalized(tag string) string {
	if len(tag) > 48 {
		return ""
	}
	m := versions.FindStringSubmatch(tag)
	if m == nil {
		return ""
	}
	v := m[1]
	if m[2] != "" {
		v += "-" + m[2] + "." + m[3]
	}
	if !semver.IsValid(v) {
		return ""
	}
	return v
}

type asset struct {
	Name   string
	State  string
	Size   int64
	Digest string
	URL    string `json:"browser_download_url"`
}

type record struct {
	Tag        string `json:"tag_name"`
	Draft      bool
	Prerelease bool
	Assets     []asset
}

// Release is an in-memory offer. Never trust a URL, filename, digest or
// executable path loaded from saved preferences, a link or a command line.
type Release struct {
	Tag    string
	size   int64
	digest [sha256.Size]byte
}

func (r Release) name() string { return "OpenGV-" + r.Tag + "-windows-amd64.exe" }
func (r Release) url() string {
	return "https://github.com/" + repository + "/releases/download/" + r.Tag + "/" + r.name()
}

func (r Release) verifySignature(ctx context.Context, transport http.RoundTripper, pub ed25519.PublicKey) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	resp, err := get(ctx, transport, r.url()+".sig")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	sig, err := io.ReadAll(io.LimitReader(resp.Body, ed25519.SignatureSize+1))
	if err != nil {
		return err
	}
	if len(pub) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize ||
		!ed25519.Verify(pub, updatesig.Message(r.Tag, r.size, r.digest), sig) {
		return ErrIntegrity
	}
	return nil
}

func selectRelease(current string, list []record) (*Release, error) {
	best := normalized(current)
	if best == "" {
		return nil, ErrMetadata
	}
	preview := semver.Prerelease(best) != ""
	var candidate *record
	for i := range list {
		item := &list[i]
		v := normalized(item.Tag)
		if v == "" || item.Draft || (!preview && (item.Prerelease || semver.Prerelease(v) != "")) || semver.Compare(v, best) <= 0 {
			continue
		}
		best, candidate = v, item
	}
	if candidate == nil {
		return nil, nil
	}
	r := &Release{Tag: candidate.Tag}
	for _, a := range candidate.Assets {
		if a.Name != r.name() {
			continue
		}
		if r.size != 0 || a.State != "uploaded" || a.URL != r.url() || a.Size <= 0 || a.Size > maxAsset ||
			!strings.HasPrefix(a.Digest, "sha256:") || len(a.Digest) != len("sha256:")+2*sha256.Size {
			return nil, ErrMetadata
		}
		if _, err := hex.Decode(r.digest[:], []byte(a.Digest[len("sha256:"):])); err != nil {
			return nil, ErrMetadata
		}
		r.size = a.Size
	}
	if r.size == 0 {
		return nil, ErrMetadata
	}
	return r, nil
}

func allowRedirect(req *http.Request, via []*http.Request) error {
	// Only the asset can move to GitHub's CDN. No API redirects,
	// credentials, alternate ports, downgrade or unrelated origins.
	u := req.URL
	if len(via) == 1 && via[0].URL.Host == "github.com" && u.Scheme == "https" && u.User == nil &&
		(u.Host == "release-assets.githubusercontent.com" || u.Host == "objects.githubusercontent.com") {
		req.Header.Del("Referer")
		return nil
	}
	return ErrMetadata
}

func get(ctx context.Context, transport http.RoundTripper, address string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "OpenGV-updater")
	req.Header.Set("Accept-Encoding", "identity")
	if transport == nil {
		transport = systemproxy.Transport()
	}
	client := http.Client{Transport: transport, CheckRedirect: allowRedirect}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("update HTTP status %d", resp.StatusCode)
	}
	return resp, nil
}

func Check(ctx context.Context, current string) (*Release, error) {
	return check(ctx, nil, current)
}

func check(ctx context.Context, transport http.RoundTripper, current string) (*Release, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, err := get(ctx, transport, releasesURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadata+1))
	if err != nil {
		return nil, err
	}
	var list []record
	if len(b) > maxMetadata || json.Unmarshal(b, &list) != nil || list == nil {
		return nil, ErrMetadata
	}
	return selectRelease(current, list)
}
