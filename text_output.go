package main

import (
	"fmt"
	"io"
	"strings"
	"time"
)

// Render an already evaluated result. Observation and policy stay outside
// presentation; machine-output modes never construct these text-only fields.
func writeTextResult(out io.Writer, result CheckResult) error {
	target := result.URL
	elapsed := time.Duration(result.DurationMS * float64(time.Millisecond))
	totalElapsed := time.Duration(result.TotalDurationMS * float64(time.Millisecond))
	responseDetails := ""
	if result.TLSVersion != "" && result.TLSCipherSuite != "" {
		responseDetails = fmt.Sprintf(" tls_version=%q tls_cipher_suite=%q", result.TLSVersion, result.TLSCipherSuite)
	}
	if result.TLSKeyExchange != "" {
		responseDetails += fmt.Sprintf(" tls_key_exchange=%q", result.TLSKeyExchange)
	}
	if result.HTTPVersion != "" {
		responseDetails += fmt.Sprintf(" http_version=%q", result.HTTPVersion)
	}
	if result.JSONBodyTooLarge != nil {
		responseDetails += fmt.Sprintf(" json_body_too_large=%t", *result.JSONBodyTooLarge)
	}
	if result.ResponseAgeSeconds != nil {
		responseDetails += fmt.Sprintf(" response_age=%ds", *result.ResponseAgeSeconds)
	}
	if result.RedirectCount != nil {
		responseDetails += fmt.Sprintf(" redirect_count=%d", *result.RedirectCount)
	}
	if result.RetryAfterSeconds != nil {
		responseDetails += fmt.Sprintf(" retry_after=%ds", *result.RetryAfterSeconds)
	}
	if result.FirstByteMS != nil {
		responseDetails += fmt.Sprintf(" first_byte=%s", time.Duration(*result.FirstByteMS*float64(time.Millisecond)))
	}
	if result.ConnectionReused != nil {
		responseDetails += fmt.Sprintf(" connection_reused=%t", *result.ConnectionReused)
	}
	if result.TLSChainExpiresAt != nil {
		responseDetails += fmt.Sprintf(" tls_chain_expires_at=%s", result.TLSChainExpiresAt.Format(time.RFC3339))
	}
	if len(result.FailureReasons) > 0 {
		responseDetails += " failure_reasons=" + strings.Join(result.FailureReasons, ",")
	}
	responseDetails += fmt.Sprintf(" check_index=%d", result.CheckIndex)
	var err error
	if result.Error != "" {
		_, err = fmt.Fprintf(out, "DOWN status=%d duration=%s total_duration=%s url=%q error=%q error_kind=%s%s\n", result.Status, elapsed, totalElapsed, target, result.Error, result.ErrorKind, responseDetails)
	} else if result.TLSExpiresAt != nil {
		_, err = fmt.Fprintf(out, "%s status=%d duration=%s total_duration=%s url=%q tls_expires_at=%s%s\n",
			result.State, result.Status, elapsed, totalElapsed, target, result.TLSExpiresAt.Format(time.RFC3339), responseDetails)
	} else {
		_, err = fmt.Fprintf(out, "%s status=%d duration=%s total_duration=%s url=%q%s\n", result.State, result.Status, elapsed, totalElapsed, target, responseDetails)
	}
	return err
}
