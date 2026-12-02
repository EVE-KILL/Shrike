package frontend

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"
	"github.com/andybalholm/brotli"
	"github.com/eve-kill/shrike/internal/config"
	"github.com/eve-kill/shrike/internal/telemetry"
	"github.com/getsentry/sentry-go"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

func TestPublicHTMLContentNegotiation(t *testing.T) {
	for _, tc := range []struct {
		values []string
		coding string
		plain  bool
	}{
		{nil, "", true},
		{[]string{""}, "", true},
		{[]string{"gzip, deflate"}, "gzip", true},
		{[]string{"br, gzip"}, "br", true},
		{[]string{"GZIP; Q=0.050, br;q=0.01"}, "gzip", true},
		{[]string{"br;q=0.5, gzip;q=0.6", "identity;q=0.8"}, "", true},
		{[]string{"br;q=0.6, identity;q=0.5"}, "br", true},
		{[]string{"br;q=0, *;q=1"}, "gzip", true},
		{[]string{"gzip;q=0, *;q=1"}, "br", true},
		{[]string{"gzip;q=0, br;q=0, *;q=1"}, "", true},
		{[]string{"br;q=1, br;q=0"}, "", true},
		{[]string{"gzip;q=1", "gzip;q=0"}, "", true},
		{[]string{"gzip;q=1, identity;q=0"}, "gzip", false},
		{[]string{"*;q=0, identity;q=0.2"}, "", true},
		{[]string{"*;q=0, br;q=0.2"}, "br", false},
		{[]string{"*;q=0.5"}, "br", true},
		{[]string{"*;q=0"}, "", false},
		{[]string{"br;q=NaN"}, "", true},
		{[]string{"gzip;q=1.001"}, "", true},
		{[]string{"br;q=0.0001"}, "", true},
	} {
		coding, identity := preferredHTMLCoding(tc.values)
		if coding != tc.coding || identity != tc.plain {
			t.Errorf("%q: coding=%q identity=%t, want %q/%t", tc.values, coding, identity, tc.coding, tc.plain)
		}
	}
}

func TestRenderedPublicHTMLMatchesIdentityAndHEAD(t *testing.T) {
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
	identity := render("GET", "identity")
	if identity.Header().Get("Content-Encoding") != "" || identity.Header().Get("Content-Length") != strconv.Itoa(identity.Body.Len()) {
		t.Fatal("invalid identity representation")
	}
	for _, coding := range []string{"br", "gzip"} {
		get, head := render("GET", coding), render("HEAD", coding)
		encodedSize := get.Body.Len()
		var reader io.Reader
		if coding == "br" {
			reader = brotli.NewReader(get.Body)
		} else {
			gz, err := gzip.NewReader(get.Body)
			if err != nil {
				t.Fatal(err)
			}
			defer gz.Close()
			reader = gz
		}
		raw, err := io.ReadAll(reader)
		if err != nil || !bytes.Equal(raw, identity.Body.Bytes()) {
			t.Fatalf("%s decoded public page differs from identity: %v", coding, err)
		}
		if get.Header().Get("Content-Encoding") != coding || head.Header().Get("Content-Encoding") != coding || head.Body.Len() != 0 {
			t.Fatalf("incorrect %s GET or HEAD content encoding/body", coding)
		}
		if length := strconv.Itoa(encodedSize); get.Header().Get("Content-Length") != length || head.Header().Get("Content-Length") != length || encodedSize >= len(raw) || encodedSize <= 0 {
			t.Fatalf("incorrect %s GET/HEAD lengths, encoded=%d raw=%d", coding, encodedSize, len(raw))
		}
		for _, resp := range []*httptest.ResponseRecorder{identity, get, head} {
			vary := strings.ToLower(strings.Join(resp.Header().Values("Vary"), ","))
			for _, name := range []string{"origin", "accept-encoding", "cookie", "authorization", "cache-control"} {
				if strings.Count(vary, name) != 1 {
					t.Fatalf("Vary %q should contain %s once", vary, name)
				}
			}
		}
	}
	none := render("GET", "deflate, identity;q=0")
	if none.Code != http.StatusNotAcceptable || none.Body.Len() != 0 || none.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("no acceptable representation: %d %v", none.Code, none.Header())
	}
}

