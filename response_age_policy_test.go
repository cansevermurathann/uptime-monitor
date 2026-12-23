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
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestResponseAgeBudgetBoundariesAndPolicyPrecedence(t *testing.T) {
	for _, tc := range []struct {
		budget time.Duration
		age    *int64
		want   bool
	}{
		{0, nil, true},
		{time.Nanosecond, retrySeconds(0), true},
		{500 * time.Millisecond, retrySeconds(1), false},
		{1500 * time.Millisecond, retrySeconds(1), true},
		{30 * time.Second, retrySeconds(30), true},
		{30*time.Second - time.Nanosecond, retrySeconds(30), false},
		{30*time.Second + time.Nanosecond, retrySeconds(31), false},
		{30 * time.Second, nil, false},
		{30 * time.Second, retrySeconds(-1), false},
		{1000000 * time.Hour, retrySeconds(responseAgeLimit), false},
		{1000000 * time.Hour, retrySeconds(math.MaxInt64), false},
		{1000000 * time.Hour, retrySeconds(responseAgeLimit - 1), true},
	} {
		if got := responseAgeWithinBudget(tc.age, tc.budget); got != tc.want {
			t.Fatalf("budget=%v age=%v got=%t want=%t", tc.budget, tc.age, got, tc.want)
		}
	}
	p := checkPolicy{maxResponseAge: time.Second, maxLatency: time.Nanosecond}
	input := CheckResult{State: "UP", Status: 200, ResponseAgeSeconds: retrySeconds(2), DurationMS: 1}
	got := p.apply(input, time.Now())
	if got.State != "MISMATCH" || strings.Join(got.FailureReasons, ",") != "response_age,response_header_latency" {
		t.Fatalf("age/latency precedence=%+v", got)
	}
	input.Status = 503
	got = p.apply(input, time.Now())
	if got.State != "DOWN" || strings.Join(got.FailureReasons, ",") != "status,response_age,response_header_latency" {
		t.Fatalf("status precedence=%+v", got)
	}
	input.Error = "response body read failed"
	got = p.apply(input, time.Now())
	if strings.Join(got.FailureReasons, ",") != "request" {
		t.Fatal("incomplete observations evaluated as an age policy")
	}
}

func TestResponseAgeBudgetCLIOutputModesAndPrivacy(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/zero":
			w.Header().Set("Age", "0")
		case "/edge":
			w.Header().Set("Age", "30")
		case "/old", "/down":
			w.Header().Set("Age", "31")
		case "/invalid":
			w.Header().Set("Age", "private-age-marker")
		case "/duplicate":
			w.Header().Add("Age", "1")
			w.Header().Add("Age", "1")
		case "/saturated":
			w.Header().Set("Age", "99999999999999999999")
		}
		if r.URL.Path == "/down" {
			w.WriteHeader(503)
		} else {
			w.WriteHeader(204)
		}
	}))
	defer server.Close()
	paths := []string{"/zero", "/edge", "/old", "/missing", "/invalid", "/duplicate", "/saturated", "/down"}
	for _, method := range []string{"GET", "HEAD"} {
		for _, mode := range []string{"json", "text", "prometheus", "snapshot", "junit"} {
			t.Run(method+"/"+mode, func(t *testing.T) {
				args := []string{"-proxy-mode", "direct", "-method", method, "-concurrency", "4", "-max-response-age", "30s"}
				path := filepath.Join(t.TempDir(), "checks.prom")
				switch mode {
				case "json":
					args = append(args, "-json")
				case "prometheus":
					args = append(args, "-prometheus")
				case "snapshot":
					args = append(args, "-prometheus-file", path)
				case "junit":
					args = append(args, "-junit")
				}
				for _, target := range paths {
					args = append(args, server.URL+target+"?private-query#private-fragment")
				}
				var out, diag bytes.Buffer
				if code := run(args, &out, &diag); code != 1 {
					t.Fatalf("exit=%d diag=%s", code, &diag)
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
					t.Fatal("raw metadata or query leaked")
				}
				switch mode {
				case "json":
					decoder := json.NewDecoder(bytes.NewReader(data))
					for i := range paths {
						var result CheckResult
						if err := decoder.Decode(&result); err != nil {
							t.Fatal(err)
						}
						state, reasons := "MISMATCH", "response_age"
						if i < 2 {
							state, reasons = "UP", ""
						} else if i == len(paths)-1 {
							state, reasons = "DOWN", "status,response_age"
						}
						if result.State != state || result.CheckIndex != i+1 || strings.Join(result.FailureReasons, ",") != reasons {
							t.Fatalf("result=%+v", result)
						}
					}
				case "text":
					if strings.Count(string(data), "MISMATCH") != 5 || !strings.Contains(string(data), "failure_reasons=status,response_age") {
						t.Fatalf("text=%s", data)
					}
				case "junit":
					suite := decodeJUnit(t, data).Suite
					if suite.Tests != 8 || suite.Failures != 6 || !strings.Contains(suite.Cases[2].Failure.Detail, "response_age") {
						t.Fatalf("JUnit=%+v", suite)
					}
				default:
					if strings.Count(string(data), `reason="response_age"} 1`) != 6 {
						t.Fatalf("missing/duplicate age failure samples: %s", data)
					}
				}
			})
		}
	}
}

