package main

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Emit each metric family as one group with metadata before samples. Labels use
// only sanitized display URLs and a stable input ordinal, never error text.
func writePrometheus(out io.Writer, results []CheckResult, completedAt time.Time) error {
	metrics := []struct {
		name, help string
		value      func(CheckResult) string
		state      bool
	}{
		{"uptime_monitor_target_success", "Whether all enabled checks passed (1 for UP, 0 otherwise).", func(r CheckResult) string {
			if r.State == "UP" {
				return "1"
			}
			return "0"
		}, false},
		{"uptime_monitor_http_status_code", "Received HTTP status code, or 0 when no response was accepted.", func(r CheckResult) string { return strconv.Itoa(r.Status) }, false},
		{"uptime_monitor_json_body_too_large", "Whether a completed JSON assertion read exceeded the 64 KiB decoded-body limit (1) or not (0); absent when no complete JSON read was observed.", func(r CheckResult) string {
			if r.JSONBodyTooLarge == nil {
				return ""
			}
			if *r.JSONBodyTooLarge {
				return "1"
			}
			return "0"
		}, false},
		{"uptime_monitor_response_age_seconds", "Final response Age field in seconds, saturated at 2^31; absent when missing, ambiguous or invalid. Not a freshness verdict.", func(r CheckResult) string {
			if r.ResponseAgeSeconds == nil || *r.ResponseAgeSeconds < 0 || *r.ResponseAgeSeconds > responseAgeLimit {
				return ""
			}
			return strconv.FormatInt(*r.ResponseAgeSeconds, 10)
		}, false},
		{"uptime_monitor_redirects_followed", "Number of followed redirects before the final accepted HTTP response; absent when no complete response chain was observed.", func(r CheckResult) string {
			if r.RedirectCount == nil || *r.RedirectCount < 0 || *r.RedirectCount > maxRedirectsLimit {
				return ""
			}
			return strconv.Itoa(*r.RedirectCount)
		}, false},
		{"uptime_monitor_retry_after_seconds", "Server-advised wait from a final 429/503 response; absent when missing, ambiguous or invalid. No automatic retry is performed.", func(r CheckResult) string {
			if r.RetryAfterSeconds == nil {
				return ""
			}
			return strconv.FormatInt(*r.RetryAfterSeconds, 10)
		}, false},
		{"uptime_monitor_response_header_duration_seconds", "Time to response headers or request failure, excluding the worker queue.", func(r CheckResult) string { return metricFloat(r.DurationMS / 1000) }, false},
		{"uptime_monitor_first_response_byte_duration_seconds", "Time from check start to the first observed response-header byte across all attempts; absent when not observed.", func(r CheckResult) string {
			if r.FirstByteMS == nil {
				return ""
			}
			return metricFloat(*r.FirstByteMS / 1000)
		}, false},
		{"uptime_monitor_check_duration_seconds", "Total check duration, including any configured body read, excluding the worker queue.", func(r CheckResult) string { return metricFloat(r.TotalDurationMS / 1000) }, false},
		{"uptime_monitor_tls_expiry_timestamp_seconds", "Server leaf certificate expiry Unix time when a verified TLS response was received.", func(r CheckResult) string {
			if r.TLSExpiresAt == nil {
				return ""
			}
			return strconv.FormatInt(r.TLSExpiresAt.Unix(), 10)
		}, false},
		{"uptime_monitor_tls_chain_expiry_timestamp_seconds", "Latest expiry horizon among verified certificate paths, including each path's trust anchor.", func(r CheckResult) string {
			if r.TLSChainExpiresAt == nil {
				return ""
			}
			return strconv.FormatInt(r.TLSChainExpiresAt.Unix(), 10)
		}, false},
		{"uptime_monitor_connection_reused", "Whether the last acquired connection was reused (1) or new (0); absent when not observed.", func(r CheckResult) string {
			if r.ConnectionReused == nil {
				return ""
			}
			if *r.ConnectionReused {
				return "1"
			}
			return "0"
		}, false},
		{"uptime_monitor_target_state", "Current result state; one sample with value 1 per configured target.", func(r CheckResult) string { return "1" }, true},
	}
	for _, metric := range metrics {
		if _, err := fmt.Fprintf(out, "# HELP %s %s\n# TYPE %s gauge\n", metric.name, metric.help, metric.name); err != nil {
			return err
		}
		for i, result := range results {
			value := metric.value(result)
			if value == "" {
				continue
			} // No fabricated zero for absent observations.
			labels := fmt.Sprintf("target=\"%s\",check_index=\"%d\"", escapeMetricLabel(result.URL), i+1)
			if metric.state {
				labels += ",state=\"" + escapeMetricLabel(result.State) + "\""
			}
			if _, err := fmt.Fprintf(out, "%s{%s} %s\n", metric.name, labels, value); err != nil {
				return err
			}
		}
	}
	if err := writeFailureReasons(out, results); err != nil {
		return err
	}
	if err := writeHTTPVersionInfo(out, results); err != nil {
		return err
	}
	if err := writeTLSKeyExchangeInfo(out, results); err != nil {
		return err
	}
	if err := writeTLSConnectionInfo(out, results); err != nil {
		return err
	}
	_, err := fmt.Fprintf(out, "# HELP uptime_monitor_batch_completed_timestamp_seconds Unix time when the network phase completed.\n# TYPE uptime_monitor_batch_completed_timestamp_seconds gauge\nuptime_monitor_batch_completed_timestamp_seconds %d\n", completedAt.Unix())
	return err
}

func metricFloat(value float64) string { return strconv.FormatFloat(value, 'g', -1, 64) }

func escapeMetricLabel(value string) string {
	return strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "\n", "\\n").Replace(strings.ToValidUTF8(value, "\uFFFD"))
}

// An info gauge describes an observed verified handshake; absence is not zero.
func writeTLSConnectionInfo(out io.Writer, results []CheckResult) error {
	if _, err := fmt.Fprint(out, "# HELP uptime_monitor_tls_connection_info Negotiated protocol and cipher suite for a verified TLS response.\n# TYPE uptime_monitor_tls_connection_info gauge\n"); err != nil {
		return err
	}
	for i, result := range results {
		if result.TLSVersion == "" || result.TLSCipherSuite == "" {
			continue
		}
		if _, err := fmt.Fprintf(out, "uptime_monitor_tls_connection_info{target=\"%s\",check_index=\"%d\",version=\"%s\",cipher_suite=\"%s\"} 1\n",
			escapeMetricLabel(result.URL), i+1, escapeMetricLabel(result.TLSVersion), escapeMetricLabel(result.TLSCipherSuite)); err != nil {
			return err
		}
	}
	return nil
}

// Iterate the allowlist, so malformed internal fixtures cannot add arbitrary
// labels or duplicate series. UP results never expose failure samples.
func writeFailureReasons(out io.Writer, results []CheckResult) error {
	const name = "uptime_monitor_check_failure"
	if _, err := fmt.Fprintf(out, "# HELP %s Failed observed policies; one sample per fixed reason, absent for passing checks.\n# TYPE %s gauge\n", name, name); err != nil {
		return err
	}
	for i, result := range results {
		if result.State == "UP" {
			continue
		}
		for _, reason := range failureReasonOrder {
			if !slices.Contains(result.FailureReasons, reason) {
				continue
			}
			if _, err := fmt.Fprintf(out, "%s{target=\"%s\",check_index=\"%d\",reason=\"%s\"} 1\n", name, escapeMetricLabel(result.URL), i+1, reason); err != nil {
				return err
			}
		}
	}
	return nil
}
