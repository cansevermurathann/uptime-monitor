package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestContentTypeExpectationValidation(t *testing.T) {
	for _, raw := range []string{"application/json", " Application/JSON ", "application/problem+json", "text/plain"} {
		got, err := parseContentTypeExpectation(raw)
		if err != nil || got == nil || !got.mediaType || got.name != "Content-Type" {
			t.Fatalf("%q: %+v %v", raw, got, err)
		}
	}
	got, err := parseContentTypeExpectation("")
	if got != nil || err != nil {
		t.Fatalf("disabled: %+v %v", got, err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer server.Close()
	for _, raw := range []string{"json", "application/", "/json", "*/*", "application/*", "application/json; charset=utf-8", "application/json;", "application/json, text/html", "application/json\r\nprivate-marker", "application/" + strings.Repeat("x", 257)} {
		var out, diag bytes.Buffer
		code := run([]string{"-expect-content-type", raw, server.URL}, &out, &diag)
		if code != 2 || out.Len() != 0 || !strings.Contains(diag.String(), "expect-content-type requires") || strings.Contains(diag.String(), raw) || strings.Contains(diag.String(), "private-marker") {
			t.Fatalf("%q: exit=%d stdout=%s stderr=%s", raw, code, &out, &diag)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("invalid expectation sent a request")
	}
}

func TestContentTypeMatchingHTTPAndHead(t *testing.T) {
	for _, tc := range []struct {
		name   string
		values []string
		want   bool
	}{
		{"json", []string{"application/json"}, true},
		{"parameters", []string{`Application/JSON; charset="utf-8"; profile="health"`}, true},
		{"wrong type", []string{"text/html"}, false},
		{"suffix is different", []string{"application/problem+json"}, false},
		{"malformed parameter", []string{"application/json; charset"}, false},
		{"conflicting parameters", []string{"application/json; charset=utf-8; charset=ascii"}, false},
		{"combined", []string{"application/json, text/html"}, false},
		{"missing", nil, false},
		{"duplicates", []string{"application/json", "application/json"}, false},
		{"conflicting fields", []string{"application/json", "text/html"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// A nil value suppresses net/http's content-type sniffing.
				w.Header()["Content-Type"] = tc.values
				w.WriteHeader(200)
			}))
			defer server.Close()
			for _, method := range []string{"GET", "HEAD"} {
				var out, diag bytes.Buffer
				code := run([]string{"-json", "-method", method, "-expect-content-type", "Application/JSON", server.URL + "?key=private-marker"}, &out, &diag)
				var got CheckResult
				if err := json.Unmarshal(out.Bytes(), &got); err != nil {
					t.Fatal(err)
				}
				wantExit, wantState := 1, "MISMATCH"
				if tc.want {
					wantExit, wantState = 0, "UP"
				}
				if code != wantExit || got.State != wantState || got.HeadersMatch == nil || *got.HeadersMatch != tc.want {
					t.Fatalf("exit=%d result=%+v stderr=%s", code, got, &diag)
				}
				if strings.Contains(out.String()+diag.String(), "private-marker") {
					t.Fatal("private query leaked")
				}
			}
		})
	}
}

func TestContentTypeComposesWithHeaderBodyAndStatusChecks(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("X-Health", "yes")
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/ok", 302)
			return
		case "/down":
			w.WriteHeader(503)
		case "/broken":
			w.Header().Set("Content-Length", "100")
		}
		w.Write([]byte(`{"status":"healthy"}`))
	}))
	defer server.Close()
	for _, tc := range []struct {
		args        []string
		path, state string
		exit        int
		match       bool
	}{
		{[]string{"-expect-header", "X-Health:yes", "-expect-json", `{"pointer":"/status","value":"healthy"}`}, "/ok", "UP", 0, true},
		{[]string{"-expect-header", "Content-Type:application/json"}, "/ok", "MISMATCH", 1, false},
		{[]string{"-expect-header", "X-Health:no"}, "/ok", "MISMATCH", 1, false},
		{[]string{"-max-redirects", "1"}, "/redirect", "UP", 0, true},
		{nil, "/down", "DOWN", 1, true},
		{[]string{"-expect-body", "healthy"}, "/broken", "DOWN", 1, true},
	} {
		var out, diag bytes.Buffer
		args := append([]string{"-json", "-expect-content-type", "application/json"}, tc.args...)
		code := run(append(args, server.URL+tc.path), &out, &diag)
		var got CheckResult
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if code != tc.exit || got.State != tc.state || got.HeadersMatch == nil || *got.HeadersMatch != tc.match {
			t.Fatalf("%+v: exit=%d result=%+v stderr=%s", tc, code, got, &diag)
		}
	}
}

func TestContentTypeMismatchMetricsAndDefault(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; private=private-marker")
		w.WriteHeader(200)
	}))
	defer server.Close()
	var out, diag bytes.Buffer
	if code := run([]string{"-json", server.URL}, &out, &diag); code != 0 || strings.Contains(out.String(), "headers_match") {
		t.Fatalf("default changed: exit=%d %s", code, &out)
	}
	for _, mode := range []string{"text", "prometheus", "snapshot"} {
		out.Reset()
		diag.Reset()
		args := []string{"-expect-content-type", "application/json"}
		path := filepath.Join(t.TempDir(), "uptime.prom")
		if mode == "prometheus" {
			args = append(args, "-prometheus")
		} else if mode == "snapshot" {
			args = append(args, "-prometheus-file", path)
		}
		code := run(append(args, server.URL), &out, &diag)
		data := out.Bytes()
		if mode == "snapshot" {
			var err error
			data, err = os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
		}
		if code != 1 || !bytes.Contains(data, []byte("MISMATCH")) || bytes.Contains(data, []byte("private-marker")) {
			t.Fatalf("%s: exit=%d output=%s stderr=%s", mode, code, data, &diag)
		}
	}
}
