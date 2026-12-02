package frontend

import (
	"bytes"
	"net/http"
	"strings"

	"github.com/a-h/templ"
	"github.com/andybalholm/brotli"
)

// Each writer owns several MiB of working memory. Keep at most two per
// process and return them before sending the request's separate output buffer.
type htmlEncoders chan *brotli.Writer

var publicHTMLEncoders = newHTMLEncoders(2)

func newHTMLEncoders(limit int) htmlEncoders {
	pool := make(htmlEncoders, limit)
	for range limit {
		pool <- nil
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
	br, identity := acceptsHTMLBrotli(r.Header.Values("Accept-Encoding"))
	if br {
		encoded, busy := pool.encode(body)
		if encoded != nil {
			if encoded.Len() < len(body) || !identity {
				header.Set("Content-Encoding", "br")
				return encoded, http.StatusOK
			}
			templ.ReleaseBuffer(encoded)
		}
		if busy && !identity {
			header.Set("Retry-After", "1")
			return nil, http.StatusServiceUnavailable
		}
	}
	if !identity {
		return nil, http.StatusNotAcceptable
	}
	return nil, http.StatusOK
}

func (pool htmlEncoders) encode(body []byte) (encoded *bytes.Buffer, busy bool) {
	var writer *brotli.Writer
	select {
	case writer = <-pool:
	default:
		return nil, true
	}
	out := templ.GetBuffer()
	if writer == nil {
		writer = brotli.NewWriterOptions(out, brotli.WriterOptions{Quality: 5, LGWin: 18})
	} else {
		writer.Reset(out)
	}
	_, writeErr := writer.Write(body)
	closeErr := writer.Close()
	pool <- writer
	if writeErr != nil || closeErr != nil {
		templ.ReleaseBuffer(out)
		return nil, false
	}
	return out, false
}

// An explicitly weighted coding overrides the wildcard. Identity is normally
// acceptable, but clients may exclude it or prefer it over Brotli.
func acceptsHTMLBrotli(values []string) (preferBrotli, identityAllowed bool) {
	br, identity, wildcard := -1, -1, -1
	for _, line := range values {
		for member := range strings.SplitSeq(line, ",") {
			name, params, hasParams := strings.Cut(member, ";")
			var dest *int
			switch strings.ToLower(strings.TrimSpace(name)) {
			case "br":
				dest = &br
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
	if identity < 0 && wildcard == 0 {
		identity = 0
	}
	return br > 0 && br >= identity, identity != 0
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
