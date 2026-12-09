package main

import (
	"errors"
	"mime"
	"net/http"
	"strings"
)

// Return generic diagnostics: supplied header values can contain private data.
func parseContentTypeExpectation(raw string) (*headerExpectation, error) {
	if raw == "" {
		return nil, nil
	}
	mediaType, params, err := mime.ParseMediaType(raw)
	major, minor, slash := strings.Cut(mediaType, "/")
	if err != nil || len(raw) > 256 || len(params) != 0 || strings.ContainsAny(raw, ";\r\n") || !slash || major == "" || minor == "" || strings.ContainsAny(mediaType, "*") {
		return nil, errors.New("expect-content-type requires one concrete type/subtype without parameters (at most 256 bytes)")
	}
	return &headerExpectation{name: "Content-Type", value: mediaType, mediaType: true}, nil
}

func contentTypeMatches(headers http.Header, expected string) bool {
	// Content-Type is a singleton. Do not accept one matching field among
	// conflicting duplicates or interpret a comma-separated list as a type.
	values := headers.Values("Content-Type")
	if len(values) != 1 {
		return false
	}
	actual, _, err := mime.ParseMediaType(values[0])
	return err == nil && actual == expected
}
