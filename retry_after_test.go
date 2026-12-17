package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRetryAfterFormsBoundariesAndAmbiguity(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 500000000, time.UTC)
	for _, tc := range []struct {
		name   string
		status int
		values []string
		want   *int64
	}{
		{"seconds", 503, []string{"120"}, retrySeconds(120)},
		{"zero", 429, []string{"0"}, retrySeconds(0)},
		{"OWS and leading zeros", 429, []string{" \t0012\t "}, retrySeconds(12)},
		{"future HTTP date rounded up", 503, []string{now.Add(1500 * time.Millisecond).Format(http.TimeFormat)}, retrySeconds(2)},
		{"past date", 503, []string{now.Add(-time.Hour).Format(http.TimeFormat)}, retrySeconds(0)},
		{"current whole second elapsed", 429, []string{now.Format(http.TimeFormat)}, retrySeconds(0)},
		{"legacy RFC850", 503, []string{now.Add(time.Hour).Format(time.RFC850)}, retrySeconds(3600)},
		{"legacy asctime", 503, []string{now.Add(time.Hour).Format(time.ANSIC)}, retrySeconds(3600)},
		{"far date avoids Duration saturation", 503, []string{time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC).Format(http.TimeFormat)}, retrySeconds(time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC).Unix() - now.Unix())},
		{"largest representable seconds", 503, []string{strconv.FormatInt(math.MaxInt64, 10)}, retrySeconds(math.MaxInt64)},
		{"overflow", 503, []string{"9223372036854775808"}, nil},
		{"negative", 503, []string{"-1"}, nil},
		{"explicit plus", 503, []string{"+1"}, nil},
		{"fraction", 429, []string{"1.5"}, nil},
		{"merged values", 429, []string{"12, 24"}, nil},
		{"repeated even when equal", 503, []string{"12", "12"}, nil},
		{"repeated date and seconds", 503, []string{now.Format(http.TimeFormat), "12"}, nil},
		{"empty", 503, []string{" \t"}, nil},
		{"missing", 503, nil, nil},
		{"private arbitrary value", 503, []string{"private-response-marker"}, nil},
		{"non-OWS Unicode space", 503, []string{"\u00a0120"}, nil},
		{"unrelated success", 200, []string{"12"}, nil},
		{"unrelated redirect", 302, []string{"12"}, nil},
		{"unrelated failure", 500, []string{"12"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := &http.Response{StatusCode: tc.status, Header: http.Header{"Retry-After": tc.values}}
			got := responseRetryAfter(response, now)
			if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
				t.Fatalf("observation=%v expected=%v", got, tc.want)
			}
			if got != nil {
				snapshot := *got
				response.Header.Set("Retry-After", "999")
				if *got != snapshot {
					t.Fatal("observation aliases response headers")
				}
			}
		})
	}
	if responseRetryAfter(nil, now) != nil {
		t.Fatal("nil response invented a hint")
	}
}

func retrySeconds(seconds int64) *int64 { return &seconds }

