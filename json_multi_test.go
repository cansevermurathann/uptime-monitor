package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRepeatedJSONAssertionsRequireEveryCondition(t *testing.T) {
	healthy := `{"pointer":"/status","value":"healthy"}`
	ready := `{"pointer":"/dependencies/database/ready","value":true}`
	unhealthy := `{"pointer":"/status","value":"unhealthy"}`
	for _, tc := range []struct {
		name       string
		assertions []string
		match      bool
		exit       int
	}{
		{"all fields pass", []string{healthy, ready}, true, 0},
		{"first fails last passes", []string{unhealthy, ready}, false, 1},
		{"first passes last fails", []string{ready, unhealthy}, false, 1},
		{"duplicate identical", []string{healthy, healthy}, true, 0},
		{"contradictory same pointer", []string{unhealthy, healthy}, false, 2},
		{"boolean is not string", []string{healthy, `{"pointer":"/dependencies/database/ready","value":"true"}`}, false, 1},
		{"missing cannot be hidden by last match", []string{`{"pointer":"/missing","value":null}`, healthy}, false, 1},
		{"root and field", []string{`{"pointer":"","value":{"dependencies":{"database":{"ready":true}},"status":"healthy"}}`, ready}, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintln(w, `{"status":"healthy", "dependencies":{"database":{"ready":true}}}`)
			}))
			defer server.Close()
			args := []string{"-json", "-summary"}
			for _, assertion := range tc.assertions {
				args = append(args, "-expect-json", assertion)
			}
			var out, diagnostics bytes.Buffer
			code := run(append(args, server.URL), &out, &diagnostics)
			if tc.exit == 2 {
				if code != 2 || out.Len() != 0 || requests.Load() != 0 || diagnostics.String() != "expect-json has conflicting values for the same JSON Pointer\n" {
					t.Fatalf("conflict exit=%d requests=%d out=%s diag=%s", code, requests.Load(), &out, &diagnostics)
				}
				return
			}
			var result CheckResult
			if err := json.Unmarshal(out.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			wantState, wantCode := "MISMATCH", tc.exit
			if tc.match {
				wantState = "UP"
			}
			if code != wantCode || result.State != wantState || result.JSONMatches == nil || *result.JSONMatches != tc.match {
				t.Fatalf("exit=%d result=%+v", code, result)
			}
			if requests.Load() != 1 {
				t.Fatalf("requests=%d, want one shared observation", requests.Load())
			}
			if !tc.match && !strings.Contains(diagnostics.String(), "mismatch=1") {
				t.Fatalf("summary=%s", &diagnostics)
			}
		})
	}
}

func TestInvalidRepeatedJSONAssertionPreventsAllRequests(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1) }))
	defer server.Close()
	valid := `{"pointer":"/status","value":"private-expected-marker"}`
	for _, invalid := range []string{"", `not-json-private-marker`, `{"pointer":"/missing"}`} {
		for _, assertions := range [][]string{{valid, invalid}, {invalid, valid}} {
			args := []string{}
			for _, assertion := range assertions {
				args = append(args, "-expect-json", assertion)
			}
			var out, diagnostics bytes.Buffer
			code := run(append(args, server.URL), &out, &diagnostics)
			if code != 2 || out.Len() != 0 || diagnostics.Len() == 0 || strings.Contains(diagnostics.String(), "private-") {
				t.Fatalf("exit=%d out=%s diagnostics=%s", code, &out, &diagnostics)
			}
		}
	}
	if requests.Load() != 0 {
		t.Fatal("invalid assertions were hidden by later flags")
	}
}

func TestRepeatedJSONAssertionsRemainIndependentAcrossWorkers(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"status":"healthy","ready":%t}`, r.URL.Path != "/fail")
	}))
	defer server.Close()
	args := []string{"-json", "-concurrency", "4", "-expect-json", `{"pointer":"/status","value":"healthy"}`, "-expect-json", `{"pointer":"/ready","value":true}`}
	for i := 0; i < 8; i++ {
		path := "/pass"
		if i%2 != 0 {
			path = "/fail"
		}
		args = append(args, server.URL+path)
	}
	var out, diagnostics bytes.Buffer
	code := run(args, &out, &diagnostics)
	if code != 1 {
		t.Fatalf("exit=%d", code)
	}
	decoder := json.NewDecoder(&out)
	for i := 0; i < 8; i++ {
		var result CheckResult
		if err := decoder.Decode(&result); err != nil {
			t.Fatal(err)
		}
		want := i%2 == 0
		if result.JSONMatches == nil || *result.JSONMatches != want {
			t.Fatalf("result %d: %+v", i, result)
		}
	}
}

func TestRepeatedJSONMismatchPrometheusAndPrivacy(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, `{"status":"private-status-marker","ready":true}`)
	}))
	defer server.Close()
	var out, diagnostics bytes.Buffer
	code := run([]string{"-prometheus", "-expect-json", `{"pointer":"/status","value":"private-wrong-marker"}`, "-expect-json", `{"pointer":"/ready","value":true}`, server.URL}, &out, &diagnostics)
	if code != 1 || !strings.Contains(out.String(), `state="MISMATCH"} 1`) {
		t.Fatalf("exit=%d out=%s", code, &out)
	}
	for _, line := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(line, "uptime_monitor_target_success{") && !strings.HasSuffix(line, " 0") {
			t.Fatalf("success metric=%s", line)
		}
	}
	if strings.Contains(out.String()+diagnostics.String(), "private-") {
		t.Fatal("expectations or body values leaked")
	}
}
