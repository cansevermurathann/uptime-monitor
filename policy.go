package main

import (
	"slices"
	"time"
)

type checkPolicy struct {
	expectedHTTPVersion string
	expectedStatuses    []int
	maxResponseAge      time.Duration
	maxLatency          time.Duration
	maxTotalLatency     time.Duration
	certExpiry          time.Duration
	certChainExpiry     time.Duration
}

// Fixed reason order also defines the stable diagnostic and metric vocabulary.
// Values never contain expected inputs, server values, or raw errors.
var failureReasonOrder = [...]string{
	"request", "status", "http_version", "response_headers", "body", "json",
	"response_age", "response_header_latency", "total_latency", "certificate_expiry", "certificate_chain_expiry",
}

// apply keeps the original state precedence, while collecting every failed
// policy with an available observation. Transport/body-read errors do not
// evaluate incomplete observations. Reapplying never aliases an old slice.
func (p checkPolicy) apply(result CheckResult, now time.Time) CheckResult {
	result.FailureReasons = nil
	if result.Error != "" {
		result.FailureReasons = []string{"request"}
		return result
	}
	result.State = "UP"
	add := func(failed bool, reason, state string) {
		if !failed {
			return
		}
		result.FailureReasons = append(result.FailureReasons, reason)
		if result.State == "UP" {
			result.State = state
		}
	}
	accepted := result.Status >= 200 && result.Status < 300
	if len(p.expectedStatuses) > 0 {
		accepted = slices.Contains(p.expectedStatuses, result.Status)
	}
	add(!accepted, "status", "DOWN")
	add(p.expectedHTTPVersion != "" && result.HTTPVersion != "HTTP/"+p.expectedHTTPVersion, "http_version", "MISMATCH")
	add(result.HeadersMatch != nil && !*result.HeadersMatch, "response_headers", "MISMATCH")
	add(result.BodyMatches != nil && !*result.BodyMatches, "body", "MISMATCH")
	add(result.JSONMatches != nil && !*result.JSONMatches, "json", "MISMATCH")
	add(!responseAgeWithinBudget(result.ResponseAgeSeconds, p.maxResponseAge), "response_age", "MISMATCH")
	add(p.maxLatency > 0 && result.DurationMS > float64(p.maxLatency)/float64(time.Millisecond), "response_header_latency", "SLOW")
	add(p.maxTotalLatency > 0 && result.TotalDurationMS > float64(p.maxTotalLatency)/float64(time.Millisecond), "total_latency", "SLOW")
	add(p.certExpiry > 0 && result.TLSExpiresAt != nil && !result.TLSExpiresAt.After(now.Add(p.certExpiry)), "certificate_expiry", "EXPIRING")
	add(p.certChainExpiry > 0 && result.TLSChainExpiresAt != nil && !result.TLSChainExpiresAt.After(now.Add(p.certChainExpiry)), "certificate_chain_expiry", "EXPIRING")
	return result
}
