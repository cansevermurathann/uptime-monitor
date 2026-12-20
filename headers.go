package main

import (
	"errors"
	"net/http"
	"strings"
)

type headerExpectation struct {
	name, value  string
	mediaType    bool
	absent       bool
	cacheNoStore bool
}

// Validate before any network request; never include supplied values in errors.
func parseHeaderExpectations(raw []string) ([]headerExpectation, error) {
	var expectations []headerExpectation
	for _, entry := range raw {
		name, value, found := strings.Cut(entry, ":")
		if !found || !validHeaderName(name) || strings.ContainsAny(value, "\r\n") {
			return nil, errors.New("expect-header requires a valid HTTP field name followed by :VALUE without line breaks")
		}
		value = strings.Trim(value, " \t")
		for i := 0; i < len(value); i++ {
			if (value[i] < 32 && value[i] != '\t') || value[i] == 127 {
				return nil, errors.New("expect-header value contains an invalid control character")
			}
		}
		expectations = append(expectations, headerExpectation{name: http.CanonicalHeaderKey(name), value: value})
	}
	return expectations, nil
}

// Parse the absence assertions after exact/media-type assertions so impossible
// combinations fail before requests. Errors never echo operator-supplied data.
func parseAbsentHeaderExpectations(raw []string, required []headerExpectation) ([]headerExpectation, error) {
	requiredNames := make(map[string]bool, len(required))
	for _, expected := range required {
		requiredNames[http.CanonicalHeaderKey(expected.name)] = true
	}
	seen := make(map[string]bool, len(raw))
	var absent []headerExpectation
	for _, name := range raw {
		if !validHeaderName(name) {
			return nil, errors.New("expect-header-absent requires a valid HTTP field name")
		}
		name = http.CanonicalHeaderKey(name)
		switch name {
		case "Content-Encoding", "Content-Length", "Transfer-Encoding", "Trailer":
			return nil, errors.New("expect-header-absent does not support transport-managed Content-Encoding, Content-Length, Transfer-Encoding or Trailer fields")
		}
		if requiredNames[name] {
			return nil, errors.New("a response header cannot be both required and absent")
		}
		if !seen[name] {
			absent = append(absent, headerExpectation{name: name, absent: true})
			seen[name] = true
		}
	}
	return absent, nil
}

// Actual empty field values are still present. A nil/zero-value slice does not
// represent a received field line. Fold names even in noncanonical Header maps.
func responseHeaderPresent(headers http.Header, name string) bool {
	for actual, values := range headers {
		if len(values) > 0 && strings.EqualFold(actual, name) {
			return true
		}
	}
	return false
}

func validHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || strings.ContainsRune("!#$%&'*+-.^_`|~", rune(c)) {
			continue
		}
		return false
	}
	return true
}

// Exact expectations match complete field values without splitting commas.
// Media-type expectations instead validate one Content-Type and its parameters.
func headersMatch(headers http.Header, expectations []headerExpectation) bool {
	for _, expected := range expectations {
		if expected.absent {
			if responseHeaderPresent(headers, expected.name) {
				return false
			}
			continue
		}
		if expected.cacheNoStore {
			if !cacheControlNoStore(headers) {
				return false
			}
			continue
		}
		if expected.mediaType {
			if !contentTypeMatches(headers, expected.value) {
				return false
			}
			continue
		}
		found := false
		for _, actual := range headers.Values(expected.name) {
			if strings.Trim(actual, " \t") == expected.value {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
