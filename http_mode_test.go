package main

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestHTTPModeTLSNegotiationRedirectsAndOutputs(t *testing.T) {
	var lock sync.Mutex
	var observed []string
	cert, bundle := testCertificate(t, false, false)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lock.Lock()
		observed = append(observed, r.Method+" "+r.Proto)
		lock.Unlock()
		if r.Header.Get("Authorization") != "private-mode-header" {
			t.Error("custom request header lost")
		}
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/health", http.StatusTemporaryRedirect)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":"healthy"}`))
	}))
	server.EnableHTTP2 = true
	server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	server.StartTLS()
	defer server.Close()
	ca := writeCA(t, bundle)
	headers := requestHeadersFile(t, `{"Authorization":"private-mode-header"}`)
	defaultProtocols := http.DefaultTransport.(*http.Transport).Protocols
	for _, mode := range []string{"", "http1", "auto"} {
		want := "HTTP/2.0"
		if mode == "http1" {
			want = "HTTP/1.1"
		}
		for _, method := range []string{"GET", "HEAD"} {
			for _, output := range []string{"json", "text", "prometheus", "snapshot", "junit"} {
				args := []string{"-proxy-mode", "direct", "-ca-file", ca, "-min-tls-version", "1.3",
					"-request-headers", headers, "-method", method, "-max-redirects", "1",
					"-concurrency", "3", "-expect-http-version", strings.TrimPrefix(want, "HTTP/")}
				if mode != "" {
					args = append(args, "-http-mode", mode)
				}
				if method == "GET" {
					args = append(args, "-expect-json", `{"pointer":"/status","value":"healthy"}`)
				}
				path := filepath.Join(t.TempDir(), "checks.prom")
				switch output {
				case "snapshot":
					args = append(args, "-prometheus-file", path)
				case "text":
				default:
					args = append(args, "-"+output)
				}
				args = append(args, server.URL+"/redirect?private-query", server.URL+"/health", server.URL+"/health")
				lock.Lock()
				observed = nil
				lock.Unlock()
				var out, diag bytes.Buffer
				code := run(args, &out, &diag)
				if code != 0 || diag.Len() != 0 {
					t.Fatalf("mode=%q method=%s output=%s exit=%d out=%s diag=%s", mode, method, output, code, &out, &diag)
				}
				lock.Lock()
				calls := append([]string(nil), observed...)
				lock.Unlock()
				if len(calls) != 4 {
					t.Fatalf("redirect/concurrency request count=%d want=4", len(calls))
				}
				for _, call := range calls {
					if call != method+" "+want {
						t.Fatalf("mode=%q actual server request=%q want=%q", mode, call, method+" "+want)
					}
				}
				data := out.Bytes()
				if output == "snapshot" {
					if len(data) != 0 {
						t.Fatal("snapshot wrote stdout")
					}
					var err error
					data, err = os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
				}
				if bytes.Contains(data, []byte("private-")) {
					t.Fatal("private request values leaked")
				}
				switch output {
				case "json":
					decoder := json.NewDecoder(bytes.NewReader(data))
					for index := 1; index <= 3; index++ {
						var result CheckResult
						if err := decoder.Decode(&result); err != nil {
							t.Fatal(err)
						}
						if result.CheckIndex != index || result.State != "UP" || result.HTTPVersion != want || result.TLSVersion != "TLS 1.3" {
							t.Fatalf("mode=%q result=%+v", mode, result)
						}
					}
					if err := decoder.Decode(new(CheckResult)); err != io.EOF {
						t.Fatal("extra JSON result")
					}
				case "text":
					if bytes.Count(data, []byte(`http_version="`+want+`"`)) != 3 {
						t.Fatalf("text lost observed protocol: %s", data)
					}
				case "junit":
					var report junitReport
					if err := xml.Unmarshal(data, &report); err != nil || report.Suite.Tests != 3 || report.Suite.Failures != 0 {
						t.Fatalf("JUnit failed: err=%v data=%s", err, data)
					}
				default:
					if bytes.Count(data, []byte(`version="`+want+`"} 1`)) != 3 {
						t.Fatalf("metrics lost observed protocol: %s", data)
					}
				}
			}
		}
	}
	if http.DefaultTransport.(*http.Transport).Protocols != defaultProtocols {
		t.Fatal("changed the global transport protocol set")
	}
}

func TestHTTPModePreflightAndPlainHTTP(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Proto != "HTTP/1.1" {
			t.Error("unexpected cleartext protocol")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	snapshot := filepath.Join(t.TempDir(), "checks.prom")
	for _, flags := range [][]string{
		{"-http-mode", ""},
		{"-http-mode", "HTTP1"},
		{"-http-mode", "private-invalid-mode"},
		{"-http-mode", "http2"},
		{"-http-mode", "http1", "-expect-http-version", "2.0"},
	} {
		for _, validate := range []bool{false, true} {
			if err := os.WriteFile(snapshot, []byte("previous\n"), 0600); err != nil {
				t.Fatal(err)
			}
			args := append([]string{"-prometheus-file", snapshot}, flags...)
			if validate {
				args = append(args, "-validate-config")
			}
			var out, diag bytes.Buffer
			if code := run(append(args, server.URL), &out, &diag); code != 2 || out.Len() != 0 || !strings.Contains(diag.String(), "http-mode") || strings.Contains(diag.String(), "private-") {
				t.Fatalf("flags=%v validate=%v code=%d out=%s diag=%s", flags, validate, code, &out, &diag)
			}
			assertSnapshot(t, snapshot, "previous\n")
			entries, err := os.ReadDir(filepath.Dir(snapshot))
			if err != nil || len(entries) != 1 {
				t.Fatal("invalid mode created a staging file")
			}
		}
	}
	for _, mode := range []string{"auto", "http1"} {
		var out, diag bytes.Buffer
		if code := run([]string{"-http-mode", mode, "-validate-config", "-prometheus-file", snapshot, server.URL}, &out, &diag); code != 0 {
			t.Fatalf("valid preflight mode=%s code=%d diag=%s", mode, code, &diag)
		}
		assertSnapshot(t, snapshot, "previous\n")
	}
	if hits.Load() != 0 {
		t.Fatal("configuration checks sent HTTP requests")
	}
	for _, mode := range []string{"auto", "http1"} {
		for _, method := range []string{"GET", "HEAD"} {
			var out, diag bytes.Buffer
			if code := run([]string{"-http-mode", mode, "-method", method, "-expect-http-version", "1.1", server.URL}, &out, &diag); code != 0 {
				t.Fatalf("plain HTTP mode=%s method=%s code=%d diag=%s", mode, method, code, &diag)
			}
		}
	}
	if hits.Load() != 4 {
		t.Fatalf("plain HTTP request count=%d", hits.Load())
	}
}

func TestHTTPModeKeepsCertificateVerification(t *testing.T) {
	server, _ := tlsInfoServer(t, tls.VersionTLS13)
	for _, mode := range []string{"auto", "http1"} {
		var out, diag bytes.Buffer
		code := run([]string{"-http-mode", mode, "-json", server.URL}, &out, &diag)
		var result CheckResult
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if code != 1 || result.ErrorKind != "tls_verification" || result.HTTPVersion != "" || result.State != "DOWN" {
			t.Fatalf("mode=%s code=%d result=%+v diag=%s", mode, code, result, &diag)
		}
	}
}
