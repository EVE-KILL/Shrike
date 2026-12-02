package frontend

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"strings"

	"github.com/a-h/templ"
	"github.com/andybalholm/brotli"
	"github.com/eve-kill/shrike/internal/telemetry"
)

// A slot serves either coding. The process can run at most two encodes at
// once, and releases the slot before writing the request's output buffer.
type htmlEncoder struct {
	br *brotli.Writer
	gz *gzip.Writer
}

type htmlEncoders chan htmlEncoder

var publicHTMLEncoders = newHTMLEncoders(2)

func newHTMLEncoders(limit int) htmlEncoders {
	pool := make(htmlEncoders, limit)
	for range limit {
		pool <- htmlEncoder{}
	}
	return pool
}

// negotiate handles full, shared HTML documents only. The caller owns any
// returned buffer until it has written the response.
func (pool htmlEncoders) negotiate(header http.Header, r *http.Request, body []byte) (*bytes.Buffer, int) {
	if (r.Method != http.MethodGet && r.Method != http.MethodHead) ||
		r.URL.RawQuery != "" || r.URL.ForceQuery || header.Get("Content-Encoding") != "" ||
		header.Get("Content-Range") != "" || header.Get("ETag") != "" ||
		headerHasDirective(header.Values("Cache-Control"), "no-transform") {
		return nil, http.StatusOK
	}
	addHTMLVary(header, "Accept-Encoding")
	addHTMLVary(header, "Cache-Control")
	if len(r.Header.Values("Range")) > 0 || headerHasDirective(r.Header.Values("Cache-Control"), "no-transform") {
		return nil, http.StatusOK
	}
	coding, identityAllowed := preferredHTMLCoding(r.Header.Values("Accept-Encoding"))
	output, busy := "identity", false
	defer func() {
		telemetry.RecordPublicHTMLEncoding(r.Context(), len(body), output, busy)
	}()
	if coding != "" {
		var encoded *bytes.Buffer
		encoded, busy = pool.encode(coding, body)
		if encoded != nil {
			if encoded.Len() < len(body) || !identityAllowed {
				header.Set("Content-Encoding", coding)
				output = coding
				return encoded, http.StatusOK
			}
			templ.ReleaseBuffer(encoded)
		}
	}
	if !identityAllowed {
		output = "none"
		if busy {
			header.Set("Retry-After", "1")
			return nil, http.StatusServiceUnavailable
		}
		return nil, http.StatusNotAcceptable
	}
	return nil, http.StatusOK
}

func (pool htmlEncoders) encode(coding string, body []byte) (encoded *bytes.Buffer, busy bool) {
	var slot htmlEncoder
	select {
	case slot = <-pool:
	default:
		return nil, true
	}
	out := templ.GetBuffer()
	var writer io.WriteCloser
	if coding == "gzip" {
		if slot.gz == nil {
			slot.gz = gzip.NewWriter(out)
		} else {
			slot.gz.Reset(out)
		}
		writer = slot.gz
	} else {
		if slot.br == nil {
			slot.br = brotli.NewWriterOptions(out, brotli.WriterOptions{Quality: 5, LGWin: 18})
		} else {
			slot.br.Reset(out)
		}
		writer = slot.br
	}
	_, writeErr := writer.Write(body)
	closeErr := writer.Close()
	if coding == "gzip" {
		// gzip.Close retains its destination. Drop the reference before the
		// response is written so an idle slot cannot retain a large body.
		slot.gz.Reset(io.Discard)
	}
	pool <- slot
	if writeErr != nil || closeErr != nil {
		templ.ReleaseBuffer(out)
		return nil, false
	}
	return out, false
}

// Explicit codings override wildcards. Prefer Brotli when weights tie, but
// honor an explicit higher preference for gzip or for unencoded content.
func preferredHTMLCoding(values []string) (coding string, identityAllowed bool) {
	br, gz, identity, wildcard := -1, -1, -1, -1
	for _, line := range values {
		for member := range strings.SplitSeq(line, ",") {
			name, params, hasParams := strings.Cut(member, ";")
			var dest *int
			switch strings.ToLower(strings.TrimSpace(name)) {
			case "br":
				dest = &br
			case "gzip":
				dest = &gz
			case "identity":
				dest = &identity
			case "*":
				dest = &wildcard
			default:
				continue
			}
			weight := 1000
			if hasParams {
				weight = codingWeight(params)
			}
			if *dest < 0 || weight < *dest {
				*dest = weight
			}
		}
	}
	if br < 0 {
		br = wildcard
	}
	if gz < 0 {
		gz = wildcard
	}
	if identity < 0 && wildcard == 0 {
		identity = 0
	}
	if br > 0 && br >= gz && br >= identity {
		return "br", identity != 0
	}
	if gz > 0 && gz >= identity {
		return "gzip", identity != 0
	}
	return "", identity != 0
}

func codingWeight(params string) int {
	key, value, ok := strings.Cut(params, "=")
	if !ok || !strings.EqualFold(strings.TrimSpace(key), "q") {
		return 0
	}
	whole, fraction, _ := strings.Cut(strings.TrimSpace(value), ".")
	if (whole != "0" && whole != "1") || len(fraction) > 3 {
		return 0
	}
	weight := 0
	scale := 100
	for _, digit := range fraction {
		if digit < '0' || digit > '9' {
			return 0
		}
		weight += int(digit-'0') * scale
		scale /= 10
	}
	if whole == "1" {
		if weight != 0 {
			return 0
		}
		return 1000
	}
	return weight
}

func headerHasDirective(lines []string, name string) bool {
	for _, line := range lines {
		for item := range strings.SplitSeq(line, ",") {
			key, _, _ := strings.Cut(item, "=")
			if strings.EqualFold(strings.TrimSpace(key), name) {
				return true
			}
		}
	}
	return false
}

func hasHeaderValue(lines []string) bool {
	for _, line := range lines {
		if line != "" {
			return true
		}
	}
	return false
}

func addHTMLVary(header http.Header, name string) {
	values := header.Values("Vary")
	if !headerHasDirective(values, "*") && !headerHasDirective(values, name) {
		header.Add("Vary", name)
	}
}
