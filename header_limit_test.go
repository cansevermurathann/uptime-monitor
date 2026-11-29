package main

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestResponseHeaderLimit(t *testing.T) {
	for _, protocol := range []string{"http1", "http2"} {
		for _, method := range []string{"GET", "HEAD"} {
			t.Run(protocol+"/"+method, func(t *testing.T) {
				var observedProtocol atomic.Int32
				server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					observedProtocol.Store(int32(r.ProtoMajor))
					size := 512
					if r.URL.Path == "/large" {
						size = 96 * 1024
					}
					w.Header().Set("X-Large", "private-header-marker"+strings.Repeat("x", size))
					w.Header().Set("X-Ready", "yes")
					w.WriteHeader(204)
				}))
				server.Config.ErrorLog = log.New(io.Discard, "", 0)
				var tlsArgs []string
				if protocol == "http2" {
					certificate, bundle := testCertificate(t, false, false)
					server.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}}
					server.EnableHTTP2 = true
					server.StartTLS()
					tlsArgs = []string{"-ca-file", writeCA(t, bundle)}
				} else {
					server.Start()
				}
				defer server.Close()
				for _, tc := range []struct {
					name, path string
					flags      []string
					code       int
				}{
					{"small default", "/small", nil, 0},
					{"large default rejected", "/large", nil, 1},
					{"larger explicit limit", "/large", []string{"-max-header-bytes", "131072"}, 0},
					{"small explicit limit rejected", "/small", []string{"-max-header-bytes", "128"}, 1},
				} {
					t.Run(tc.name, func(t *testing.T) {
						args := append([]string{"-json", "-method", method, "-expect-header", "X-Ready:yes"}, tlsArgs...)
						args = append(args, tc.flags...)
						args = append(args, server.URL+tc.path+"?token=private-query-marker")
						var out, diagnostics bytes.Buffer
						code := run(args, &out, &diagnostics)
						var result CheckResult
						if err := json.Unmarshal(out.Bytes(), &result); err != nil {
							t.Fatal(err)
						}
						if code != tc.code {
							t.Fatalf("exit=%d want=%d result=%+v diagnostics=%s", code, tc.code, result, &diagnostics)
						}
						if tc.code == 0 {
							if result.State != "UP" || result.Status != 204 || result.HeadersMatch == nil || !*result.HeadersMatch {
								t.Fatalf("result=%+v", result)
							}
						} else if result.State != "DOWN" || result.Status != 0 || result.Error == "" || result.ErrorKind == "" || result.HeadersMatch != nil {
							t.Fatalf("rejected headers must remain a request failure: %+v", result)
						}
						for _, marker := range []string{"private-header-marker", "private-query-marker"} {
							if strings.Contains(out.String()+diagnostics.String(), marker) {
								t.Fatal("header failure exposed private data")
							}
						}
					})
				}
				wantProtocol := int32(1)
				if protocol == "http2" {
					wantProtocol = 2
				}
				if observedProtocol.Load() != wantProtocol {
					t.Fatalf("test used HTTP/%d, want HTTP/%d", observedProtocol.Load(), wantProtocol)
				}
			})
		}
	}
}

func TestHeaderLimitValidationBeforeRequests(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer server.Close()
	for _, limit := range []string{"0", "-1", "16777217"} {
		var out, diagnostics bytes.Buffer
		code := run([]string{"-max-header-bytes", limit, server.URL}, &out, &diagnostics)
		if code != 2 || out.Len() != 0 || !strings.Contains(diagnostics.String(), "max-header-bytes") {
			t.Fatalf("exit=%d out=%q diagnostics=%q", code, &out, &diagnostics)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("invalid configuration made requests")
	}
}

func TestOversizedHeadersDoNotStopBatchOrChangeDefaultTransport(t *testing.T) {
	originalLimit := http.DefaultTransport.(*http.Transport).MaxResponseHeaderBytes
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/large" {
			w.Header().Set("X-Large", strings.Repeat("x", 96*1024))
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	var out, diagnostics bytes.Buffer
	code := run([]string{"-json", "-summary", "-concurrency", "2", server.URL + "/large", server.URL + "/small"}, &out, &diagnostics)
	if code != 1 {
		t.Fatalf("exit=%d diagnostics=%s", code, &diagnostics)
	}
	decoder := json.NewDecoder(&out)
	for _, state := range []string{"DOWN", "UP"} {
		var result CheckResult
		if err := decoder.Decode(&result); err != nil {
			t.Fatal(err)
		}
		if result.State != state {
			t.Fatalf("result=%+v want=%s", result, state)
		}
	}
	var extra CheckResult
	if err := decoder.Decode(&extra); err != io.EOF {
		t.Fatalf("extra output: %v", err)
	}
	if !strings.Contains(diagnostics.String(), "total=2 up=1 down=1") {
		t.Fatalf("summary=%s", &diagnostics)
	}
	if http.DefaultTransport.(*http.Transport).MaxResponseHeaderBytes != originalLimit {
		t.Fatal("shared default transport was modified")
	}
}