func TestRenderSkipsEncodingOutsideAnonymousPublicHTML(t *testing.T) {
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
			r.Header.Set("Accept-Encoding", "gzip")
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
	for _, coding := range []string{"br", "gzip"} {
		r.Header.Set("Accept-Encoding", coding)
		if out, status := pool.negotiate(header, r, nil); out != nil || status != 200 {
			t.Fatalf("busy shared encoder with %s and identity available: %v %d", coding, out, status)
		}
		r.Header.Set("Accept-Encoding", coding+", identity;q=0")
		if out, status := pool.negotiate(header, r, nil); out != nil || status != 503 || header.Get("Retry-After") == "" {
			t.Fatalf("busy shared encoder with %s and identity forbidden: %v %d", coding, out, status)
		}
	}
	pool <- token
	r.Header.Set("Accept-Encoding", "br")
	if out, status := pool.negotiate(header, r, []byte{'x'}); out != nil || status != http.StatusOK {
		t.Fatal("expanded output should use identity")
	}
	for _, coding := range []string{"br", "gzip"} {
		header = http.Header{}
		r.Header.Set("Accept-Encoding", coding+", identity;q=0")
		out, status := pool.negotiate(header, r, []byte{'x'})
		if out == nil || status != http.StatusOK || header.Get("Content-Encoding") != coding {
			t.Fatalf("a client requiring %s must receive an acceptable representation even when larger", coding)
		}
		templ.ReleaseBuffer(out)
	}
	first := bytes.Repeat([]byte("first report\n"), 400)
	original, _ := pool.encode("br", first)
	if original == nil {
		t.Fatal("first report was not compressed")
	}
	defer templ.ReleaseBuffer(original)
	second, _ := pool.encode("gzip", bytes.Repeat([]byte("second report\n"), 400))
	if second == nil {
		t.Fatal("encoder was not available while the first response was being written")
	}
	defer templ.ReleaseBuffer(second)
	decoded, err := io.ReadAll(brotli.NewReader(original))
	if err != nil || !bytes.Equal(first, decoded) {
		t.Fatal("second response changed the first response's encoded bytes")
	}
}

func TestPublicHTMLEncodingCompletionLog(t *testing.T) {
	oldHub := sentry.CurrentHub().Clone()
	rt, err := telemetry.Init(telemetry.Options{Config: &config.Config{
		SentryDSN: "https://test@o1.ingest.sentry.io/42", SentryLogLevel: "info", SentryTracesSampleRate: 1,
	}, Service: "test", Transport: &sentry.MockTransport{}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		rt.Close()
		sentry.CurrentHub().BindClient(oldHub.Client())
		sentry.CurrentHub().Scope().Clear()
	}()
	var logs bytes.Buffer
	oldLog := log.Logger
	log.Logger = zerolog.New(&logs)
	defer func() { log.Logger = oldLog }()
	s := &site{options: Options{Production: true}}
	handle := telemetry.HTTP("frontend", s.pageHandler(func(*http.Request) (Page, error) {
		return Page{Content: home(), SharedCacheTTL: time.Minute}, nil
	}))
	var rendered int
	for _, tc := range []struct {
		coding, want  string
		private, busy bool
	}{
		{"identity", "identity", false, false},
		{"gzip", "gzip", false, false},
		{"br", "br", false, false},
		{"gzip", "identity", false, true},
		{"gzip", "", true, false},
	} {
		logs.Reset()
		r := httptest.NewRequest("GET", canonicalOrigin+"/", nil)
		r.Header.Set("Accept-Encoding", tc.coding)
		if tc.private {
			r.Header.Set("Cookie", "test=private-marker")
		}
		w := httptest.NewRecorder()
		if tc.busy {
			first, second := <-publicHTMLEncoders, <-publicHTMLEncoders
			handle.ServeHTTP(w, r)
			publicHTMLEncoders <- first
			publicHTMLEncoders <- second
		} else {
			handle.ServeHTTP(w, r)
		}
		var event map[string]any
		if err := json.Unmarshal(logs.Bytes(), &event); err != nil || event["message"] != "HTTP request completed" || strings.Contains(logs.String(), "private-marker") {
			t.Fatalf("expected one safe completion event: %v", err)
		}
		if tc.private {
			for _, key := range []string{"html_rendered_bytes", "html_encoding", "html_encoder_busy"} {
				if _, exists := event[key]; exists {
					t.Fatalf("private page recorded %s", key)
				}
			}
			continue
		}
		if tc.coding == "identity" {
			rendered = w.Body.Len()
		}
		if rendered <= 0 || event["html_rendered_bytes"] != float64(rendered) || event["html_encoding"] != tc.want || event["html_encoder_busy"] != tc.busy {
			t.Fatalf("incorrect public representation in completion event: %v", event)
		}
	}
}
