package appupdate

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"opengv/internal/updatesig"
)

func fixture(tag string, body []byte) record {
	r := Release{Tag: tag}
	a := asset{Name: r.name(), URL: r.url(), State: "uploaded", Size: int64(len(body)), Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(body))}
	return record{Tag: tag, Prerelease: strings.Contains(tag, "-"), Assets: []asset{a}}
}

func TestUpdateChannels(t *testing.T) {
	beta := fixture("v0.5.0-beta10", []byte("beta"))
	prev := fixture("v0.5.0-beta.9", []byte("old"))
	stable := fixture("v0.4.6", []byte("stable"))
	draft := fixture("v2.0.0", []byte("draft"))
	draft.Draft = true
	for _, tc := range []struct{ current, want string }{
		{"v0.4.5", "v0.4.6"}, {"v0.4.6", ""}, {"v0.5.0-beta9", beta.Tag}, {"v0.5.0-beta.10", ""},
		{"v0.5.0-rc1", ""}, {"v0.5.0", ""}, {"v0.5.0-alpha2", beta.Tag},
	} {
		r, err := selectRelease(tc.current, []record{draft, beta, prev, stable})
		if err != nil || (r == nil) != (tc.want == "") || r != nil && r.Tag != tc.want {
			t.Fatalf("%s: %+v, %v", tc.current, r, err)
		}
	}
	beta.Prerelease = false
	if r, err := selectRelease("v0.4.6", []record{beta}); r != nil || err != nil {
		t.Fatal("beta passed stable filter")
	}
	stable.Prerelease = true
	if r, err := selectRelease("v0.4.5", []record{stable}); r != nil || err != nil {
		t.Fatal("pre-release passed stable filter")
	}
	stable.Prerelease = false
	if r, err := selectRelease("v0.4.6-beta1", []record{stable}); r == nil || err != nil {
		t.Fatal("no upgrade to final")
	}
	for _, invalid := range []string{"", "v1", "1.0.0", "v01.0.0", "v1.2.3-b.4", "v1.2.3-beta01", "v1.2.3/../x", "v1.2.3+foo"} {
		if normalized(invalid) != "" {
			t.Fatal(invalid)
		}
	}
}

func TestUpdateMetadata(t *testing.T) {
	for _, edit := range []func(*asset){
		func(a *asset) { a.Name = "other.exe" }, func(a *asset) { a.URL += "?override" },
		func(a *asset) { a.Size = -1 }, func(a *asset) { a.Size = maxAsset + 1 }, func(a *asset) { a.Digest = "" },
		func(a *asset) { a.Digest = "sha256:" + strings.Repeat("Z", 64) }, func(a *asset) { a.State = "new" },
	} {
		r := fixture("v0.4.6", []byte("asset"))
		edit(&r.Assets[0])
		if _, err := selectRelease("v0.4.5", []record{r}); !errors.Is(err, ErrMetadata) {
			t.Fatal("invalid asset accepted")
		}
	}
	r := fixture("v0.4.6", []byte("asset"))
	r.Assets = append(r.Assets, r.Assets[0])
	if _, err := selectRelease("v0.4.5", []record{r}); !errors.Is(err, ErrMetadata) {
		t.Fatal("duplicate asset")
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func reply(data string) *http.Response {
	return &http.Response{StatusCode: 200, Header: make(http.Header), ContentLength: -1, Body: io.NopCloser(strings.NewReader(data))}
}

func TestUpdateQuery(t *testing.T) {
	for _, bad := range []string{"null", "{}", "[] trailing", strings.Repeat(" ", maxMetadata) + "[]"} {
		if _, err := check(t.Context(), roundTrip(func(*http.Request) (*http.Response, error) { return reply(bad), nil }), "v0.4.5"); err == nil {
			t.Fatal("accepted invalid response")
		}
	}
	b, _ := json.Marshal([]record{fixture("v0.4.6", []byte("content"))})
	fetch := roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != releasesURL || req.Method != "GET" || req.Header.Get("Authorization") != "" {
			t.Fatal(req.URL)
		}
		return reply(string(b)), nil
	})
	r, err := check(t.Context(), fetch, "v0.4.5")
	if err != nil || r == nil || r.Tag != "v0.4.6" {
		t.Fatalf("%v, %v", r, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = check(ctx, roundTrip(func(req *http.Request) (*http.Response, error) { return nil, req.Context().Err() }), "v0.4.5")
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestUpdateRedirect(t *testing.T) {
	orig, _ := http.NewRequest("GET", fixture("v0.4.6", nil).Assets[0].URL, nil)
	api, _ := http.NewRequest("GET", releasesURL, nil)
	for _, u := range []string{"http://release-assets.githubusercontent.com/file", "https://release-assets.githubusercontent.com.invalid.test/", "https://example.org", "https://x@objects.githubusercontent.com/", "https://objects.githubusercontent.com:444/x"} {
		next, _ := http.NewRequest("GET", u, nil)
		if allowRedirect(next, []*http.Request{orig}) == nil {
			t.Fatal(u)
		}
	}
	next, _ := http.NewRequest("GET", "https://release-assets.githubusercontent.com/file?sig=test", nil)
	if allowRedirect(next, []*http.Request{orig}) != nil || allowRedirect(next, []*http.Request{api}) == nil ||
		allowRedirect(next, []*http.Request{orig, next}) == nil {
		t.Fatal("invalid redirect policy")
	}
}

func TestUpdateSignature(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	r := Release{Tag: "v1.0.0", size: 5, digest: sha256.Sum256([]byte("image"))}
	valid := ed25519.Sign(key, updatesig.Message(r.Tag, r.size, r.digest))
	for _, name := range []string{"ok", "wrong key", "tag replay", "size", "digest", "empty", "extra", "tampered"} {
		t.Run(name, func(t *testing.T) {
			offer, trusted := r, pub
			sig := append([]byte(nil), valid...)
			switch name {
			case "wrong key":
				trusted = updatesig.PublicKey()
			case "tag replay":
				offer.Tag = "v1.1.0"
			case "size":
				offer.size++
			case "digest":
				offer.digest[0] ^= 1
			case "empty":
				sig = nil
			case "extra":
				sig = append(sig, 0)
			case "tampered":
				sig[0] ^= 1
			}
			err := offer.verifySignature(t.Context(), roundTrip(func(req *http.Request) (*http.Response, error) {
				if req.URL.String() != offer.url()+".sig" || req.Header.Get("Authorization") != "" {
					t.Fatal("wrong signature request")
				}
				return reply(string(sig)), nil
			}), trusted)
			if (name == "ok" && err != nil) || (name != "ok" && !errors.Is(err, ErrIntegrity)) {
				t.Fatal(err)
			}
		})
	}
}
