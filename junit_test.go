package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func decodeJUnit(t *testing.T, data []byte) junitReport {
	t.Helper()
	if !bytes.HasPrefix(data, []byte(xml.Header)) {
		t.Fatalf("missing XML declaration: %s", data)
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var report junitReport
	if err := decoder.Decode(&report); err != nil {
		t.Fatal(err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		t.Fatalf("output contains another document or trailing log: %v", err)
	}
	if report.XMLName.Local != "testsuites" {
		t.Fatalf("unexpected root %s", report.XMLName.Local)
	}
	return report
}

func TestJUnitStatesDurationsAndEscaping(t *testing.T) {
	results := []CheckResult{
		{URL: `http://local/a?&<>"`, State: "UP", TotalDurationMS: 1250},
		{URL: "http://local/down", State: "DOWN", Status: 503, TotalDurationMS: 500, FailureReasons: []string{"status", "total_latency"}},
		{URL: "http://local/mismatch", State: "MISMATCH", Status: 200, TotalDurationMS: 250, FailureReasons: []string{"body"}},
		{URL: "http://local/slow", State: "SLOW", Status: 200, TotalDurationMS: 0.125, FailureReasons: []string{"response_header_latency"}},
		{URL: "http://local/expiring", State: "EXPIRING", Status: 200, TotalDurationMS: 0, FailureReasons: []string{"certificate_expiry"}},
		{URL: "http://local/error", State: "DOWN", ErrorKind: "timeout", Error: "private-raw-error", FailureReasons: []string{"request"}},
	}
	var out bytes.Buffer
	if err := writeJUnit(&out, results); err != nil {
		t.Fatal(err)
	}
	report := decodeJUnit(t, out.Bytes())
	suite := report.Suite
	if suite.Name != "uptime-monitor" || suite.Tests != 6 || suite.Failures != 5 || suite.Errors != 0 || suite.Skipped != 0 || len(suite.Cases) != 6 || suite.Time != "2.000125" || report.Time != suite.Time {
		t.Fatalf("unexpected suite: %+v", suite)
	}
	for i, tc := range suite.Cases {
		if tc.ClassName != "uptime-monitor" || tc.Name != fmt.Sprintf("check %d: %s", i+1, results[i].URL) {
			t.Fatalf("case identity: %+v", tc)
		}
		seconds, err := strconv.ParseFloat(tc.Time, 64)
		if err != nil || seconds < 0 {
			t.Fatalf("invalid seconds %q", tc.Time)
		}
		if i == 0 {
			if tc.Failure != nil {
				t.Fatal("UP marked failed")
			}
			continue
		}
		if tc.Failure == nil || tc.Failure.Type != results[i].State || !strings.Contains(tc.Failure.Detail, "failure_reasons=") {
			t.Fatalf("missing failure: %+v", tc)
		}
	}
	if strings.Contains(out.String(), "private-raw-error") || !strings.Contains(out.String(), "error_kind=timeout") {
		t.Fatal("raw error leaked or diagnostic lost")
	}
}

func TestJUnitCLIConcurrentOrderPrivacyAndExitCode(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Query().Get("case") {
		case "slow":
			time.Sleep(10 * time.Millisecond)
			io.WriteString(w, "healthy")
		case "bad":
			w.WriteHeader(503)
			io.WriteString(w, "private-response-body")
		default:
			io.WriteString(w, "healthy")
		}
	}))
	defer server.Close()
	args := []string{"-junit", "-summary", "-proxy-mode", "direct", "-concurrency", "3", "-expect-body", "healthy", server.URL + "/health?case=slow&private-first#private-fragment", server.URL + "/health?case=bad&private-second", server.URL + "/health?case=ok&private-third"}
	var out, diag bytes.Buffer
	code := run(args, &out, &diag)
	if code != 1 || requests.Load() != 3 {
		t.Fatalf("exit=%d requests=%d stderr=%s", code, requests.Load(), &diag)
	}
	suite := decodeJUnit(t, out.Bytes()).Suite
	if suite.Tests != 3 || suite.Failures != 1 || len(suite.Cases) != 3 {
		t.Fatalf("unexpected report: %+v", suite)
	}
	for i, tc := range suite.Cases {
		if tc.Name != fmt.Sprintf("check %d: %s/health", i+1, server.URL) || (tc.Failure != nil) != (i == 1) {
			t.Fatalf("wrong stable identity/outcome: %+v", tc)
		}
	}
	if strings.Contains(out.String(), "private-") || !strings.Contains(diag.String(), "total=3") {
		t.Fatalf("privacy or summary contract: out=%s stderr=%s", &out, &diag)
	}
	out.Reset()
	diag.Reset()
	if code := run([]string{"-junit", "-proxy-mode", "direct", server.URL + "/health"}, &out, &diag); code != 0 {
		t.Fatalf("healthy exit=%d stderr=%s", code, &diag)
	}
	if suite := decodeJUnit(t, out.Bytes()).Suite; suite.Failures != 0 || suite.Cases[0].Failure != nil {
		t.Fatal("healthy report failed")
	}
}

