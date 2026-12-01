package main

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// The callback is immutable and safe to share across concurrent checks. Limits
// apply to each original request's chain, not to the whole batch.
func redirectPolicy(maxRedirects int) func(*http.Request, []*http.Request) error {
	return func(next *http.Request, via []*http.Request) error {
		if len(via) == 0 || len(via) > maxRedirects || next.URL.User != nil || !sameOrigin(via[0].URL, next.URL) {
			return http.ErrUseLastResponse
		}
		return nil
	}
}

func sameOrigin(first, next *url.URL) bool {
	if first == nil || next == nil || first.Hostname() == "" || next.Hostname() == "" {
		return false
	}
	scheme := strings.ToLower(first.Scheme)
	if (scheme != "http" && scheme != "https") || !strings.EqualFold(scheme, next.Scheme) {
		return false
	}
	host, nextHost := first.Hostname(), next.Hostname()
	// Interface-zone names are case sensitive even though DNS hostnames are not.
	if strings.Contains(host, "%") || strings.Contains(nextHost, "%") {
		if host != nextHost {
			return false
		}
	} else if !strings.EqualFold(host, nextHost) {
		return false
	}
	port, ok := originPort(first)
	nextPort, nextOK := originPort(next)
	return ok && nextOK && port == nextPort
}

func originPort(u *url.URL) (uint64, bool) {
	if u.Port() == "" {
		if strings.EqualFold(u.Scheme, "https") {
			return 443, true
		}
		return 80, true
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	return port, err == nil
}
