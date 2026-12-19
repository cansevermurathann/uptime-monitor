package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestFailureReasonsAllObservedPoliciesAndStatePrecedence(t *testing.T) {
	now := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	expired := now.Add(time.Hour)
	mismatch := false
	p := checkPolicy{expectedStatuses: []int{204}, expectedHTTPVersion: "2.0", maxLatency: time.Millisecond, maxTotalLatency: time.Millisecond, certExpiry: time.Hour, certChainExpiry: time.Hour}
	original := CheckResult{State: "UP", Status: 503, HTTPVersion: "HTTP/1.1", HeadersMatch: &mismatch, BodyMatches: &mismatch, JSONMatches: &mismatch, DurationMS: 2, TotalDurationMS: 3, TLSExpiresAt: &expired, TLSChainExpiresAt: &expired}
	want := []string{"status", "http_version", "response_headers", "body", "json", "response_header_latency", "total_latency", "certificate_expiry", "certificate_chain_expiry"}
	for _, tc := range []struct {
		skip  int
		state string
	}{{0, "DOWN"}, {1, "MISMATCH"}, {5, "SLOW"}, {7, "EXPIRING"}} {
		input := original
		policy := p
		if tc.skip >= 1 {
			input.Status = 204
		}
		if tc.skip >= 5 {
			input.HTTPVersion = "HTTP/2.0"
			input.HeadersMatch = nil
			input.BodyMatches = nil
			input.JSONMatches = nil
		}
		if tc.skip >= 7 {
			input.DurationMS = 1
			input.TotalDurationMS = 1
		}
		got := policy.apply(input, now)
		if got.State != tc.state || !reflect.DeepEqual(got.FailureReasons, want[tc.skip:]) {
			t.Fatalf("skip=%d result=%+v reasons=%v", tc.skip, got, got.FailureReasons)
		}
		if input.FailureReasons != nil {
			t.Fatal("input observation mutated")
		}
	}
	// Re-evaluation discards old diagnostics without writing through their backing
	// array; success and disabled/absent optional observations do not invent reasons.
	previous := p.apply(original, now)
	old := append([]string(nil), previous.FailureReasons...)
	previous.Status = 204
	previous.HeadersMatch = nil
	previous.BodyMatches = nil
	previous.JSONMatches = nil
	passed := (checkPolicy{}).apply(previous, now)
	if passed.State != "UP" || passed.FailureReasons != nil || !reflect.DeepEqual(previous.FailureReasons, old) {
		t.Fatal("stale reasons or slice alias")
	}
}

func TestFailureReasonsRequestErrorSkipsIncompletePolicies(t *testing.T) {
	mismatch := false
	result := (checkPolicy{expectedStatuses: []int{204}, maxLatency: time.Nanosecond}).apply(CheckResult{State: "DOWN", Status: 200, Error: "response body read failed", ErrorKind: "request", BodyMatches: &mismatch, DurationMS: 100}, time.Now())
	if result.State != "DOWN" || !reflect.DeepEqual(result.FailureReasons, []string{"request"}) {
		t.Fatalf("unexpected incomplete evaluation: %+v", result)
	}
}

