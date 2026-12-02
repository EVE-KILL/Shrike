package frontend

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"
	"github.com/andybalholm/brotli"
)

func TestPublicHTMLContentNegotiation(t *testing.T) {
	for _, tc := range []struct {
		values []string
		br     bool
		plain  bool
	}{
		{nil, false, true},
		{[]string{""}, false, true},
		{[]string{"gzip, deflate"}, false, true},
		{[]string{"br, gzip"}, true, true},
		{[]string{"BR; Q=0.050, gzip"}, true, true},
		{[]string{"br;q=0.5", "identity;q=0.8"}, false, true},
		{[]string{"br;q=0.6, identity;q=0.5"}, true, true},
		{[]string{"br;q=0, *;q=1"}, false, true},
		{[]string{"br;q=1, br;q=0"}, false, true},
		{[]string{"gzip;q=1, identity;q=0"}, false, false},
		{[]string{"*;q=0, identity;q=0.2"}, false, true},
		{[]string{"*;q=0, br;q=0.2"}, true, false},
		{[]string{"*;q=0.5"}, true, true},
		{[]string{"br;q=NaN"}, false, true},
		{[]string{"br;q=1.001"}, false, true},
		{[]string{"br;q=0.0001"}, false, true},
	} {
		br, identity := acceptsHTMLBrotli(tc.values)
		if br != tc.br || identity != tc.plain {
			t.Errorf("%q: Brotli=%t identity=%t, want %t/%t", tc.values, br, identity, tc.br, tc.plain)
		}
	}
}

func TestRenderedPublicHTMLBrotliMatchesIdentityAndHEAD(t *testing.T) {
	s := &site{options: Options{Production: true}}
	public := Page{Content: home(), SharedCacheTTL: time.Minute}
	render := func(method string, enc string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, canonicalOrigin+"/", nil)
		r.Header.Set("Accept-Encoding", enc)
		w := httptest.NewRecorder()
		w.Header().Set("Vary", "Origin, ACCEPT-ENCODING")
		if err := s.render(w, r, public); err != nil {
			t.Fatal(err)
		}
		return w
	}
	identity := render("GET", "gzip")
	br := render("GET", "br, gzip")
	head := render("HEAD", "br, gzip")
	encodedSize := br.Body.Len()
	raw, err := io.ReadAll(brotli.NewReader(br.Body))
	if err != nil || !bytes.Equal(raw, identity.Body.Bytes()) {
		t.Fatalf("decoded public page differs from the identity representation: %v", err)
	}
	if identity.Header().Get("Content-Encoding") != "" || br.Header().Get("Content-Encoding") != "br" ||
		head.Header().Get("Content-Encoding") != "br" || head.Body.Len() != 0 {
		t.Fatal("incorrect GET or HEAD content encoding/body")
	}
	brLen, err := strconv.Atoi(br.Header().Get("Content-Length"))
	if err != nil || brLen != encodedSize || brLen >= len(raw) || brLen <= 0 || head.Header().Get("Content-Length") != strconv.Itoa(brLen) {
		t.Fatalf("encoded GET/HEAD lengths = %d/%s; identity = %d", brLen, head.Header().Get("Content-Length"), len(raw))
	}
	for _, resp := range []*httptest.ResponseRecorder{identity, br, head} {
		vary := strings.ToLower(strings.Join(resp.Header().Values("Vary"), ","))
		for _, name := range []string{"origin", "accept-encoding", "cookie", "authorization", "cache-control"} {
			if strings.Count(vary, name) != 1 {
				t.Fatalf("Vary %q should contain %s once", vary, name)
			}
		}
	}
	none := render("GET", "gzip, identity;q=0")
	if none.Code != http.StatusNotAcceptable || none.Body.Len() != 0 || none.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("no acceptable representation: %d %v", none.Code, none.Header())
	}
}

