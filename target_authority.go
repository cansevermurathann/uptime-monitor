package main

import (
	"net/netip"
	"net/url"
	"strings"
)

// Parsing a URL checks port spelling, but does not enforce the usable TCP port
// range or require bracketed hosts to be IPv6 literals. Validate without
// normalizing or decoding the original request path/query a second time.
func validTargetAuthority(u *url.URL) bool {
	if u == nil || u.Hostname() == "" {
		return false
	}
	port, ok := originPort(u)
	if !ok || port == 0 || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if strings.HasPrefix(u.Host, "[") {
		address, err := netip.ParseAddr(u.Hostname())
		return err == nil && address.Is6()
	}
	return !strings.Contains(u.Hostname(), ":")
}
