package main

import (
	"bytes"
	"context"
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
)

func TestAbsentHeaderParsingValidationAndConflicts(t *testing.T) {
	exact, err := parseHeaderExpectations([]string{"X-Ready:yes"})
	if err != nil {
		t.Fatal(err)
	}
	absent, err := parseAbsentHeaderExpectations([]string{"set-cookie", "SET-COOKIE", "X-Debug"}, exact)
	if err != nil || len(absent) != 2 || absent[0].name != "Set-Cookie" || !absent[0].absent {
		t.Fatalf("parsed=%+v err=%v", absent, err)
	}
	if !headersMatch(http.Header{"X-Ready": []string{"yes"}}, append(exact, absent...)) {
		t.Fatal("independent positive and absent assertions conflict")
	}
	for _, name := range []string{"", " X-Debug", "X-Debug ", "X-Debug:value", "X Debug", "X-Debug\r\nprivate-name", "X-☃", "X-Debug\x00"} {
		got, err := parseAbsentHeaderExpectations([]string{name}, nil)
		if err == nil || got != nil || strings.Contains(err.Error(), "private-name") {
			t.Fatalf("invalid name accepted/leaked: %q", name)
		}
	}
	for _, name := range []string{"content-encoding", "CONTENT-LENGTH", "transfer-encoding", "trailer"} {
		if _, err := parseAbsentHeaderExpectations([]string{name}, nil); err == nil {
			t.Fatal("transport-managed header absence could produce a false pass")
		}
	}
	for _, required := range [][]headerExpectation{exact, {{name: "Content-Type", mediaType: true, value: "application/json"}}} {
		if got, err := parseAbsentHeaderExpectations([]string{strings.ToLower(required[0].name)}, required); err == nil || got != nil {
			t.Fatal("contradictory expectation accepted")
		}
	}
	for _, headers := range []http.Header{nil, {}, {"Set-Cookie": nil}, {"Set-Cookie": []string{}}} {
		if !headersMatch(headers, absent) {
			t.Fatal("absent field failed")
		}
	}
	for _, headers := range []http.Header{{"Set-Cookie": []string{""}}, {"set-cookie": []string{""}}, {"SET-COOKIE": []string{" \t"}}, {"Set-Cookie": []string{"private-a", "private-b"}}, {"X-Debug": []string{"on"}}} {
		if headersMatch(headers, absent) {
			t.Fatal("present or empty field passed")
		}
	}
}

func TestAbsentHeaderCLIOutputsPrivacyAndCombinedPolicies(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Ready", "yes")
		switch r.URL.Path {
		case "/cookie":
			w.Header().Add("Set-Cookie", "private-cookie-one=1")
			w.Header().Add("Set-Cookie", "private-cookie-two=2")
		case "/empty":
			w.Header().Set("X-Debug", "")
		case "/down":
			w.Header().Set("Set-Cookie", "private-error-cookie=1")
			w.WriteHeader(503)
		}
		io.WriteString(w, `{"status":"healthy"}`)
	}))
	defer server.Close()
	for _, method := range []string{"GET", "HEAD"} {
		for _, mode := range []string{"json", "text", "prometheus", "snapshot", "junit"} {
			t.Run(method+"/"+mode, func(t *testing.T) {
				var out, diag bytes.Buffer
				args := []string{"-proxy-mode", "direct", "-method", method, "-concurrency", "3", "-expect-header", "X-Ready:yes", "-expect-content-type", "application/json", "-expect-header-absent", "set-cookie", "-expect-header-absent", "X-Debug"}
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
				for _, p := range []string{"/clean", "/cookie", "/empty", "/down"} {
					args = append(args, server.URL+p+"?private-query#private-fragment")
				}
				code := run(args, &out, &diag)
				if code != 1 {
					t.Fatalf("exit=%d stderr=%s", code, &diag)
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
					t.Fatal("private value/query leaked")
				}
				switch mode {
				case "json":
					decoder := json.NewDecoder(bytes.NewReader(data))
					for i, state := range []string{"UP", "MISMATCH", "MISMATCH", "DOWN"} {
						var result CheckResult
						if err := decoder.Decode(&result); err != nil {
							t.Fatal(err)
						}
						if result.State != state || result.HeadersMatch == nil || *result.HeadersMatch != (i == 0) || result.CheckIndex != i+1 {
							t.Fatalf("unexpected result %+v", result)
						}
						if i == 3 && strings.Join(result.FailureReasons, ",") != "status,response_headers" {
							t.Fatalf("combined reasons=%v", result.FailureReasons)
						}
					}
				case "text":
					if strings.Count(string(data), "MISMATCH") != 2 || !strings.Contains(string(data), "failure_reasons=status,response_headers") {
						t.Fatalf("text outcomes=%s", data)
					}
				case "junit":
					suite := decodeJUnit(t, data).Suite
					if suite.Tests != 4 || suite.Failures != 3 || !strings.Contains(suite.Cases[1].Failure.Detail, "response_headers") {
						t.Fatalf("JUnit outcomes=%+v", suite)
					}
				default:
					if strings.Count(string(data), `reason="response_headers"} 1`) != 3 || !strings.Contains(string(data), `state="MISMATCH"} 1`) {
						t.Fatalf("metric outcomes=%s", data)
					}
				}
			})
		}
	}
}

