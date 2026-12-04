package main

import (
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"strings"
)

// Transport decodes gzip only when it added Accept-Encoding itself. Explicit
// request headers leave the encoding intact, so normalize it here too. Bounds
// apply to decoded bytes, not the compressed Content-Length. The caller owns
// and closes the response body, retaining the request's timeout and context.
func readAssertionBody(response *http.Response, limit int64) ([]byte, error) {
	encoding := strings.TrimSpace(strings.Join(response.Header.Values("Content-Encoding"), ","))
	var reader io.Reader = response.Body
	switch {
	case encoding == "", strings.EqualFold(encoding, "identity"):
	case strings.EqualFold(encoding, "gzip"):
		decoded, err := gzip.NewReader(response.Body)
		if err != nil {
			return nil, err
		}
		defer decoded.Close()
		reader = decoded
	default:
		// Do not search encoded bytes or expose an untrusted encoding value.
		return nil, errors.New("unsupported response content encoding")
	}
	return io.ReadAll(io.LimitReader(reader, limit))
}
