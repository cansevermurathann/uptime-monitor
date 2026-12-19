package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStatusExpectationParsingAndBoundaries(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want []int
	}{
		{"0", nil}, {"+0", nil}, {"200", []int{200}}, {"599", []int{599}},
		{"200,204", []int{200, 204}}, {"204,200,204", []int{204, 200}},
		{" 200 ,\t204 ", []int{200, 204}},
		{"0xCC", []int{204}}, {"+200,0xCC,0310", []int{200, 204}},
	} {
		got, err := parseStatusExpectation(tc.raw)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Fatalf("raw=%q got=%v err=%v", tc.raw, got, err)
		}
	}
	for _, raw := range []string{"", " ", ",", "200,", "200,,204", "0,200", "200,0", "0,0", "199", "600", "-200", "200-204", "2xx", "200;204", "200\n,204", "private-status-value", "9223372036854775808", strings.Repeat("2", 4097)} {
		got, err := parseStatusExpectation(raw)
		if err == nil || got != nil || strings.Contains(err.Error(), "private-status-value") {
			t.Fatalf("invalid expectation accepted/leaked: %q", raw)
		}
	}
	var all []string
	for code := 200; code <= 599; code++ {
		all = append(all, strconv.Itoa(code))
	}
	statuses, err := parseStatusExpectation(strings.Join(all, ","))
	if err != nil || len(statuses) != 400 {
		t.Fatalf("full bounded set got=%v err=%v", statuses, err)
	}
}

func TestStatusSetPolicyMatchesOnlyListedCodesAndKeepsOtherPolicies(t *testing.T) {
	statuses := []int{200, 204, 503}
	policy := checkPolicy{expectedStatuses: statuses}
	wantAccepted := map[int]bool{200: true, 204: true, 503: true}
	for code := 0; code < 700; code++ {
		result := policy.apply(CheckResult{Status: code}, time.Now())
		if (result.State == "UP") != wantAccepted[code] {
			t.Fatalf("status=%d outcome=%+v", code, result)
		}
	}
	if !slices.Equal(statuses, []int{200, 204, 503}) {
		t.Fatal("policy mutated shared status set")
	}
	mismatch := false
	for _, tc := range []struct {
		policy         checkPolicy
		result         CheckResult
		state, reasons string
	}{
		{checkPolicy{expectedStatuses: []int{200, 503}}, CheckResult{Status: 503, HeadersMatch: &mismatch}, "MISMATCH", "response_headers"},
		{checkPolicy{expectedStatuses: []int{200, 503}}, CheckResult{Status: 503, BodyMatches: &mismatch}, "MISMATCH", "body"},
		{checkPolicy{expectedStatuses: []int{200, 503}, maxLatency: time.Millisecond}, CheckResult{Status: 503, DurationMS: 2}, "SLOW", "response_header_latency"},
		{checkPolicy{expectedStatuses: []int{200, 204}, maxLatency: time.Millisecond}, CheckResult{Status: 201, DurationMS: 2}, "DOWN", "status,response_header_latency"},
		{checkPolicy{expectedStatuses: []int{200, 503}}, CheckResult{State: "DOWN", Status: 503, Error: "response body read failed", ErrorKind: "request"}, "DOWN", "request"},
	} {
		got := tc.policy.apply(tc.result, time.Now())
		if got.State != tc.state || strings.Join(got.FailureReasons, ",") != tc.reasons {
			t.Fatalf("policy outcome=%+v want=%s/%s", got, tc.state, tc.reasons)
		}
	}
}

