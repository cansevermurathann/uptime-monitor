package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestPrometheusMetricValuesAndUniqueSeries(t *testing.T) {
	newConnection, reusedConnection := false, true
	jsonWithinLimit, jsonTooLarge := false, true
	firstByteMS := 100.0
	var out bytes.Buffer
	results := []CheckResult{
		{URL: "https://example.test/health", State: "UP", JSONBodyTooLarge: &jsonWithinLimit, FirstByteMS: &firstByteMS, ConnectionReused: &newConnection, Status: 204, HTTPVersion: "HTTP/2.0", DurationMS: 125, TotalDurationMS: 250},
		{URL: "https://example.test/health", State: "MISMATCH", JSONBodyTooLarge: &jsonTooLarge, ConnectionReused: &reusedConnection, Status: 200, HTTPVersion: "HTTP/1.1", DurationMS: 500, TotalDurationMS: 750},
		{URL: "https://example.test/offline", State: "DOWN", Error: "private-error-marker", DurationMS: 1000, TotalDurationMS: 1000},
	}
	if err := writePrometheus(&out, results, time.Unix(1800000000, 0)); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{
		`uptime_monitor_target_success{target="https://example.test/health",check_index="1"} 1`,
		`uptime_monitor_json_body_too_large{target="https://example.test/health",check_index="1"} 0`,
		`uptime_monitor_json_body_too_large{target="https://example.test/health",check_index="2"} 1`,
		`uptime_monitor_target_success{target="https://example.test/health",check_index="2"} 0`,
		`uptime_monitor_http_status_code{target="https://example.test/offline",check_index="3"} 0`,
		`uptime_monitor_response_header_duration_seconds{target="https://example.test/health",check_index="1"} 0.125`,
		`uptime_monitor_check_duration_seconds{target="https://example.test/health",check_index="1"} 0.25`,
		`uptime_monitor_target_state{target="https://example.test/health",check_index="2",state="MISMATCH"} 1`,
		`uptime_monitor_first_response_byte_duration_seconds{target="https://example.test/health",check_index="1"} 0.1`,
		"uptime_monitor_batch_completed_timestamp_seconds 1800000000\n",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %s", want, text)
		}
	}
	if strings.Contains(text, "private-error-marker") || !strings.HasSuffix(text, "\n") {
		t.Fatal("invalid or private exposition")
	}
	seen := map[string]bool{}
	family := ""
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		if strings.HasPrefix(line, "# HELP ") {
			family = strings.Fields(line)[2]
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		series, _, _ := strings.Cut(line, " ")
		name, _, _ := strings.Cut(series, "{")
		if name != family || seen[series] {
			t.Fatalf("duplicate or ungrouped series %q", series)
		}
		seen[series] = true
	}
	if len(seen) != 23 || strings.Count(text, "# TYPE ") != 18 || strings.Count(text, "# HELP ") != 18 {
		t.Fatalf("unexpected metric families: %s", text)
	}
}

func TestPrometheusLabelEscaping(t *testing.T) {
	input := "a\\b\"c\nd"
	if got := escapeMetricLabel(input); got != `a\\b\"c\nd` {
		t.Fatalf("escaped=%q", got)
	}
	if got := escapeMetricLabel(string([]byte{'a', 0xff, 'b'})); !utf8.ValidString(got) || got != "a\uFFFDb" {
		t.Fatalf("invalid UTF-8 label was not normalized: %q", got)
	}
	var out bytes.Buffer
	if err := writePrometheus(&out, []CheckResult{{URL: input, State: "UP"}}, time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `target="a\\b\"c\nd"`) {
		t.Fatalf("labels=%s", &out)
	}
}

func TestPrometheusCLIPrivacySummaryAndFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Ready", "private-response-marker")
		if r.URL.Path == "/fail" {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	var out, diagnostics bytes.Buffer
	code := run([]string{"-prometheus", "-summary", "-concurrency", "2", server.URL + "?token=private-query-marker", server.URL + "/fail", server.URL}, &out, &diagnostics)
	if code != 1 || !strings.Contains(diagnostics.String(), "total=3 up=2 down=1") {
		t.Fatalf("exit=%d diagnostics=%s", code, &diagnostics)
	}
	for _, value := range []string{"private-response-marker", "private-query-marker", "SUMMARY", "DOWN status="} {
		if strings.Contains(out.String(), value) {
			t.Fatalf("leaked %q in metrics", value)
		}
	}
	if !strings.Contains(out.String(), `check_index="3"} 1`) || !strings.Contains(out.String(), `state="DOWN"} 1`) {
		t.Fatalf("metrics=%s", &out)
	}
	out.Reset()
	diagnostics.Reset()
	if code := run([]string{"-prometheus", server.URL}, &out, &diagnostics); code != 0 {
		t.Fatalf("healthy exit=%d", code)
	}
}

func TestPrometheusOutputModeConflictBeforeRequests(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer server.Close()
	var out, diagnostics bytes.Buffer
	code := run([]string{"-prometheus", "-json", server.URL}, &out, &diagnostics)
	if code != 2 || out.Len() != 0 || calls.Load() != 0 || !strings.Contains(diagnostics.String(), "mutually exclusive") {
		t.Fatalf("exit=%d out=%s diagnostics=%s", code, &out, &diagnostics)
	}
}

type metricFailWriter struct {
	writes int
	limit  int
}

func (w *metricFailWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes >= w.limit {
		return 0, errors.New("output unavailable")
	}
	return len(p), nil
}

func TestPrometheusWriteFailures(t *testing.T) {
	// Fail metadata, a per-target sample, TLS-info metadata, and completion.
	for _, limit := range []int{1, 2, 12, 13} {
		if err := writePrometheus(&metricFailWriter{limit: limit}, []CheckResult{{URL: "http://example.test", State: "UP"}}, time.Unix(0, 0)); err == nil {
			t.Fatalf("missing error at write %d", limit)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer server.Close()
	var diagnostics bytes.Buffer
	if code := run([]string{"-prometheus", "-summary", server.URL}, &metricFailWriter{limit: 1}, &diagnostics); code != 2 || !strings.Contains(diagnostics.String(), "write results") || strings.Contains(diagnostics.String(), "SUMMARY") {
		t.Fatalf("exit=%d diagnostics=%s", code, &diagnostics)
	}
}

func TestPrometheusCanceledBatch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, diagnostics bytes.Buffer
	code := runWithContext(ctx, []string{"-prometheus", "http://127.0.0.1:1"}, strings.NewReader(""), &out, &diagnostics)
	if code != 130 || !strings.Contains(out.String(), `state="DOWN"} 1`) {
		t.Fatalf("exit=%d out=%s diagnostics=%s", code, &out, &diagnostics)
	}
}