func TestAbsentHeaderConfigurationFailsBeforeRequests(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); w.WriteHeader(204) }))
	defer server.Close()
	for _, flags := range [][]string{
		{"-expect-header-absent", "private-name:bad"},
		{"-expect-header-absent", "Content-Encoding"},
		{"-expect-header-absent", "Trailer"},
		{"-expect-header-absent", "private-name\r\n"},
		{"-expect-header", "Set-Cookie:", "-expect-header-absent", "SET-COOKIE"},
		{"-expect-content-type", "application/json", "-expect-header-absent", "content-type"},
	} {
		var out, diag bytes.Buffer
		args := append(append([]string{"-json"}, flags...), server.URL)
		if code := run(args, &out, &diag); code != 2 || out.Len() != 0 || strings.Contains(diag.String(), "private-name") {
			t.Fatalf("exit=%d out=%s diag=%s", code, &out, &diag)
		}
	}
	var out, diag bytes.Buffer
	if code := run([]string{"-validate-config", "-expect-header-absent", "Set-Cookie", server.URL}, &out, &diag); code != 0 || !strings.Contains(out.String(), `"valid":true`) {
		t.Fatalf("validate exit=%d diag=%s", code, &diag)
	}
	if requests.Load() != 0 {
		t.Fatal("invalid/validation configuration performed HTTP requests")
	}
}

func TestAbsentHeaderChecksOnlyFinalResponseAndOmitsUnobserved(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path == "/start" {
			w.Header().Set("Set-Cookie", "private-middle-cookie=1")
			http.Redirect(w, r, "/final", 302)
			return
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	var out, diag bytes.Buffer
	if code := run([]string{"-json", "-proxy-mode", "direct", "-max-redirects", "1", "-expect-header-absent", "Set-Cookie", server.URL + "/start"}, &out, &diag); code != 0 || requests.Load() != 2 || strings.Contains(out.String(), "private-") {
		t.Fatalf("redirect exit=%d out=%s", code, &out)
	}
	var result CheckResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.HeadersMatch == nil || !*result.HeadersMatch {
		t.Fatal("intermediate header failed final response")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out.Reset()
	diag.Reset()
	code := runWithContext(ctx, []string{"-json", "-expect-header-absent", "Set-Cookie", server.URL}, strings.NewReader(""), &out, &diag)
	if code != 130 || strings.Contains(out.String(), "headers_match") {
		t.Fatalf("fabricated header verdict on cancel: exit=%d out=%s", code, &out)
	}
}

func TestAbsentHeadersOnHTTP2AndTrailerBoundary(t *testing.T) {
	certificate, bundle := testCertificate(t, false, false)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/empty" {
			w.Header().Set("X-Debug", "")
		}
		if r.URL.Path == "/trailer" {
			w.Header().Set("Trailer", "X-Debug")
			io.WriteString(w, "healthy")
			w.Header().Set("X-Debug", "private-trailer")
			return
		}
		w.WriteHeader(204)
	}))
	server.EnableHTTP2 = true
	server.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}}
	server.StartTLS()
	defer server.Close()
	ca := writeCA(t, bundle)
	for _, path := range []string{"/clean", "/empty", "/trailer"} {
		var out, diag bytes.Buffer
		args := []string{"-json", "-proxy-mode", "direct", "-ca-file", ca, "-expect-http-version", "2.0", "-expect-header-absent", "x-debug"}
		if path == "/trailer" {
			args = append(args, "-expect-body", "healthy")
		}
		args = append(args, server.URL+path)
		code := run(args, &out, &diag)
		want := 0
		if path == "/empty" {
			want = 1
		}
		var result CheckResult
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if code != want || result.HTTPVersion != "HTTP/2.0" || result.HeadersMatch == nil || *result.HeadersMatch != (want == 0) {
			t.Fatalf("path=%s exit=%d result=%+v diag=%s", path, code, result, &diag)
		}
	}
}
