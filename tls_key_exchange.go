package main

import (
	"crypto/tls"
	"fmt"
	"io"
)

// Observe only the accepted response's verified, completed TLS connection.
// Zero may represent legacy RSA or an unavailable group; never invent a name.
// CurveID is a bounded numeric identifier, not server-provided free text.
func observedTLSKeyExchange(state *tls.ConnectionState) string {
	if state == nil || !state.HandshakeComplete || len(state.VerifiedChains) == 0 || state.CurveID == 0 {
		return ""
	}
	return state.CurveID.String()
}

func writeTLSKeyExchangeInfo(out io.Writer, results []CheckResult) error {
	const name = "uptime_monitor_tls_key_exchange_info"
	if _, err := fmt.Fprintf(out, "# HELP %s Observed nonzero key exchange group for a verified TLS response; not a certificate authentication assessment.\n# TYPE %s gauge\n", name, name); err != nil {
		return err
	}
	for i, result := range results {
		if result.TLSKeyExchange == "" {
			continue
		}
		if _, err := fmt.Fprintf(out, "%s{target=\"%s\",check_index=\"%d\",key_exchange=\"%s\"} 1\n", name, escapeMetricLabel(result.URL), i+1, escapeMetricLabel(result.TLSKeyExchange)); err != nil {
			return err
		}
	}
	return nil
}
