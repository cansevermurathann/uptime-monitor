package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// This contract test uses Prometheus's parser/linter, not another copy of our
// renderer. The optional local tool becomes mandatory in the dedicated CI job.
func TestPrometheusExpositionWithPromtool(t *testing.T) {
	promtool, err := exec.LookPath("promtool")
	if err != nil {
		if os.Getenv("UPTIME_REQUIRE_PROMTOOL") == "1" {
			t.Fatal("promtool is required but unavailable")
		}
		t.Skip("install promtool to run the external metrics contract test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	binary := filepath.Join(t.TempDir(), "uptime-monitor"+suffix)
	goTool := filepath.Join(runtime.GOROOT(), "bin", "go"+suffix)
	build := exec.CommandContext(ctx, goTool, "build", "-o", binary, ".")
	if data, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v\n%s", err, data)
	}
	lint := func(t *testing.T, data []byte) (int, string) {
		command := exec.CommandContext(ctx, promtool, "check", "metrics")
		command.Stdin = bytes.NewReader(data)
		output, err := command.CombinedOutput()
		if err == nil {
			return 0, string(output)
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) || ctx.Err() != nil {
			t.Fatalf("promtool execution: %v\n%s", err, output)
		}
		return exit.ExitCode(), string(output)
	}
	t.Run("reject corrupted exposition", func(t *testing.T) {
		// Prove that the validator executes and rejects malformed metrics before
		// accepting the CLI output. Do not turn off linting to silence warnings.
		malformed := []byte("# TYPE uptime_monitor_broken gauge\nuptime_monitor_broken{label=\"unterminated} 1\n")
		if code, _ := lint(t, malformed); code == 0 {
			t.Fatal("promtool accepted malformed metrics")
		}
	})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.WriteHeader(204)
		case "/redirect":
			http.Redirect(w, r, "/ok", 302)
		case "/fail":
			w.Header().Set("Retry-After", "12")
			w.WriteHeader(503)
		case "/created":
			w.WriteHeader(201)
		case "/cookie":
			w.Header().Add("Set-Cookie", "private-cookie=1")
			w.Header().Add("Set-Cookie", "")
			w.WriteHeader(204)
		case "/aged":
			w.Header().Set("Age", "120")
			w.WriteHeader(204)
		case "/invalid-age":
			w.Header().Set("Age", "private-age-marker")
			w.WriteHeader(204)
		case "/json":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"status":"unhealthy"}`)
		default:
			w.WriteHeader(404)
		}
	})
	server := httptest.NewServer(handler)
	defer server.Close()
	cert, ca := testCertificate(t, false, false)
	secure := httptest.NewUnstartedServer(handler)
	secure.EnableHTTP2 = true
	secure.Config.ErrorLog = log.New(io.Discard, "", 0)
	secure.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13, CurvePreferences: []tls.CurveID{tls.X25519MLKEM768}}
	secure.StartTLS()
	defer secure.Close()
	caPath := writeCA(t, ca)
	for _, tc := range []struct {
		name                            string
		args, targets, required, absent []string
		code                            int
		snapshot                        bool
	}{
		{name: "healthy duplicate redacted targets", targets: []string{server.URL + "/ok?private-first-marker", server.URL + "/ok?private-second-marker"}, required: []string{`check_index="1"} 1`, `check_index="2"} 1`, `state="UP"`, `uptime_monitor_first_response_byte_duration_seconds{`, `uptime_monitor_connection_reused{`}, absent: []string{"\nuptime_monitor_check_failure{"}},
		{name: "HTTP failure", targets: []string{server.URL + "/fail"}, code: 1, required: []string{`state="DOWN"`, `reason="status"} 1`, `uptime_monitor_retry_after_seconds{target="` + server.URL + `/fail",check_index="1"} 12`}},
		{name: "HTTP2 forbidden response header", args: []string{"-ca-file", caPath, "-expect-header-absent", "set-cookie"}, targets: []string{secure.URL + "/cookie"}, code: 1, required: []string{`version="HTTP/2.0"`, `state="MISMATCH"`, `reason="response_headers"} 1`}},
		{name: "explicit status set rejects other 2xx", args: []string{"-expect-status", "200,204"}, targets: []string{server.URL + "/json", server.URL + "/ok", server.URL + "/created"}, code: 1, required: []string{`check_index="1",state="UP"} 1`, `check_index="2",state="UP"} 1`, `check_index="3",state="DOWN"} 1`, `check_index="3",reason="status"} 1`}},
		{name: "observed response age", targets: []string{server.URL + "/aged"}, required: []string{`state="UP"`, `uptime_monitor_response_age_seconds{target="` + server.URL + `/aged",check_index="1"} 120`}},
		{name: "age budget rejects older response", args: []string{"-max-response-age", "30s"}, targets: []string{server.URL + "/aged"}, code: 1, required: []string{`state="MISMATCH"`, `reason="response_age"} 1`}},
		{name: "HTTP2 age budget requires known age", args: []string{"-ca-file", caPath, "-max-response-age", "30s"}, targets: []string{secure.URL + "/ok"}, code: 1, required: []string{`version="HTTP/2.0"`, `state="MISMATCH"`, `reason="response_age"} 1`}},
		{name: "invalid response age stays unknown", targets: []string{server.URL + "/invalid-age"}, required: []string{`state="UP"`}, absent: []string{"\nuptime_monitor_response_age_seconds{"}},
		{name: "JSON mismatch", args: []string{"-expect-json", `{"pointer":"/status","value":"healthy"}`}, targets: []string{server.URL + "/json"}, code: 1, required: []string{`state="MISMATCH"`, `reason="json"} 1`}},
		{name: "latency failure", args: []string{"-max-latency", "1ns"}, targets: []string{server.URL + "/ok"}, code: 1, required: []string{`state="SLOW"`, `reason="response_header_latency"} 1`}},
		{name: "same-origin redirect", args: []string{"-max-redirects", "1"}, targets: []string{server.URL + "/redirect"}, required: []string{`state="UP"`, `uptime_monitor_first_response_byte_duration_seconds{`, `uptime_monitor_redirects_followed{target="` + server.URL + `/redirect",check_index="1"} 1`}},
		{name: "HTTP2 TLS and expiry reasons", args: []string{"-ca-file", caPath, "-cert-expiry", "2h", "-cert-chain-expiry", "2h"}, targets: []string{secure.URL + "/ok"}, code: 1, required: []string{`version="HTTP/2.0"`, `state="EXPIRING"`, `uptime_monitor_tls_connection_info{`, `uptime_monitor_tls_key_exchange_info{target="` + secure.URL + `/ok",check_index="1",key_exchange="X25519MLKEM768"} 1`, `uptime_monitor_tls_expiry_timestamp_seconds{`, `uptime_monitor_tls_chain_expiry_timestamp_seconds{`, `reason="certificate_expiry"} 1`, `reason="certificate_chain_expiry"} 1`}},
		{name: "unverified TLS has no fabricated observations", targets: []string{secure.URL + "/ok"}, code: 1, required: []string{`state="DOWN"`, `reason="request"} 1`}, absent: []string{"\nuptime_monitor_redirects_followed{", "\nuptime_monitor_tls_key_exchange_info{", "\nuptime_monitor_tls_connection_info{", "\nuptime_monitor_tls_expiry_timestamp_seconds{", "\nuptime_monitor_tls_chain_expiry_timestamp_seconds{", "\nuptime_monitor_first_response_byte_duration_seconds{"}},
		{name: "completed failed snapshot", snapshot: true, targets: []string{server.URL + "/ok", server.URL + "/fail"}, code: 1, required: []string{`state="UP"`, `state="DOWN"`, `check_index="2",reason="status"} 1`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"-proxy-mode", "direct", "-timeout", "2s", "-summary"}
			snapshot := filepath.Join(t.TempDir(), "uptime.prom")
			if tc.snapshot {
				args = append(args, "-prometheus-file", snapshot)
			} else {
				args = append(args, "-prometheus")
			}
			args = append(args, tc.args...)
			args = append(args, tc.targets...)
			command := exec.CommandContext(ctx, binary, args...)
			var stdout, stderr bytes.Buffer
			command.Stdout, command.Stderr = &stdout, &stderr
			code := 0
			if err := command.Run(); err != nil {
				var exit *exec.ExitError
				if !errors.As(err, &exit) || ctx.Err() != nil {
					t.Fatalf("CLI execution: %v\n%s", err, &stderr)
				}
				code = exit.ExitCode()
			}
			if code != tc.code {
				t.Fatalf("CLI exit=%d want=%d stderr=%s", code, tc.code, &stderr)
			}
			if !strings.Contains(stderr.String(), "SUMMARY total=") {
				t.Fatalf("missing separate summary: %s", &stderr)
			}
			data := stdout.Bytes()
			if tc.snapshot {
				if stdout.Len() != 0 {
					t.Fatal("snapshot wrote metrics to stdout")
				}
				var err error
				data, err = os.ReadFile(snapshot)
				if err != nil {
					t.Fatal(err)
				}
			}
			if len(data) == 0 || !bytes.HasSuffix(data, []byte("\n")) || bytes.Contains(data, []byte("SUMMARY")) || bytes.Contains(data, []byte("private-")) {
				t.Fatalf("empty, incomplete, mixed or private exposition: %s", data)
			}
			for _, want := range tc.required {
				if !bytes.Contains(data, []byte(want)) {
					t.Fatalf("missing %q in %s", want, data)
				}
			}
			for _, absent := range tc.absent {
				if bytes.Contains(data, []byte(absent)) {
					t.Fatalf("fabricated %q in %s", absent, data)
				}
			}
			if code, output := lint(t, data); code != 0 {
				t.Fatalf("promtool rejected CLI metrics (exit %d): %s\n%s", code, output, data)
			}
		})
	}
}
