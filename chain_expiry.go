package main

import (
	"crypto/x509"
	"time"
)

// A path lasts only as long as its earliest-expiring certificate. When Go
// verifies alternative paths, use the one with the latest such horizon: an
// expiring alternative must not hide a longer-lived valid path. Never derive
// trust from the unverified certificates sent by the server.
func verifiedChainExpiry(chains [][]*x509.Certificate) *time.Time {
	var best *time.Time
	for _, chain := range chains {
		var earliest time.Time
		valid := len(chain) > 0
		for _, certificate := range chain {
			if certificate == nil || certificate.NotAfter.IsZero() {
				valid = false
				break
			}
			expiry := certificate.NotAfter.UTC()
			if earliest.IsZero() || expiry.Before(earliest) {
				earliest = expiry
			}
		}
		if valid && (best == nil || earliest.After(*best)) {
			value := earliest
			best = &value
		}
	}
	return best
}