func TestRetryAfterCLIOutputPrivacyAndNoApplicationRetry(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Query().Get("case") {
		case "busy":
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(503)
		case "rate":
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(429)
		case "invalid":
			w.Header().Set("Retry-After", "private-response-marker")
			w.WriteHeader(503)
		case "duplicate":
			w.Header().Add("Retry-After", "10")
			w.Header().Add("Retry-After", "20")
			w.WriteHeader(503)
		default:
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(204)
		}
	}))
	defer server.Close()
	targets := []string{server.URL + "/health?case=busy&token=private-query-marker", server.URL + "/health?case=rate", server.URL + "/health?case=invalid", server.URL + "/health?case=duplicate", server.URL + "/health?case=healthy"}
	for _, mode := range []string{"json", "text", "prometheus", "snapshot"} {
		t.Run(mode, func(t *testing.T) {
			var out, diag bytes.Buffer
			path := filepath.Join(t.TempDir(), "uptime.prom")
			args := []string{"-proxy-mode", "direct", "-concurrency", "3", "-timeout", "1s"}
			switch mode {
			case "json":
				args = append(args, "-json")
			case "prometheus":
				args = append(args, "-prometheus")
			case "snapshot":
				args = append(args, "-prometheus-file", path)
			}
			before := hits.Load()
			if code := run(append(args, targets...), &out, &diag); code != 1 {
				t.Fatalf("exit=%d diagnostics=%s", code, &diag)
			}
			if hits.Load()-before != 5 {
				t.Fatal("server hints caused an extra application request")
			}
			data := out.Bytes()
			if mode == "snapshot" {
				var err error
				data, err = os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
			}
			if bytes.Contains(data, []byte("private-")) || strings.Contains(diag.String(), "private-") {
				t.Fatal("raw header or private query leaked")
			}
			switch mode {
			case "json":
				decoder := json.NewDecoder(bytes.NewReader(data))
				for i, want := range []*int64{retrySeconds(120), retrySeconds(0), nil, nil, nil} {
					var got CheckResult
					if err := decoder.Decode(&got); err != nil {
						t.Fatal(err)
					}
					if got.CheckIndex != i+1 || (got.RetryAfterSeconds == nil) != (want == nil) || (want != nil && *got.RetryAfterSeconds != *want) {
						t.Fatalf("invalid retry metadata on check %d", i+1)
					}
					if i < 4 && got.State != "DOWN" {
						t.Fatal("hint changed failure state")
					}
				}
			case "text":
				if strings.Count(string(data), " retry_after=") != 2 || !strings.Contains(string(data), " retry_after=120s") || !strings.Contains(string(data), " retry_after=0s") {
					t.Fatalf("invalid text metadata: %s", data)
				}
			default:
				for _, sample := range []string{`uptime_monitor_retry_after_seconds{target="` + server.URL + `/health",check_index="1"} 120`, `uptime_monitor_retry_after_seconds{target="` + server.URL + `/health",check_index="2"} 0`} {
					if !bytes.Contains(data, []byte(sample)) {
						t.Fatalf("missing sample %s", sample)
					}
				}
				if strings.Count(string(data), "\nuptime_monitor_retry_after_seconds{") != 2 {
					t.Fatal("missing/invalid hints produced fabricated metrics")
				}
			}
		})
	}
}

func TestRetryAfterRetainedAfterBodyErrorAndIgnoredBeforeResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "12")
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(503)
		io.WriteString(w, "short")
	}))
	defer server.Close()
	var out, diag bytes.Buffer
	code := run([]string{"-proxy-mode", "direct", "-json", "-expect-body", "healthy", server.URL}, &out, &diag)
	var got CheckResult
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if code != 1 || got.Error != "response body read failed" || got.RetryAfterSeconds == nil || *got.RetryAfterSeconds != 12 {
		t.Fatalf("body failure lost metadata: %+v", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out.Reset()
	diag.Reset()
	code = runWithContext(ctx, []string{"-proxy-mode", "direct", "-json", server.URL}, strings.NewReader(""), &out, &diag)
	if code != 130 || strings.Contains(out.String(), "retry_after_seconds") {
		t.Fatalf("cancellation fabricated metadata: code=%d output=%s", code, &out)
	}
}

func TestRetryAfterFinalRedirectResponseAndStatusOverride(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path == "/start" {
			w.Header().Set("Retry-After", "999")
			http.Redirect(w, r, "/busy", http.StatusFound)
			return
		}
		w.Header().Set("Retry-After", "12")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	var out, diagnostics bytes.Buffer
	code := run([]string{"-json", "-proxy-mode", "direct", "-max-redirects", "1", "-expect-status", "503", server.URL + "/start"}, &out, &diagnostics)
	var result CheckResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if code != 0 || result.RetryAfterSeconds == nil || *result.RetryAfterSeconds != 12 || requests.Load() != 2 {
		t.Fatalf("exit=%d requests=%d output=%s stderr=%s", code, requests.Load(), &out, &diagnostics)
	}
}
