package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func rendererFixture() CheckResult {
	leaf := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	chain := leaf.Add(time.Hour)
	age, retry, redirects := int64(12), int64(7), 2
	first, reused := 0.5, true
	return CheckResult{
		URL: "https://example.test/health", State: "MISMATCH", Status: 200,
		DurationMS: 1.25, TotalDurationMS: 2.5, CheckIndex: 4,
		TLSExpiresAt: &leaf, TLSChainExpiresAt: &chain, TLSVersion: "TLS 1.3",
		TLSCipherSuite: "cipher-name", TLSKeyExchange: "group-name", HTTPVersion: "HTTP/2.0",
		ResponseAgeSeconds: &age, RetryAfterSeconds: &retry, RedirectCount: &redirects,
		FirstByteMS: &first, ConnectionReused: &reused, FailureReasons: []string{"response_age"},
	}
}

func TestTextRendererGoldenLinesAndOptionalZeros(t *testing.T) {
	zero, count, first, reused := int64(0), 0, 0.0, false
	withZeros := CheckResult{URL: "http://example.test/", State: "UP", Status: 204,
		CheckIndex: 2, ResponseAgeSeconds: &zero, RetryAfterSeconds: &zero,
		RedirectCount: &count, FirstByteMS: &first, ConnectionReused: &reused}
	failed := CheckResult{URL: "https://example.test/health", State: "DOWN", Status: 200,
		DurationMS: 1, TotalDurationMS: 2, CheckIndex: 3, Error: "response body read failed",
		ErrorKind: "transport", TLSExpiresAt: rendererFixture().TLSExpiresAt}
	for _, tc := range []struct {
		name   string
		result CheckResult
		want   string
	}{
		{"plain", CheckResult{URL: "http://example.test/", State: "UP", Status: 204, CheckIndex: 1},
			"UP status=204 duration=0s total_duration=0s url=\"http://example.test/\" check_index=1\n"},
		{"observed zeros", withZeros,
			"UP status=204 duration=0s total_duration=0s url=\"http://example.test/\" response_age=0s redirect_count=0 retry_after=0s first_byte=0s connection_reused=false check_index=2\n"},
		{"request error takes precedence over leaf expiry", failed,
			"DOWN status=200 duration=1ms total_duration=2ms url=\"https://example.test/health\" error=\"response body read failed\" error_kind=transport check_index=3\n"},
		{"all optional details", rendererFixture(),
			"MISMATCH status=200 duration=1.25ms total_duration=2.5ms url=\"https://example.test/health\" tls_expires_at=2030-01-02T03:04:05Z tls_version=\"TLS 1.3\" tls_cipher_suite=\"cipher-name\" tls_key_exchange=\"group-name\" http_version=\"HTTP/2.0\" response_age=12s redirect_count=2 retry_after=7s first_byte=500µs connection_reused=true tls_chain_expires_at=2030-01-02T04:04:05Z failure_reasons=response_age check_index=4\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := writeTextResult(&out, tc.result); err != nil {
				t.Fatal(err)
			}
			if out.String() != tc.want {
				t.Fatalf("line=%q want=%q", out.String(), tc.want)
			}
		})
	}
}

func TestTextRendererQuotesControlCharacters(t *testing.T) {
	var out bytes.Buffer
	result := CheckResult{URL: "https://example.test/a\nb", State: "DOWN",
		Error: "request\nfailed", ErrorKind: "transport", CheckIndex: 1}
	if err := writeTextResult(&out, result); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "\n") != 1 ||
		!strings.Contains(out.String(), `url="https://example.test/a\nb"`) ||
		!strings.Contains(out.String(), `error="request\nfailed"`) {
		t.Fatalf("control characters escaped incorrectly: %q", out.String())
	}
}

type rendererFailureWriter struct{ err error }

func (w rendererFailureWriter) Write([]byte) (int, error) { return 0, w.err }

func TestTextRendererWriterErrorAndCLIExitPrecedence(t *testing.T) {
	unavailable := errors.New("output unavailable")
	if err := writeTextResult(rendererFailureWriter{unavailable}, rendererFixture()); !errors.Is(err, unavailable) {
		t.Fatalf("writer error=%v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(503)
	}))
	defer server.Close()
	for _, flags := range [][]string{nil, {"-json"}} {
		var diag bytes.Buffer
		args := append(append([]string{"-proxy-mode", "direct", "-summary"}, flags...), server.URL)
		code := run(args, rendererFailureWriter{unavailable}, &diag)
		if code != 2 || !strings.Contains(diag.String(), "write results") || strings.Contains(diag.String(), "SUMMARY") {
			t.Fatalf("output failure precedence: exit=%d diag=%s", code, &diag)
		}
	}
}

// Compare the current serializers in isolation. This is not a historical
// before/after performance claim, and network time is deliberately excluded.
func BenchmarkResultOutput(b *testing.B) {
	result := rendererFixture()
	b.Run("text", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if err := writeTextResult(io.Discard, result); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("json", func(b *testing.B) {
		encoder := json.NewEncoder(io.Discard)
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if err := encoder.Encode(result); err != nil {
				b.Fatal(err)
			}
		}
	})
}
