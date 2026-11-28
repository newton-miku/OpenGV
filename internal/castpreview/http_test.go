package castpreview

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandlersExposeOnlyExactRoleRoutes(t *testing.T) {
	f := setup(t)
	for _, tc := range []struct {
		h            http.Handler
		method, path string
		want         int
	}{
		{f.owner, "POST", viewJoin, 404}, {f.viewer, "GET", ownerState, 404},
		{f.owner, "GET", "/state", 404}, {f.viewer, "POST", "/join", 404},
		{f.owner, "GET", "/api/owner/state/", 404}, {f.owner, "GET", "/api/%6fwner/state", 404},
		{f.viewer, "GET", "/api/view/state/unknown", 404}, {f.viewer, "POST", "/api/view/input", 404},
		{f.owner, "GET", makeInvite, 405}, {f.owner, "POST", ownerState, 405},
		{f.owner, "HEAD", ownerState, 405}, {f.viewer, "OPTIONS", viewJoin, 405},
		{f.owner, "GET", ownerState + "?invite=fixture", 400}, {f.viewer, "GET", viewState + "?", 400},
	} {
		w := serve(tc.h, req(tc.method, tc.path, ownerToken, nil))
		check(t, w, tc.want)
		if tc.want == 405 && w.Header().Get("Allow") == "" {
			t.Fatal("missing allowed method")
		}
		if w.Header().Get("Access-Control-Allow-Origin") != "" || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Type") != "application/json; charset=utf-8" || !json.Valid(w.Body.Bytes()) {
			t.Fatal("unexpected cache/CORS/JSON response")
		}
	}
	f.idle(t)
}

func TestRequestOriginAndFetchMetadata(t *testing.T) {
	f := setup(t)
	for _, tc := range []struct {
		name, target, method string
		origin, site         []string
		want                 int
	}{
		{"same TLS origin", "https://cast.example:8443", "POST", []string{"https://cast.example:8443"}, []string{"same-origin"}, 200},
		{"TLS default port omitted", "https://cast.example:443", "POST", []string{"https://cast.example"}, nil, 200},
		{"HTTP default port explicit", "http://cast.example", "POST", []string{"http://cast.example:80"}, nil, 200},
		{"IPv6 default port", "https://[::1]:443", "POST", []string{"https://[::1]"}, nil, 200},
		{"browser GET without Origin", ownerOrigin, "GET", nil, []string{"same-origin"}, 200},
		{"GET without metadata", ownerOrigin, "GET", nil, nil, 200},
		{"GET with matching Origin", ownerOrigin, "GET", []string{ownerOrigin}, nil, 200},
		{"missing POST origin", ownerOrigin, "POST", nil, []string{"same-origin"}, 403},
		{"null origin", ownerOrigin, "POST", []string{"null"}, nil, 403},
		{"wrong TLS scheme", ownerOrigin, "POST", []string{"https://127.0.0.1:8181"}, nil, 403},
		{"wrong port", ownerOrigin, "POST", []string{"http://127.0.0.1:8182"}, nil, 403},
		{"foreign Origin on GET", ownerOrigin, "GET", []string{viewOrigin}, nil, 403},
		{"origin path", ownerOrigin, "POST", []string{ownerOrigin + "/share"}, nil, 403},
		{"multiple Origin", ownerOrigin, "POST", []string{ownerOrigin, ownerOrigin}, nil, 403},
		{"same site is not same origin", ownerOrigin, "POST", []string{ownerOrigin}, []string{"same-site"}, 403},
		{"cross site despite valid Origin", ownerOrigin, "GET", []string{ownerOrigin}, []string{"cross-site"}, 403},
		{"repeated fetch site", ownerOrigin, "GET", nil, []string{"same-origin", "cross-site"}, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := ownerState
			var body io.Reader
			if tc.method == "POST" {
				path = makeInvite
				body = strings.NewReader("{}")
			}
			r := httptest.NewRequest(tc.method, tc.target+path, body)
			r.Header.Set("Authorization", "Bearer "+ownerToken)
			r.Header.Set("Content-Type", "application/json")
			for _, v := range tc.origin {
				r.Header.Add("Origin", v)
			}
			for _, v := range tc.site {
				r.Header.Add("Sec-Fetch-Site", v)
			}
			r.Header.Set("X-Forwarded-Proto", "https")
			r.Header.Set("X-Forwarded-Host", "cast.example")
			check(t, serve(f.owner, r), tc.want)
		})
	}
}

