package main

import (
	"bytes"
	"context"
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

func TestCacheControlNoStoreDirectiveGrammar(t *testing.T) {
	cases := map[bool][]string{
		true: {
			"no-store", "NO-STORE", "private, no-store", "no-store, private",
			" \tNo-StOrE\t ", ",,no-store,,", "no-store, no-store",
			"private=\"a,b\", no-store", "extension=\"no-store\", no-store",
			"extension=\"a\\\"b,c\", no-store", "extension=\"a\\\\b\", no-store",
			"extension=\"\t\x80\", no-store", "extension = token, no-store",
		},
		false: {
			"", " ", ",,,", "private", "no-cache", "max-age=0", "x-no-store",
			"extension=no-store", "extension=\"no-store\"", "private=\"x,no-store\"",
			"\"no-store\"", "no-store=true", "no-store=\"\"", "no-store, no-store=1",
			"no-store, broken=", "no-store, broken=\"unterminated",
			"no-store, broken=\"closed\"junk", "no-store, broken=a b",
			"no store", "no-store; private", "no-store, =value",
			"no-store, extension=\"bad\rvalue\"", "no-store\n",
			"no-store, extension=\"bad\x00value\"", "no-store, extension=\"bad\x7fvalue\"",
			"no-store, extension=\"bad\\\nvalue\"", "no-store, extension=\"bad\\",
		},
	}
	for want, values := range cases {
		for _, value := range values {
			if got := cacheControlNoStore(http.Header{"Cache-Control": []string{value}}); got != want {
				t.Errorf("header=%q match=%t want=%t", value, got, want)
			}
		}
	}
	if cacheControlNoStore(nil) || cacheControlNoStore(http.Header{"Cache-Control": nil}) {
		t.Fatal("missing header passed")
	}
	if !cacheControlNoStore(http.Header{"cache-control": []string{"private", "NO-STORE"}}) {
		t.Fatal("repeated/case-folded field failed")
	}
	if cacheControlNoStore(http.Header{"Cache-Control": []string{"no-store", "broken="}}) {
		t.Fatal("malformed later field passed")
	}
	// No global parser state can leak between targets.
	if !cacheControlNoStore(http.Header{"Cache-Control": []string{"no-store"}}) || cacheControlNoStore(http.Header{}) {
		t.Fatal("independent responses affected each other")
	}
}

func TestNoStoreCLIOutputsAndPrivacy(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Ready", "yes")
		switch r.URL.Path {
		case "/ready":
			w.Header().Add("Cache-Control", "private")
			w.Header().Add("Cache-Control", "No-StOrE")
		case "/quoted":
			w.Header().Set("Cache-Control", "extension=\"private-marker,no-store\"")
		case "/bad":
			w.Header().Set("Cache-Control", "no-store, extension=")
		case "/down":
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(503)
		}
		io.WriteString(w, "{\"status\":\"healthy\"}")
	}))
	defer server.Close()
	for _, method := range []string{"GET", "HEAD"} {
		for _, mode := range []string{"json", "text", "prometheus", "snapshot", "junit"} {
			t.Run(method+"/"+mode, func(t *testing.T) {
				args := []string{"-proxy-mode", "direct", "-method", method, "-concurrency", "4", "-expect-no-store", "-expect-content-type", "application/json", "-expect-header", "X-Ready:yes"}
				path := filepath.Join(t.TempDir(), "checks.prom")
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
				for _, target := range []string{"/ready", "/quoted", "/bad", "/down"} {
					args = append(args, server.URL+target+"?private-query#private-fragment")
				}
				var out, diag bytes.Buffer
				if code := run(args, &out, &diag); code != 1 {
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
					t.Fatal("header value or URL secrets leaked")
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
						t.Fatalf("text=%s", data)
					}
				case "junit":
					suite := decodeJUnit(t, data).Suite
					if suite.Tests != 4 || suite.Failures != 3 || !strings.Contains(suite.Cases[1].Failure.Detail, "response_headers") {
						t.Fatalf("JUnit=%+v", suite)
					}
				default:
					if strings.Count(string(data), `reason="response_headers"} 1`) != 3 {
						t.Fatalf("metrics=%s", data)
					}
				}
			})
		}
	}
}

func TestNoStoreValidationBeforeNetworkAndSnapshotWrites(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(204)
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "checks.prom")
	for _, args := range [][]string{
		{"-expect-no-store", "-expect-header-absent", "cache-control"},
		{"-validate-config", "-expect-no-store", "-expect-header-absent", "Cache-Control"},
	} {
		var out, diag bytes.Buffer
		args = append(args, "-prometheus-file", path, server.URL)
		if code := run(args, &out, &diag); code != 2 || out.Len() != 0 || !strings.Contains(diag.String(), "both required and absent") {
			t.Fatalf("exit=%d stdout=%s stderr=%s", code, &out, &diag)
		}
	}
	var out, diag bytes.Buffer
	if code := run([]string{"-validate-config", "-expect-no-store", "-prometheus-file", path, server.URL}, &out, &diag); code != 0 || !strings.Contains(out.String(), `"valid":true`) {
		t.Fatalf("validate exit=%d stderr=%s", code, &diag)
	}
	if calls.Load() != 0 {
		t.Fatal("validation performed network requests")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("validation wrote a snapshot")
	}
}

func TestNoStoreFinalResponseScopeAndCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start-good":
			http.Redirect(w, r, "/ready", 302)
		case "/start-bad":
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, "/missing", 302)
		case "/ready":
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(204)
		default:
			w.WriteHeader(204)
		}
	}))
	defer server.Close()
	for _, path := range []string{"/start-good", "/start-bad", "/missing"} {
		var out, diag bytes.Buffer
		code := run([]string{"-json", "-proxy-mode", "direct", "-max-redirects", "1", "-expect-no-store", server.URL + path}, &out, &diag)
		want := 1
		if path == "/start-good" {
			want = 0
		}
		if code != want {
			t.Fatalf("path=%s exit=%d out=%s diag=%s", path, code, &out, &diag)
		}
	}
	var out, diag bytes.Buffer
	if code := run([]string{"-json", "-proxy-mode", "direct", server.URL + "/missing"}, &out, &diag); code != 0 || strings.Contains(out.String(), "headers_match") {
		t.Fatalf("disabled policy changed behavior: exit=%d out=%s", code, &out)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out.Reset()
	diag.Reset()
	code := runWithContext(ctx, []string{"-json", "-expect-no-store", server.URL}, strings.NewReader(""), &out, &diag)
	if code != 130 || strings.Contains(out.String(), "headers_match") {
		t.Fatalf("invented unobserved header verdict: exit=%d out=%s", code, &out)
	}
}

func TestNoStoreDoesNotReadTrailersAsResponseHeaders(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Trailer", "Cache-Control")
		io.WriteString(w, "healthy")
		w.Header().Set("Cache-Control", "no-store")
	}))
	defer server.Close()
	var out, diag bytes.Buffer
	code := run([]string{"-json", "-proxy-mode", "direct", "-expect-no-store", "-expect-body", "healthy", server.URL}, &out, &diag)
	var result CheckResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if code != 1 || result.HeadersMatch == nil || *result.HeadersMatch || result.BodyMatches == nil || !*result.BodyMatches {
		t.Fatalf("trailer passed header policy: exit=%d result=%+v diag=%s", code, result, &diag)
	}
}