func TestJUnitInvalidConfigurationMakesNoRequestsOrXML(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); w.WriteHeader(204) }))
	defer server.Close()
	for _, flags := range [][]string{{"-json"}, {"-prometheus"}, {"-prometheus-file", "unused.prom"}, {"-timeout", "0"}, {"-concurrency", "0"}} {
		var out, diag bytes.Buffer
		args := append([]string{"-junit"}, flags...)
		args = append(args, server.URL)
		if code := run(args, &out, &diag); code != 2 || out.Len() != 0 {
			t.Fatalf("flags=%v exit=%d output=%s", flags, code, &out)
		}
	}
	var out, diag bytes.Buffer
	if code := run([]string{"-validate-config", "-junit", server.URL}, &out, &diag); code != 0 || !strings.Contains(out.String(), `"valid":true`) || strings.Contains(out.String(), "<testsuites") {
		t.Fatalf("validate exit=%d out=%s", code, &out)
	}
	if requests.Load() != 0 {
		t.Fatal("invalid/validation configuration sent HTTP requests")
	}
}

func TestJUnitCanceledBatchAndWriteErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, diag bytes.Buffer
	code := runWithContext(ctx, []string{"-junit", "-proxy-mode", "direct", "http://127.0.0.1:1"}, strings.NewReader(""), &out, &diag)
	if code != 130 {
		t.Fatalf("cancel exit=%d stderr=%s", code, &diag)
	}
	suite := decodeJUnit(t, out.Bytes()).Suite
	if suite.Failures != 1 || suite.Cases[0].Failure == nil || !strings.Contains(suite.Cases[0].Failure.Detail, "error_kind=canceled") {
		t.Fatalf("cancellation hidden as success: %+v", suite)
	}
	sentinel := errors.New("blocked output")
	for _, limit := range []int{0, len(xml.Header), len(xml.Header) + 50} {
		writer := &junitFailWriter{remaining: limit, err: sentinel}
		if err := writeJUnit(writer, []CheckResult{{URL: "http://local", State: "UP"}}); !errors.Is(err, sentinel) {
			t.Fatalf("write error lost at %d: %v", limit, err)
		}
	}
	if code := runWithContext(ctx, []string{"-junit", "http://127.0.0.1:1"}, strings.NewReader(""), &junitFailWriter{err: sentinel}, &diag); code != 2 {
		t.Fatalf("output failure exit=%d", code)
	}
}

type junitFailWriter struct {
	remaining int
	err       error
}

func (w *junitFailWriter) Write(p []byte) (int, error) {
	if len(p) > w.remaining {
		n := w.remaining
		w.remaining = 0
		return n, w.err
	}
	w.remaining -= len(p)
	return len(p), nil
}

func TestJUnitDeadlineReportsFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()
	var out, diag bytes.Buffer
	code := run([]string{"-junit", "-proxy-mode", "direct", "-deadline", "30ms", "-timeout", "1s", server.URL}, &out, &diag)
	if code != 1 {
		t.Fatalf("deadline exit=%d stderr=%s", code, &diag)
	}
	suite := decodeJUnit(t, out.Bytes()).Suite
	if suite.Failures != 1 || suite.Cases[0].Failure == nil || !strings.Contains(suite.Cases[0].Failure.Detail, "failure_reasons=request") {
		t.Fatalf("deadline omitted from failure report: %+v", suite)
	}
}