func TestBearerOnlyAndCanonicalViewerTickets(t *testing.T) {
	f := setup(t)
	for _, tc := range []struct {
		name string
		auth []string
		want int
	}{
		{"missing", nil, 401}, {"missing token", []string{"Bearer "}, 401}, {"other scheme", []string{"Basic fixture"}, 401},
		{"wrong owner", []string{"Bearer fixture-other"}, 403}, {"embedded space", []string{"Bearer two tokens"}, 401},
		{"multiple headers", []string{"Bearer " + ownerToken, "Bearer " + ownerToken}, 401},
		{"comma joined", []string{"Bearer " + ownerToken + ",Bearer " + ownerToken}, 401},
		{"case insensitive scheme", []string{"bEaReR " + ownerToken}, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := req("GET", ownerState, "", nil)
			r.AddCookie(&http.Cookie{Name: "owner", Value: ownerToken})
			for _, v := range tc.auth {
				r.Header.Add("Authorization", v)
			}
			w := serve(f.owner, r)
			check(t, w, tc.want)
			if tc.want == 401 && w.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Fatal("missing authentication challenge")
			}
			if strings.Contains(w.Body.String(), ownerToken) {
				t.Fatal("owner credential leaked")
			}
		})
	}
	unknown := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	for _, token := range []string{"short", unknown + "=", unknown[:42], unknown[:42] + "B", strings.Repeat("+", 43), strings.Repeat("A", maxBearerBytes+1)} {
		if validTicket(token) {
			t.Fatal("malformed ticket accepted by decoder")
		}
		check(t, f.call(viewState, token, ""), 401)
		check(t, f.call(viewJoin, token, "{}"), 401)
	}
	if !validTicket(unknown) {
		t.Fatal("valid ticket encoding rejected")
	}
	check(t, f.call(viewState, unknown, ""), 403)
	check(t, f.call(viewJoin, unknown, "invalid json"), 403)
	f.idle(t)
}

func TestPostRequiresOneUTF8JSONObject(t *testing.T) {
	f := setup(t)
	for _, tc := range []struct {
		name, body string
		media      []string
		encoding   string
		want       int
	}{
		{"no content type", "{}", nil, "", 415}, {"text", "{}", []string{"text/plain"}, "", 415},
		{"wrong charset", "{}", []string{"application/json; charset=utf-16"}, "", 415},
		{"extra parameter", "{}", []string{"application/json; profile=demo"}, "", 415},
		{"duplicate content type", "{}", []string{"application/json", "application/json"}, "", 415},
		{"encoded body", "{}", []string{"application/json"}, "gzip", 415},
		{"no body", "", []string{"application/json"}, "", 400}, {"null", "null", []string{"application/json"}, "", 400},
		{"array", "[]", []string{"application/json"}, "", 400}, {"trailing json", "{} {}", []string{"application/json"}, "", 400},
		{"trailing garbage", "{}x", []string{"application/json"}, "", 400},
		{"unexpected key", `{"round":"x"}`, []string{"application/json"}, "", 400},
		{"invalid UTF-8", "{}" + string([]byte{0xff}), []string{"application/json"}, "", 400},
		{"empty object with whitespace", " {} ", []string{"application/json; charset=UTF-8"}, "", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := req("POST", makeInvite, ownerToken, strings.NewReader(tc.body))
			r.Header.Del("Content-Type")
			for _, v := range tc.media {
				r.Header.Add("Content-Type", v)
			}
			if tc.encoding != "" {
				r.Header.Set("Content-Encoding", tc.encoding)
			}
			check(t, serve(f.owner, r), tc.want)
		})
	}
	for _, unknownLength := range []bool{false, true} {
		oversized := strings.Repeat(" ", maxBodyBytes) + "{}"
		r := req("POST", makeInvite, ownerToken, strings.NewReader(oversized))
		if unknownLength {
			r.ContentLength = -1
			r.TransferEncoding = []string{"chunked"}
		}
		check(t, serve(f.owner, r), 413)
	}
	r := req("GET", ownerState, ownerToken, strings.NewReader("{}"))
	check(t, serve(f.owner, r), 400)
	r = req("GET", ownerState, ownerToken, nil)
	r.ContentLength = -1
	r.TransferEncoding = []string{"chunked"}
	check(t, serve(f.owner, r), 400)
}

