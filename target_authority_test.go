package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestInvalidTargetAuthorityRejectsBatchBeforeRequests(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.WriteHeader(204) }))
	defer server.Close()
	for _, invalid := range []string{
		"http://example.test:99999/", "http://example.test:65536/", "https://example.test:0/",
		"http://example.test:/", "http://[localhost]:80/", "http://::1/", "http://2001:db8::1/",
	} {
		for _, source := range []string{"arguments", "stdin", "file"} {
			dir := t.TempDir()
			snapshot := filepath.Join(dir, "uptime.prom")
			if err := os.WriteFile(snapshot, []byte("previous\n"), 0600); err != nil {
				t.Fatal(err)
			}
			invalidTarget := invalid + "?token=private-authority-marker"
			content := server.URL + "\n" + invalidTarget + "\n"
			args := []string{"-timeout", "100ms", "-prometheus-file", snapshot}
			switch source {
			case "arguments":
				args = append(args, server.URL, invalidTarget)
			case "stdin":
				args = append(args, "-file", "-")
			case "file":
				path := filepath.Join(dir, "targets.txt")
				if err := os.WriteFile(path, []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "-file", path)
			}
			var out, diag bytes.Buffer
			code := runWithInput(args, strings.NewReader(content), &out, &diag)
			if code != 2 || out.Len() != 0 || diag.Len() == 0 || hits.Load() != 0 {
				t.Fatalf("source=%s invalid=%q code=%d hits=%d out=%s diag=%s", source, invalid, code, hits.Load(), &out, &diag)
			}
			if strings.Contains(diag.String(), "private-authority-marker") {
				t.Fatal("invalid target leaked")
			}
			assertSnapshot(t, snapshot, "previous\n")
		}
	}
}

func TestTargetAuthorityBoundaries(t *testing.T) {
	for _, text := range []string{
		"http://example.test", "https://example.test", "https://EXAMPLE.test:00443/a", "http://localhost:1", "https://127.0.0.1:65535",
		"http://[::1]", "https://[2001:db8::1]:443/", "http://[fe80::1%25eth0]:80/a",
	} {
		parsed, err := url.Parse(text)
		if err != nil || !validTargetAuthority(parsed) {
			t.Fatalf("valid authority rejected: %s error=%v", text, err)
		}
	}
	for _, text := range []string{
		"http://example.test:0", "http://example.test:65536", "http://example.test:99999999999999999", "http://example.test:",
		"http://[localhost]", "http://[127.0.0.1]:80", "http://::1/", "http://2001:db8::1/",
	} {
		parsed, err := url.Parse(text)
		if err != nil {
			continue
		}
		if validTargetAuthority(parsed) {
			t.Fatalf("invalid authority accepted: %s", text)
		}
	}
}

func TestAuthorityValidationPreservesEscapedRequestTarget(t *testing.T) {
	observed := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { observed <- r.RequestURI; w.WriteHeader(204) }))
	defer server.Close()
	rawPath := "/service%2fv1/%25%26+value"
	rawQuery := "token=private-query-marker%2Fb%26c%25+d"
	target := server.URL + rawPath + "?" + rawQuery + "#private-fragment-marker"
	var out, diag bytes.Buffer
	code := run([]string{"-json", target}, &out, &diag)
	if code != 0 {
		t.Fatalf("code=%d out=%s diagnostics=%s", code, &out, &diag)
	}
	if got := <-observed; got != rawPath+"?"+rawQuery {
		t.Fatalf("rewrote encoded request target: %q", got)
	}
	var result CheckResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.URL != server.URL+rawPath || strings.Contains(out.String()+diag.String(), "private-") {
		t.Fatalf("incorrect sanitized URL: %s", &out)
	}
}