func TestStatusSetCLIOutputModesAndDefaults(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		code, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/"))
		if err != nil {
			code = 200
		}
		w.WriteHeader(code)
		if code != 204 {
			io.WriteString(w, "healthy")
		}
	}))
	defer server.Close()
	for _, method := range []string{"GET", "HEAD"} {
		for _, mode := range []string{"json", "text", "prometheus", "snapshot", "junit"} {
			t.Run(method+"/"+mode, func(t *testing.T) {
				args := []string{"-proxy-mode", "direct", "-method", method, "-concurrency", "3", "-expect-status", "200,204", "-summary"}
				path := filepath.Join(t.TempDir(), "uptime.prom")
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
				for _, code := range []string{"200", "204", "201", "302", "503"} {
					args = append(args, server.URL+"/"+code+"?private-query#private-fragment")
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
					t.Fatal("private query leaked")
				}
				if !strings.Contains(diag.String(), "up=2 down=3") {
					t.Fatalf("summary=%s", &diag)
				}
				switch mode {
				case "json":
					decoder := json.NewDecoder(bytes.NewReader(data))
					for i, state := range []string{"UP", "UP", "DOWN", "DOWN", "DOWN"} {
						var got CheckResult
						if err := decoder.Decode(&got); err != nil {
							t.Fatal(err)
						}
						if got.State != state || got.CheckIndex != i+1 {
							t.Fatalf("unexpected result %+v", got)
						}
					}
				case "text":
					if strings.Count(string(data), "UP status=") != 2 || strings.Count(string(data), "DOWN status=") != 3 {
						t.Fatalf("text=%s", data)
					}
				case "junit":
					suite := decodeJUnit(t, data).Suite
					if suite.Tests != 5 || suite.Failures != 3 {
						t.Fatalf("JUnit=%+v", suite)
					}
				default:
					if strings.Count(string(data), `state="UP"} 1`) != 2 || strings.Count(string(data), `reason="status"} 1`) != 3 {
						t.Fatalf("metrics=%s", data)
					}
				}
			})
		}
	}
	for _, expected := range []string{"0", "200,503"} {
		var out, diag bytes.Buffer
		target := server.URL + "/201"
		want := 0
		if expected != "0" {
			target = server.URL + "/503"
		}
		args := []string{"-json", "-proxy-mode", "direct", "-expect-status", expected, target}
		if code := run(args, &out, &diag); code != want {
			t.Fatalf("expected=%s exit=%d diag=%s", expected, code, &diag)
		}
	}
	// Repeated flags retain the old last-occurrence-wins behavior.
	var out, diag bytes.Buffer
	if code := run([]string{"-json", "-proxy-mode", "direct", "-expect-status", "200,204", "-expect-status", "503", server.URL + "/503"}, &out, &diag); code != 0 {
		t.Fatalf("last flag exit=%d diag=%s", code, &diag)
	}
}

func TestStatusSetConfigurationFailsBeforeRequestsAndPreservesSnapshot(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); w.WriteHeader(204) }))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "uptime.prom")
	before := []byte("previous valid snapshot\n")
	if err := os.WriteFile(path, before, 0600); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"0,204", "200,", "private-status-value", "200,600"} {
		var out, diag bytes.Buffer
		if code := run([]string{"-expect-status", raw, "-prometheus-file", path, server.URL}, &out, &diag); code != 2 || out.Len() != 0 || strings.Contains(diag.String(), "private-status-value") {
			t.Fatalf("exit=%d out=%s diag=%s", code, &out, &diag)
		}
		data, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(data, before) {
			t.Fatal("invalid status configuration changed existing snapshot")
		}
	}
	var out, diag bytes.Buffer
	if code := run([]string{"-validate-config", "-expect-status", "200,204", server.URL}, &out, &diag); code != 0 || !strings.Contains(out.String(), `"valid":true`) {
		t.Fatalf("validate exit=%d diag=%s", code, &diag)
	}
	if requests.Load() != 0 {
		t.Fatal("configuration validation sent HTTP requests")
	}
}

func TestStatusSetUsesFinalRedirectResponseAndStillChecksBody(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, "/created", 302)
		case "/created":
			w.WriteHeader(201)
		default:
			w.WriteHeader(503)
			io.WriteString(w, "healthy")
		}
	}))
	defer server.Close()
	for _, redirects := range []string{"0", "1"} {
		var out, diag bytes.Buffer
		code := run([]string{"-json", "-proxy-mode", "direct", "-expect-status", "200,302", "-max-redirects", redirects, server.URL + "/start"}, &out, &diag)
		want := 0
		status := 302
		if redirects == "1" {
			want = 1
			status = 201
		}
		var got CheckResult
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if code != want || got.Status != status {
			t.Fatalf("redirects=%s exit=%d status=%d", redirects, code, got.Status)
		}
	}
	if requests.Load() != 3 {
		t.Fatalf("unexpected retries: requests=%d", requests.Load())
	}
	for _, body := range []string{"healthy", "not-present"} {
		var out, diag bytes.Buffer
		code := run([]string{"-json", "-proxy-mode", "direct", "-expect-status", "200,503", "-expect-body", body, server.URL + "/maintenance"}, &out, &diag)
		want := 0
		state := "UP"
		if body != "healthy" {
			want = 1
			state = "MISMATCH"
		}
		var got CheckResult
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if code != want || got.State != state || got.Status != 503 {
			t.Fatalf("allowed non-2xx skipped body policy: exit=%d result=%+v", code, got)
		}
	}
}