func TestJoinValidatesFieldsWithoutConsumingInvitation(t *testing.T) {
	f := setup(t)
	i := f.invite(t)
	sdp := testSDP("recvonly")
	quoted := jsonBody(t, sdp)
	for _, body := range []string{
		`{"name":"viewer"}`, `{"sdp":` + quoted + `}`, `{"Name":"viewer","sdp":` + quoted + `}`,
		`{"name":"a","name":"b","sdp":` + quoted + `}`, `{"name":null,"sdp":` + quoted + `}`,
		`{"name":4,"sdp":` + quoted + `}`, `{"name":"a","sdp":{"sdp":"x"}}`,
		`{"name":"a","sdp":` + quoted + `,"track":"x"}`, `{"name":"` + string([]byte{0xff}) + `","sdp":` + quoted + `}`,
		jsonBody(t, map[string]string{"name": "  ", "sdp": sdp}),
		jsonBody(t, map[string]string{"name": "a" + string(rune(0x202e)) + "b", "sdp": sdp}),
		jsonBody(t, map[string]string{"name": strings.Repeat("界", 65), "sdp": sdp}),
		jsonBody(t, map[string]string{"name": "viewer", "sdp": testSDP("sendonly")}),
		jsonBody(t, map[string]string{"name": "viewer", "sdp": sdp + "m=audio 9 UDP/TLS/RTP/SAVPF 111" + crlf}),
	} {
		w := f.call(viewJoin, i.invite, body)
		check(t, w, 400)
		if strings.Contains(w.Body.String(), "fixture.local") || strings.Contains(w.Body.String(), i.invite) {
			t.Fatal("credential or SDP leaked in error")
		}
	}
	lease := f.join(t, i)
	for _, body := range []string{`{"round":""}`, `{"round":null}`, `{}`, `{"round":"x","round":"y"}`, jsonBody(t, map[string]string{"round": strings.Repeat("x", 129)})} {
		check(t, f.call(viewStop, lease, body), 400)
	}
	fields(t, f.strings(t, viewState, lease, ""), map[string]string{"phase": "pending", "round": i.round})
}

func TestViewerURLConstructorContract(t *testing.T) {
	const base = "ogvcast://192.168.1.4:8182/watch?cert="
	cert := base64.RawURLEncoding.EncodeToString([]byte("fixture DER bytes"))
	for _, target := range []string{base + cert, "ogvcast://10.0.0.1:1/watch?cert=" + cert, "ogvcast://172.31.9.1:65535/watch?cert=" + cert, watchURL, ownerOrigin + "/watch", "http://[::1]/watch", "http://localhost/watch"} {
		s := New(ownerToken, target)
		w := serve(s.OwnerAPI(), req("POST", makeInvite, ownerToken, strings.NewReader("{}")))
		check(t, w, 200)
		s.mu.Lock()
		s.clearLocked()
		s.mu.Unlock()
		var v map[string]string
		if json.Unmarshal(w.Body.Bytes(), &v) != nil || v["viewerURL"] != target {
			t.Fatal("constructor changed the watch address")
		}
		canonicalTicket(t, v["invite"])
	}
	for _, target := range []string{base, base + "Z", base + "AB", base + cert + "=", base + cert + "#", base + cert + "#invite=extra", base + cert + "&cert=" + cert, base + cert + "&port=1", base + "%41A", base + strings.Repeat("A", 16<<10),
		"ogvcast://user@192.168.1.4:81/watch?cert=" + cert, "ogvcast://192.168.1.4:080/watch?cert=" + cert, "ogvcast://192.168.1.4:0/watch?cert=" + cert, "ogvcast://192.168.1.4:65536/watch?cert=" + cert, "ogvcast://192.168.1.4/watch?cert=" + cert,
		"ogvcast://127.0.0.1:80/watch?cert=" + cert, "ogvcast://172.32.0.1:80/watch?cert=" + cert, "ogvcast://cast.example:80/watch?cert=" + cert, "ogvcast://[fd00::1]:80/watch?cert=" + cert, "ogvcast://192.168.1.4:81/%77atch?cert=" + cert, "http://192.168.1.4:81/watch",
	} {
		s := New(ownerToken, target)
		check(t, serve(s.OwnerAPI(), req("POST", makeInvite, ownerToken, strings.NewReader("{}"))), 500)
	}
}

func TestInvalidConfigurationFailsClosed(t *testing.T) {
	for _, watch := range []string{"", "/watch", "ftp://cast.example/watch", viewOrigin + "/share", viewOrigin + "/watch?x=1", watchURL + "#fragment", "https://username@cast.example/watch"} {
		s := New(ownerToken, watch)
		w := serve(s.OwnerAPI(), req("POST", makeInvite, ownerToken, strings.NewReader("{}")))
		check(t, w, 500)
		if !json.Valid(w.Body.Bytes()) || strings.Contains(w.Body.String(), "fragment") {
			t.Fatal("invalid error response")
		}
	}
	s := New("", watchURL)
	check(t, serve(s.OwnerAPI(), req("GET", ownerState, "", nil)), 401)
	check(t, serve(s.OwnerAPI(), req("GET", ownerState, ownerToken, nil)), 403)
}
