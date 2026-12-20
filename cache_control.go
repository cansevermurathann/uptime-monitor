package main

import (
	"net/http"
	"strings"
)

// Check the final response's directive, not a substring of a header value.
// Unknown directives are accepted when syntactically valid. This is a policy
// assertion, not a cache implementation or a proof of response freshness.
func cacheControlNoStore(headers http.Header) bool {
	found := false
	for name, values := range headers {
		if !strings.EqualFold(name, "Cache-Control") {
			continue
		}
		for _, value := range values {
			start := 0
			quoted, escaped := false, false
			for i := 0; i <= len(value); i++ {
				if i == len(value) || (value[i] == ',' && !quoted) {
					if quoted || escaped {
						return false
					}
					member := strings.Trim(value[start:i], " \t")
					start = i + 1
					// HTTP lists allow empty members.
					if member == "" {
						continue
					}
					directive, argument, valid := parseCacheDirective(member)
					if !valid {
						return false
					}
					if strings.EqualFold(directive, "no-store") {
						// RFC 9111 defines no argument for no-store.
						if argument {
							return false
						}
						found = true
					}
					continue
				}
				if escaped {
					escaped = false
				} else if quoted && value[i] == '\\' {
					escaped = true
				} else if value[i] == '"' {
					quoted = !quoted
				}
			}
		}
	}
	return found
}

// Parse token [ "=" ( token / quoted-string ) ]. OWS around "=" is
// tolerated, but malformed syntax anywhere fails the entire assertion.
func parseCacheDirective(member string) (string, bool, bool) {
	name, value, argument := strings.Cut(member, "=")
	name = strings.Trim(name, " \t")
	if !validHeaderName(name) {
		return "", false, false
	}
	if !argument {
		return name, false, true
	}
	value = strings.Trim(value, " \t")
	if validHeaderName(value) {
		return name, true, true
	}
	if len(value) < 2 || value[0] != '"' {
		return "", false, false
	}
	for i := 1; i < len(value); i++ {
		c := value[i]
		if c == '"' {
			return name, true, i == len(value)-1
		}
		if c == '\\' {
			i++
			if i == len(value) {
				return "", false, false
			}
			c = value[i]
		}
		// quoted-pair and qdtext both exclude controls other than HTAB.
		if (c < 32 && c != '\t') || c == 127 {
			return "", false, false
		}
	}
	return "", false, false
}
