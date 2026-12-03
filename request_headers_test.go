package main

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func requestHeadersFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "private-headers.json")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAuthenticatedHealthChecks(t *testing.T) {
	const token = "Bearer private-test-marker"
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") != token || r.Header.Get("X-Api-Key") != "demo-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/health", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	path := requestHeadersFile(t, `{"Authorization":"`+token+`","x-api-key":"demo-key"}`)
	var out, diagnostics bytes.Buffer
	if code := run([]string{server.URL}, &out, &diagnostics); code != 1 || !strings.Contains(out.String(), "status=401") {
		t.Fatalf("unauthenticated: code=%d output=%s diagnostics=%s", code, &out, &diagnostics)
	}
	for _, mode := range []string{"-json", "-prometheus", ""} {
		t.Run(mode, func(t *testing.T) {
			out.Reset()
			diagnostics.Reset()
			args := []string{"-request-headers", path, "-max-redirects", "1", "-concurrency", "4", "-summary"}
			if mode != "" {
				args = append(args, mode)
			}
			args = append(args, server.URL+"/health", server.URL+"/redirect", server.URL+"/ready", server.URL+"/live")
			if code := run(args, &out, &diagnostics); code != 0 {
				t.Fatalf("code=%d output=%s diagnostics=%s", code, &out, &diagnostics)
			}
			if strings.Contains(out.String()+diagnostics.String(), "private-test-marker") || strings.Contains(out.String()+diagnostics.String(), "demo-key") {
				t.Fatal("request credentials leaked into output")
			}
			if mode == "-json" {
				decoder := json.NewDecoder(&out)
				for i := 0; i < 4; i++ {
					var result CheckResult
					if err := decoder.Decode(&result); err != nil {
						t.Fatal(err)
					}
					if result.Status != 204 || result.State != "UP" {
						t.Fatalf("unexpected result: %+v", result)
					}
				}
			}
		})
	}
	if hits.Load() != 16 {
		t.Fatalf("request count=%d, want 16 including redirect hops", hits.Load())
	}
}

func TestRequestHeadersRejectInvalidConfigurationBeforeNetwork(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer server.Close()
	cases := []string{
		`{}`, `[]`, `null`, `{"Authorization":123}`, `{"Authorization":"secret","Authorization":"secret"}`,
		`{"Authorization":"secret","authorization":"secret"}`, `{"bad name":"secret"}`,
		`{"Authorization":"secret\r\nInjected: true"}`, `{"Authorization":"secret\u0000"}`, `{"Authorization":"secret\u007f"}`,
		`{"Authorization":"secret"} {}`, `{"Authorization":"secret"`,
		"{\"Authorization\":\"\xff\"}",
		`{"Authorization":"` + strings.Repeat("s", maxRequestHeadersBytes) + `"}`,
	}
	for _, name := range []string{"Host", "Content-Length", "Transfer-Encoding", "Connection", "Trailer", "Proxy-Authorization", "Proxy-Connection", "Keep-Alive", "Upgrade", "TE"} {
		cases = append(cases, `{"`+name+`":"secret"}`)
	}
	for i, content := range cases {
		path := requestHeadersFile(t, content)
		var out, diagnostics bytes.Buffer
		if code := run([]string{"-request-headers", path, server.URL}, &out, &diagnostics); code != 2 || out.Len() != 0 || !strings.Contains(diagnostics.String(), "request-headers") {
			t.Fatalf("case %d: code=%d output=%s diagnostics=%s", i, code, &out, &diagnostics)
		}
		if strings.Contains(diagnostics.String(), "secret") || strings.Contains(diagnostics.String(), path) {
			t.Fatalf("case %d: leaked configuration", i)
		}
	}
	var out, diagnostics bytes.Buffer
	if code := run([]string{"-request-headers", filepath.Join(t.TempDir(), "secret-missing-file"), server.URL}, &out, &diagnostics); code != 2 || strings.Contains(diagnostics.String(), "secret") {
		t.Fatalf("missing file: code=%d diagnostics=%s", code, &diagnostics)
	}
	if hits.Load() != 0 {
		t.Fatalf("made %d requests before validation", hits.Load())
	}
}

