package main

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSameOrigin(t *testing.T) {
	for _, tc := range []struct {
		first, next string
		match       bool
	}{
		{"http://example.test/a", "http://EXAMPLE.test:80/b", true},
		{"https://example.test/a", "https://example.test:443/b", true},
		{"http://example.test:080/a", "http://example.test/b", true},
		{"http://example.test:8000/a", "http://example.test:8000/b?x=1", true},
		{"http://example.test", "https://example.test", false},
		{"https://example.test", "http://example.test", false},
		{"http://example.test", "http://other.test", false},
		{"http://example.test:8000", "http://example.test:8001", false},
		{"http://example.test", "http://sub.example.test", false},
		{"http://[::1]:80/a", "http://[::1]/b", true},
		{"http://[fe80::1%25eth0]/a", "http://[fe80::1%25ETH0]/b", false},
		{"http://example.test:99999", "http://example.test:99999", false},
		{"ftp://example.test/a", "ftp://example.test/b", false},
	} {
		t.Run(tc.first+" -> "+tc.next, func(t *testing.T) {
			first, err := url.Parse(tc.first)
			if err != nil {
				t.Fatal(err)
			}
			next, err := url.Parse(tc.next)
			if err != nil {
				t.Fatal(err)
			}
			if got := sameOrigin(first, next); got != tc.match {
				t.Fatalf("sameOrigin=%v want=%v", got, tc.match)
			}
		})
	}
}

func TestRedirectChainLimitsAndMethods(t *testing.T) {
	for _, method := range []string{"GET", "HEAD"} {
		for _, tc := range []struct{ limit, requests, status, exit int }{
			{0, 1, 302, 1}, {1, 2, 302, 1}, {2, 3, 204, 0},
		} {
			t.Run(fmt.Sprintf("%s limit=%d", method, tc.limit), func(t *testing.T) {
				var calls atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					if r.Method != method {
						t.Errorf("method=%s want=%s", r.Method, method)
					}
					switch r.URL.Path {
					case "/start":
						http.Redirect(w, r, "/middle", 302)
					case "/middle":
						http.Redirect(w, r, "/final", 302)
					default:
						w.WriteHeader(204)
					}
				}))
				defer server.Close()
				var out, diagnostics bytes.Buffer
				code := run([]string{"-json", "-method", method, "-max-redirects", fmt.Sprint(tc.limit), server.URL + "/start?token=private-query-marker"}, &out, &diagnostics)
				var result CheckResult
				if err := json.Unmarshal(out.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if code != tc.exit || result.Status != tc.status || calls.Load() != int32(tc.requests) || result.URL != server.URL+"/start" {
					t.Fatalf("exit=%d result=%+v calls=%d", code, result, calls.Load())
				}
				if strings.Contains(out.String()+diagnostics.String(), "private-query-marker") {
					t.Fatal("query leaked")
				}
			})
		}
	}
}

func TestRedirectsNeverCrossOriginsOrCarryURLCredentials(t *testing.T) {
	var destinationCalls atomic.Int32
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { destinationCalls.Add(1) }))
	defer destination.Close()
	for _, credentials := range []bool{false, true} {
		t.Run(fmt.Sprint("credentials=", credentials), func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				location := destination.URL + "/private-destination-marker"
				if credentials {
					location = "http://user:private-password-marker@" + r.Host + "/other"
				}
				http.Redirect(w, r, location, 302)
			}))
			defer server.Close()
			var out, diagnostics bytes.Buffer
			code := run([]string{"-json", "-max-redirects", "3", server.URL}, &out, &diagnostics)
			var result CheckResult
			if err := json.Unmarshal(out.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if code != 1 || result.Status != 302 || calls.Load() != 1 || destinationCalls.Load() != 0 {
				t.Fatalf("exit=%d result=%+v source=%d destination=%d", code, result, calls.Load(), destinationCalls.Load())
			}
			if strings.Contains(out.String()+diagnostics.String(), "private-") {
				t.Fatal("redirect location or credentials leaked")
			}
		})
	}
}