func TestRenderSkipsBrotliOutsideAnonymousPublicHTML(t *testing.T) {
	for _, tc := range []struct {
		name        string
		target      string
		request     http.Header
		response    http.Header
		development bool
		private     bool
		status      int
	}{
		{name: "cookie", request: http.Header{"Cookie": {"", "session=example"}}},
		{name: "empty cookie", request: http.Header{"Cookie": {""}}},
		{name: "authorization", request: http.Header{"Authorization": {"", "Bearer example"}}},
		{name: "sets cookie", response: http.Header{"Set-Cookie": {"theme=dark"}}},
		{name: "private response", response: http.Header{"Cache-Control": {"private"}}},
		{name: "no store response", response: http.Header{"Cache-Control": {"no-store"}}},
		{name: "no transform response", response: http.Header{"Cache-Control": {"public, No-Transform"}}},
		{name: "no transform request", request: http.Header{"Cache-Control": {"no-cache, no-transform"}}},
		{name: "range", request: http.Header{"Range": {"bytes=0-100"}}},
		{name: "pre-encoded", response: http.Header{"Content-Encoding": {"gzip"}}},
		{name: "etag", response: http.Header{"Etag": {"\"existing\""}}},
		{name: "tenant", target: "https://board.eve-kill.com/"},
		{name: "query", target: canonicalOrigin + "/?preview=1"},
		{name: "development", development: true},
		{name: "private page", private: true},
		{name: "error", status: http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := tc.target
			if target == "" {
				target = canonicalOrigin + "/"
			}
			r := httptest.NewRequest("GET", target, nil)
			for key, values := range tc.request {
				r.Header[key] = values
			}
			r.Header.Set("Accept-Encoding", "br, gzip")
			w := httptest.NewRecorder()
			for key, values := range tc.response {
				w.Header()[key] = values
			}
			s := &site{options: Options{Production: !tc.development}}
			page := Page{Content: home(), SharedCacheTTL: time.Minute, Status: tc.status}
			if tc.private {
				page.SharedCacheTTL = 0
			}
			if err := s.render(w, r, page); err != nil {
				t.Fatal(err)
			}
			if got := w.Header().Get("Content-Encoding"); got != tc.response.Get("Content-Encoding") {
				t.Errorf("unexpected encoding %q", got)
			}
			if (tc.name == "no transform response" || tc.name == "no transform request") && !headerHasDirective(w.Header().Values("Cache-Control"), "no-transform") {
				t.Error("response lost no-transform")
			}
		})
	}
}

func TestHTMLEncoderContentionAndBufferOwnership(t *testing.T) {
	pool := newHTMLEncoders(1)
	token := <-pool
	r := httptest.NewRequest("GET", canonicalOrigin+"/", nil)
	header := http.Header{}
	r.Header.Set("Accept-Encoding", "br")
	if out, status := pool.negotiate(header, r, nil); out != nil || status != 200 {
		t.Fatalf("busy encoder with identity available: %v %d", out, status)
	}
	r.Header.Set("Accept-Encoding", "br, identity;q=0")
	if out, status := pool.negotiate(header, r, nil); out != nil || status != 503 || header.Get("Retry-After") == "" {
		t.Fatalf("busy encoder with identity forbidden: %v %d", out, status)
	}
	pool <- token
	r.Header.Set("Accept-Encoding", "br")
	if out, status := pool.negotiate(header, r, []byte{'x'}); out != nil || status != http.StatusOK {
		t.Fatal("expanded output should use identity")
	}
	r.Header.Set("Accept-Encoding", "br, identity;q=0")
	out, status := pool.negotiate(header, r, []byte{'x'})
	if out == nil || status != http.StatusOK || header.Get("Content-Encoding") != "br" {
		t.Fatal("a client requiring Brotli must receive an acceptable representation even when larger")
	}
	templ.ReleaseBuffer(out)
	first := bytes.Repeat([]byte("first report\n"), 400)
	original, _ := pool.encode(first)
	if original == nil {
		t.Fatal("first report was not compressed")
	}
	defer templ.ReleaseBuffer(original)
	second, _ := pool.encode(bytes.Repeat([]byte("second report\n"), 400))
	if second == nil {
		t.Fatal("encoder was not available while the first response was being written")
	}
	defer templ.ReleaseBuffer(second)
	decoded, err := io.ReadAll(brotli.NewReader(original))
	if err != nil || !bytes.Equal(first, decoded) {
		t.Fatal("second response changed the first response's encoded bytes")
	}
}
