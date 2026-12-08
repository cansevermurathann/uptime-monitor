package main

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestHTTPVersionNegotiationAndExpectation(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		name := "HTTP/1.1"
		if h2 {
			name = "HTTP/2.0"
		}
		t.Run(name, func(t *testing.T) {
			cert, bundle := testCertificate(t, false, false)
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Proto != name {
					t.Errorf("server saw %s, want %s", r.Proto, name)
				}
				switch r.URL.Path {
				case "/redirect":
					http.Redirect(w, r, "/ok", http.StatusFound)
				case "/down":
					w.WriteHeader(503)
				case "/broken":
					w.Header().Set("Content-Length", "100")
					w.Write([]byte("short"))
				default:
					w.WriteHeader(204)
				}
			}))
			server.EnableHTTP2 = h2
			server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
			server.StartTLS()
			defer server.Close()
			ca := writeCA(t, bundle)
			for _, tc := range []struct {
				path, expected, body, state string
				exit                        int
			}{
				{"/ok", "", "", "UP", 0},
				{"/ok", strings.TrimPrefix(name, "HTTP/"), "", "UP", 0},
				{"/ok", "1.0", "", "MISMATCH", 1},
				{"/down", "1.0", "", "DOWN", 1},
				{"/redirect", strings.TrimPrefix(name, "HTTP/"), "", "UP", 0},
				{"/broken", "1.0", "healthy", "DOWN", 1},
			} {
				var out, diag bytes.Buffer
				args := []string{"-json", "-ca-file", ca, "-max-redirects", "1", "-expect-http-version", tc.expected, "-expect-body", tc.body, server.URL + tc.path + "?token=private-marker"}
				code := run(args, &out, &diag)
				var got CheckResult
				if err := json.Unmarshal(out.Bytes(), &got); err != nil {
					t.Fatal(err)
				}
				if code != tc.exit || got.State != tc.state || got.HTTPVersion != name {
					t.Fatalf("%+v: exit=%d result=%+v stderr=%s", tc, code, got, &diag)
				}
				if strings.Contains(out.String()+diag.String(), "private-marker") {
					t.Fatal("query leaked")
				}
			}
		})
	}
}

func TestHTTPVersionPlainHTTPAndPreflight(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(204) }))
	defer server.Close()
	for _, invalid := range []string{"2", "3.0", "HTTP/1.1", "1.2"} {
		var out, diag bytes.Buffer
		if code := run([]string{"-expect-http-version", invalid, server.URL}, &out, &diag); code != 2 || out.Len() != 0 {
			t.Fatalf("%q: exit=%d stdout=%s", invalid, code, &out)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("invalid expectation sent requests")
	}
	for _, tc := range []struct {
		expected, state string
		exit            int
	}{{"1.1", "UP", 0}, {"2.0", "MISMATCH", 1}} {
		var out, diag bytes.Buffer
		if code := run([]string{"-expect-http-version", tc.expected, server.URL}, &out, &diag); code != tc.exit || !strings.HasPrefix(out.String(), tc.state+" ") || !strings.Contains(out.String(), `http_version="HTTP/1.1"`) {
			t.Fatalf("exit=%d text=%s stderr=%s", code, &out, &diag)
		}
	}
}

func TestHTTPVersionAbsentWithoutResponse(t *testing.T) {
	server, _ := tlsInfoServer(t, tls.VersionTLS13) // Deliberately do not trust its CA.
	var out, diag bytes.Buffer
	if code := run([]string{"-json", "-expect-http-version", "2.0", server.URL}, &out, &diag); code != 1 || strings.Contains(out.String(), "http_version") || !strings.Contains(out.String(), `"error_kind":"tls_verification"`) {
		t.Fatalf("exit=%d json=%s stderr=%s", code, &out, &diag)
	}
}

func TestHTTPVersionMetricsAndSnapshot(t *testing.T) {
	results := []CheckResult{{URL: "http://example.test", HTTPVersion: "HTTP/1.1"}, {URL: "https://example.test"}, {URL: "https://example.test", HTTPVersion: "HTTP/2.0"}}
	var out bytes.Buffer
	if err := writeHTTPVersionInfo(&out, results); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "\nuptime_monitor_http_version_info{") != 2 || strings.Contains(out.String(), `check_index="2"`) || !strings.Contains(out.String(), `check_index="3",version="HTTP/2.0"} 1`) {
		t.Fatalf("metrics=%s", &out)
	}
	for _, limit := range []int{1, 2, 3} {
		if err := writeHTTPVersionInfo(&metricFailWriter{limit: limit}, results); err == nil {
			t.Fatalf("ignored output failure %d", limit)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer server.Close()
	for _, snapshot := range []bool{false, true} {
		out.Reset()
		var diag bytes.Buffer
		args := []string{"-expect-http-version", "2.0", "-prometheus"}
		path := filepath.Join(t.TempDir(), "uptime.prom")
		if snapshot {
			args = []string{"-expect-http-version", "2.0", "-prometheus-file", path}
		}
		if code := run(append(args, server.URL), &out, &diag); code != 1 {
			t.Fatalf("exit=%d stderr=%s", code, &diag)
		}
		data := out.Bytes()
		if snapshot {
			var err error
			data, err = os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
		}
		if !bytes.Contains(data, []byte(`version="HTTP/1.1"} 1`)) || !bytes.Contains(data, []byte(`state="MISMATCH"} 1`)) || !bytes.Contains(data, []byte(`uptime_monitor_target_success{target="`+server.URL+`",check_index="1"} 0`)) {
			t.Fatalf("metrics=%s", data)
		}
	}
}

func TestHTTPVersionPolicyPrecedence(t *testing.T) {
	for _, tc := range []struct {
		result CheckResult
		want   string
	}{
		{CheckResult{Status: 200, HTTPVersion: "HTTP/1.1", DurationMS: 1000}, "MISMATCH"},
		{CheckResult{Status: 503, HTTPVersion: "HTTP/1.1"}, "DOWN"},
		{CheckResult{State: "DOWN", Status: 200, HTTPVersion: "HTTP/1.1", Error: "body read failed"}, "DOWN"},
		{CheckResult{Status: 200}, "MISMATCH"},
	} {
		got := (checkPolicy{expectedHTTPVersion: "2.0", maxLatency: time.Nanosecond}).apply(tc.result, time.Now())
		if got.State != tc.want {
			t.Fatalf("result=%+v want=%s", got, tc.want)
		}
	}
}

func TestHTTPVersion10Observation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		connection, buffered, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer connection.Close()
		if _, err := io.WriteString(buffered, "HTTP/1.0 204 No Content\r\nConnection: close\r\n\r\n"); err != nil {
			t.Error(err)
			return
		}
		if err := buffered.Flush(); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	var out, diag bytes.Buffer
	if code := run([]string{"-json", "-expect-http-version", "1.0", server.URL}, &out, &diag); code != 0 || !strings.Contains(out.String(), `"http_version":"HTTP/1.0"`) {
		t.Fatalf("exit=%d stdout=%s stderr=%s", code, &out, &diag)
	}
}