func TestFailureReasonsLocalJSONTextAndMetrics(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		if r.URL.Path == "/bad" {
			w.WriteHeader(503)
			io.WriteString(w, `{"status":"private-response-marker"}`)
			return
		}
		io.WriteString(w, `{"status":"healthy"}`)
	}))
	defer server.Close()
	for _, mode := range []string{"json", "text", "prometheus", "snapshot"} {
		t.Run(mode, func(t *testing.T) {
			var out, diag bytes.Buffer
			args := []string{"-proxy-mode", "direct", "-concurrency", "2", "-expect-content-type", "application/json", "-expect-body", "private-expected-marker", "-expect-json", `{"pointer":"/status","value":"healthy"}`}
			path := filepath.Join(t.TempDir(), "checks.prom")
			switch mode {
			case "json":
				args = append(args, "-json")
			case "prometheus":
				args = append(args, "-prometheus")
			case "snapshot":
				args = append(args, "-prometheus-file", path)
			}
			args = append(args, server.URL+"/bad?private-query-marker", server.URL+"/good?private-query-marker")
			code := run(args, &out, &diag)
			if code != 1 {
				t.Fatalf("code=%d diagnostics=%s", code, &diag)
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
				t.Fatal("untrusted input leaked")
			}
			switch mode {
			case "json":
				decoder := json.NewDecoder(bytes.NewReader(data))
				for i, want := range [][]string{{"status", "response_headers", "body", "json"}, {"response_headers", "body"}} {
					var got CheckResult
					if err := decoder.Decode(&got); err != nil {
						t.Fatal(err)
					}
					if got.CheckIndex != i+1 || !reflect.DeepEqual(got.FailureReasons, want) {
						t.Fatalf("result=%+v reasons=%v", got, got.FailureReasons)
					}
				}
			case "text":
				if !strings.Contains(string(data), "failure_reasons=status,response_headers,body,json") || !strings.Contains(string(data), "failure_reasons=response_headers,body") {
					t.Fatalf("text=%s", data)
				}
			default:
				for _, sample := range []string{`check_index="1",reason="status"} 1`, `check_index="1",reason="json"} 1`, `check_index="2",reason="response_headers"} 1`} {
					if !strings.Contains(string(data), sample) {
						t.Fatalf("missing %s in %s", sample, data)
					}
				}
				if strings.Contains(string(data), `check_index="2",reason="status"`) {
					t.Fatal("fabricated status failure")
				}
			}
		})
	}
	var out, diag bytes.Buffer
	if code := run([]string{"-proxy-mode", "direct", "-json", server.URL + "/good"}, &out, &diag); code != 0 || strings.Contains(out.String(), "failure_reasons") {
		t.Fatalf("passing check has failure: code=%d output=%s", code, &out)
	}
}

func TestFailureReasonMetricsAllowlistAndWriterErrors(t *testing.T) {
	var out bytes.Buffer
	result := CheckResult{URL: "http://service.test", State: "DOWN", FailureReasons: []string{"status", "status", "private-invalid-marker", "request"}}
	if err := writeFailureReasons(&out, []CheckResult{result, {URL: "http://healthy.test", State: "UP", FailureReasons: []string{"status"}}}); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), `reason="status"`) != 1 || strings.Contains(out.String(), "private-invalid-marker") || strings.Contains(out.String(), "healthy.test") {
		t.Fatalf("invalid metric: %s", &out)
	}
	for _, n := range []int{1, 2, 3} {
		if err := writeFailureReasons(&metricFailWriter{limit: n}, []CheckResult{result}); err == nil {
			t.Fatalf("missing error at write %d", n)
		}
	}
}

func TestFailureReasonsCanceledAndBodyReadErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, diag bytes.Buffer
	if code := runWithContext(ctx, []string{"-json", "-proxy-mode", "direct", "http://127.0.0.1:1"}, strings.NewReader(""), &out, &diag); code != 130 {
		t.Fatalf("code=%d", code)
	}
	var got CheckResult
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.FailureReasons, []string{"request"}) || got.ErrorKind != "canceled" {
		t.Fatalf("cancellation=%+v", got)
	}
	client := &http.Client{Transport: firstByteRoundTripper(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: failureBodyReader{}, Request: r}, nil
	})}
	observed := check(context.Background(), client, "http://service.test", http.MethodGet, "healthy", nil, nil)
	got = (checkPolicy{}).apply(observed, time.Now())
	if got.State != "DOWN" || !reflect.DeepEqual(got.FailureReasons, []string{"request"}) {
		t.Fatalf("body failure=%+v", got)
	}
}

type failureBodyReader struct{}

func (failureBodyReader) Read([]byte) (int, error) { return 0, errors.New("private-read-marker") }
func (failureBodyReader) Close() error             { return nil }