func TestResponseAgeBudgetValidationAndDisabledCompatibility(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(204)
	}))
	defer server.Close()
	for _, args := range [][]string{
		{"-max-response-age", "-1s"},
		{"-max-response-age", "invalid"},
		{"-validate-config", "-max-response-age", "-1ns"},
	} {
		var out, diag bytes.Buffer
		if code := run(append(args, server.URL), &out, &diag); code != 2 || out.Len() != 0 {
			t.Fatalf("invalid exit=%d out=%s diag=%s", code, &out, &diag)
		}
	}
	var out, diag bytes.Buffer
	path := filepath.Join(t.TempDir(), "checks.prom")
	if code := run([]string{"-validate-config", "-max-response-age", "30s", "-prometheus-file", path, server.URL}, &out, &diag); code != 0 || !strings.Contains(out.String(), `"valid":true`) {
		t.Fatalf("validation exit=%d diag=%s", code, &diag)
	}
	if calls.Load() != 0 {
		t.Fatal("invalid or validate-only configuration sent requests")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("validation wrote a snapshot")
	}
	for _, flags := range [][]string{nil, {"-max-response-age", "0"}} {
		out.Reset()
		diag.Reset()
		args := append(append([]string{"-json", "-proxy-mode", "direct"}, flags...), server.URL)
		if code := run(args, &out, &diag); code != 0 || strings.Contains(out.String(), "response_age") {
			t.Fatalf("disabled policy changed behavior: exit=%d out=%s", code, &out)
		}
	}
}

func TestResponseAgeBudgetFinalScopeAndRequestErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			w.Header().Set("Age", "999")
			http.Redirect(w, r, "/final", 302)
		case "/body":
			w.Header().Set("Age", "999")
			w.Header().Set("Content-Length", "100")
			io.WriteString(w, "short")
		default:
			w.Header().Set("Age", "1")
			w.WriteHeader(204)
		}
	}))
	defer server.Close()
	var out, diag bytes.Buffer
	code := run([]string{"-json", "-proxy-mode", "direct", "-max-response-age", "2s", "-max-redirects", "1", server.URL + "/start"}, &out, &diag)
	if code != 0 {
		t.Fatalf("intermediate age affected verdict: exit=%d out=%s", code, &out)
	}
	out.Reset()
	diag.Reset()
	code = run([]string{"-json", "-proxy-mode", "direct", "-max-response-age", "2s", "-expect-body", "healthy", server.URL + "/body"}, &out, &diag)
	var got CheckResult
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if code != 1 || strings.Join(got.FailureReasons, ",") != "request" || got.ResponseAgeSeconds == nil || *got.ResponseAgeSeconds != 999 {
		t.Fatalf("body failure policy=%+v", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out.Reset()
	diag.Reset()
	code = runWithContext(ctx, []string{"-json", "-max-response-age", "2s", server.URL}, strings.NewReader(""), &out, &diag)
	if code != 130 || strings.Contains(out.String(), `"response_age"`) {
		t.Fatalf("cancellation evaluated age policy: exit=%d out=%s", code, &out)
	}
}