func TestRequestHeadersNeverReachOtherOrigin(t *testing.T) {
	var firstHits, otherHits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { otherHits.Add(1) }))
	defer other.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		firstHits.Add(1)
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Error("missing credentials on configured origin")
		}
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	defer first.Close()
	path := requestHeadersFile(t, `{"Authorization":"Bearer secret"}`)
	var out, diagnostics bytes.Buffer
	if code := run([]string{"-request-headers", path, first.URL, other.URL}, &out, &diagnostics); code != 2 || out.Len() != 0 {
		t.Fatalf("mixed origins code=%d output=%s", code, &out)
	}
	if firstHits.Load() != 0 || otherHits.Load() != 0 {
		t.Fatal("mixed-origin batch made requests")
	}
	out.Reset()
	diagnostics.Reset()
	if code := run([]string{"-request-headers", path, "-max-redirects", "10", "-json", first.URL}, &out, &diagnostics); code != 1 {
		t.Fatalf("redirect code=%d output=%s", code, &out)
	}
	if firstHits.Load() != 1 || otherHits.Load() != 0 {
		t.Fatal("followed cross-origin redirect")
	}
	if strings.Contains(out.String()+diagnostics.String(), "secret") {
		t.Fatal("credentials leaked")
	}
}

type closingHeaderTransport struct{ closed bool }

func (t *closingHeaderTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 204, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
}
func (t *closingHeaderTransport) CloseIdleConnections() { t.closed = true }

func TestRequestHeaderTransportClonesAndGuardsRequests(t *testing.T) {
	origin, _ := url.Parse("https://example.test")
	headers := http.Header{"Authorization": []string{"Bearer secret"}}
	calls := 0
	base := errorTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Authorization") != "Bearer secret" || r.Header.Get("X-Original") != "present" {
			t.Error("headers not merged")
		}
		r.Header.Set("Authorization", "changed")
		return &http.Response{StatusCode: 204, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	})
	transport := &requestHeaderTransport{base: base, headers: headers, origin: origin}
	req, _ := http.NewRequest("GET", "https://EXAMPLE.test:443/health", nil)
	req.Header.Set("X-Original", "present")
	response, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if req.Header.Get("Authorization") != "" || headers.Get("Authorization") != "Bearer secret" {
		t.Fatal("mutated original request or configuration")
	}
	for _, target := range []string{"https://other.test", "http://example.test", "https://example.test:444", "https://user:secret@example.test"} {
		request, _ := http.NewRequest("GET", target, nil)
		if _, err := transport.RoundTrip(request); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("failed to guard %s", target)
		}
	}
	if calls != 1 {
		t.Fatalf("base called %d times", calls)
	}
	closer := &closingHeaderTransport{}
	transport.base = closer
	(&http.Client{Transport: transport}).CloseIdleConnections()
	if !closer.closed {
		t.Fatal("idle connection cleanup was hidden by wrapper")
	}
	transport.base = base
	transport.CloseIdleConnections() // Wrapping transports without cleanup is valid.
}

func TestRequestHeadersPreserveTLSVerification(t *testing.T) {
	certificate, bundle := testCertificate(t, false, false)
	var hits atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") != "Bearer demo-token" {
			t.Error("authorization missing")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}}
	server.StartTLS()
	defer server.Close()
	path := requestHeadersFile(t, `{"Authorization":"Bearer demo-token"}`)
	for _, trusted := range []bool{false, true} {
		args := []string{"-request-headers", path, "-json"}
		want := 1
		if trusted {
			args = append(args, "-ca-file", writeCA(t, bundle))
			want = 0
		}
		args = append(args, server.URL)
		var out, diagnostics bytes.Buffer
		if code := run(args, &out, &diagnostics); code != want {
			t.Fatalf("trusted=%v code=%d output=%s diagnostics=%s", trusted, code, &out, &diagnostics)
		}
		var result CheckResult
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if !trusted && (result.ErrorKind != "tls_verification" || hits.Load() != 0) {
			t.Fatalf("TLS validation bypassed: %+v", result)
		}
		if trusted && (result.State != "UP" || hits.Load() != 1) {
			t.Fatalf("trusted endpoint not reached: %+v", result)
		}
	}
}

func TestAuthenticatedCheckRetainsRequestTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer demo-token" {
			t.Error("missing authorization")
		}
		<-r.Context().Done()
	}))
	defer server.Close()
	path := requestHeadersFile(t, `{"Authorization":"Bearer demo-token"}`)
	var out, diagnostics bytes.Buffer
	code := run([]string{"-request-headers", path, "-timeout", "20ms", "-json", server.URL}, &out, &diagnostics)
	var result CheckResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if code != 1 || result.ErrorKind != "timeout" || strings.Contains(out.String()+diagnostics.String(), "demo-token") {
		t.Fatalf("code=%d result=%+v diagnostics=%s", code, result, &diagnostics)
	}
}