func TestHTTPSDowngradeRedirectIsNotFollowed(t *testing.T) {
	var plainCalls atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { plainCalls.Add(1) }))
	defer plain.Close()
	certificate, bundle := testCertificate(t, false, false)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, plain.URL, 302) }))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}}
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	var out, diagnostics bytes.Buffer
	code := run([]string{"-json", "-ca-file", writeCA(t, bundle), "-max-redirects", "3", server.URL}, &out, &diagnostics)
	var result CheckResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if code != 1 || result.Status != 302 || plainCalls.Load() != 0 {
		t.Fatalf("exit=%d result=%+v plain calls=%d", code, result, plainCalls.Load())
	}
}

func TestRedirectFinalBodyChecksAndLoopBound(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/loop" {
			http.Redirect(w, r, "/loop", 302)
			return
		}
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/final", 307)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"status":"healthy"}`)
	}))
	defer server.Close()
	var out, diagnostics bytes.Buffer
	code := run([]string{"-json", "-max-redirects", "1", "-expect-json", `{"pointer":"/status","value":"healthy"}`, "-expect-header", "Content-Type:application/json", server.URL + "/start"}, &out, &diagnostics)
	var result CheckResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if code != 0 || result.State != "UP" || result.JSONMatches == nil || !*result.JSONMatches || result.HeadersMatch == nil || !*result.HeadersMatch || calls.Load() != 2 {
		t.Fatalf("exit=%d result=%+v calls=%d", code, result, calls.Load())
	}
	out.Reset()
	diagnostics.Reset()
	calls.Store(0)
	code = run([]string{"-json", "-max-redirects", "3", server.URL + "/loop"}, &out, &diagnostics)
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if code != 1 || result.Status != 302 || calls.Load() != 4 {
		t.Fatalf("loop exit=%d result=%+v calls=%d", code, result, calls.Load())
	}
}

func TestRedirectTimeoutAndInvalidLimit(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/blocked", 302)
			return
		}
		<-r.Context().Done()
	}))
	defer server.Close()
	for _, limit := range []string{"-1", "11"} {
		var out, diagnostics bytes.Buffer
		code := run([]string{"-max-redirects", limit, server.URL}, &out, &diagnostics)
		if code != 2 || out.Len() != 0 || calls.Load() != 0 {
			t.Fatalf("invalid limit exit=%d calls=%d", code, calls.Load())
		}
	}
	var out, diagnostics bytes.Buffer
	code := run([]string{"-json", "-max-redirects", "1", "-timeout", "200ms", server.URL + "/start"}, &out, &diagnostics)
	var result CheckResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if code != 1 || result.State != "DOWN" || result.ErrorKind != "timeout" || calls.Load() != 2 {
		t.Fatalf("exit=%d result=%+v calls=%d", code, result, calls.Load())
	}
}

func TestRedirectBudgetsArePerConcurrentTarget(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if strings.HasPrefix(r.URL.Path, "/start/") {
			http.Redirect(w, r, "/final", 302)
			return
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	args := []string{"-json", "-concurrency", "4", "-max-redirects", "1"}
	for i := 0; i < 8; i++ {
		args = append(args, server.URL+fmt.Sprintf("/start/%d", i))
	}
	var out, diagnostics bytes.Buffer
	code := run(args, &out, &diagnostics)
	if code != 0 || calls.Load() != 16 {
		t.Fatalf("exit=%d calls=%d diagnostics=%s", code, calls.Load(), &diagnostics)
	}
	decoder := json.NewDecoder(&out)
	for i := 0; i < 8; i++ {
		var result CheckResult
		if err := decoder.Decode(&result); err != nil {
			t.Fatal(err)
		}
		if result.State != "UP" || result.Status != 204 || result.URL != server.URL+fmt.Sprintf("/start/%d", i) {
			t.Fatalf("result %d: %+v", i, result)
		}
	}
}
