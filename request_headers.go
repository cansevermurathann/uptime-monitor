package main

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
)

const maxRequestHeadersBytes = 64 * 1024

// Diagnostics must never repeat the path, parser input, field names, or values.
func loadRequestHeaders(path string) (http.Header, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.New("request-headers file could not be opened")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxRequestHeadersBytes+1))
	if err != nil {
		return nil, errors.New("request-headers file must be readable and at most 64 KiB")
	}
	return parseRequestHeaders(data)
}

// Keep validation independent of filesystem access so fuzzing can exercise
// untrusted header configuration without creating files or making requests.
func parseRequestHeaders(data []byte) (http.Header, error) {
	if len(data) > maxRequestHeadersBytes {
		return nil, errors.New("request-headers file must be readable and at most 64 KiB")
	}
	value, err := decodeStrictJSON(data)
	fields, ok := value.(map[string]any)
	if err != nil || !ok || len(fields) == 0 {
		return nil, errors.New("request-headers requires a nonempty JSON object with unique field names and string values")
	}
	headers := make(http.Header, len(fields))
	for name, raw := range fields {
		value, ok := raw.(string)
		canonical := http.CanonicalHeaderKey(name)
		if !ok || !validHeaderName(name) || forbiddenRequestHeader(canonical) || headers[canonical] != nil {
			return nil, errors.New("request-headers contains an invalid, reserved, or duplicate field")
		}
		for i := 0; i < len(value); i++ {
			if (value[i] < 32 && value[i] != '\t') || value[i] == 127 {
				return nil, errors.New("request-headers contains an invalid field value")
			}
		}
		headers.Set(canonical, value)
	}
	return headers, nil
}

func forbiddenRequestHeader(name string) bool {
	switch name {
	case "Host", "Content-Length", "Transfer-Encoding", "Connection", "Trailer",
		"Proxy-Authorization", "Proxy-Connection", "Keep-Alive", "Upgrade", "Te":
		return true
	}
	return false
}

// Immutable after construction. Clone before injecting so workers and redirect
// handling never mutate a caller's request or share a mutable header map.
type requestHeaderTransport struct {
	base    http.RoundTripper
	headers http.Header
	origin  *url.URL
}

func (t *requestHeaderTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !sameOrigin(t.origin, req.URL) || req.URL.User != nil {
		return nil, errors.New("request headers cannot be sent outside the configured origin")
	}
	outgoing := req.Clone(req.Context())
	if outgoing.Header == nil {
		outgoing.Header = make(http.Header)
	}
	for name, values := range t.headers {
		outgoing.Header[name] = append([]string(nil), values...)
	}
	return t.base.RoundTrip(outgoing)
}

func (t *requestHeaderTransport) CloseIdleConnections() {
	if closer, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}
