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

func TestJSONPresencePointerSemantics(t *testing.T) {
	for _, tc := range []struct {
		body, pointer string
		want          bool
	}{
		{`{"x":null}`, "/x", true},
		{`{"x":false}`, "/x", true},
		{`{"x":0}`, "/x", true},
		{`{"x":""}`, "/x", true},
		{`{}`, "/x", false},
		{`null`, "", true},
		{`false`, "", true},
		{`[]`, "", true},
		{`{"":null}`, "/", true},
		{`{"a/b":{"~1":null}}`, "/a~1b/~01", true},
		{`{"a/b":{"~1":null}}`, "/a~1b/~1", false},
		{`{"list":[null,false]}`, "/list/0", true},
		{`{"list":[null,false]}`, "/list/1", true},
		{`{"list":[null,false]}`, "/list/2", false},
		{`{"list":[null,false]}`, "/list/01", false},
		{`{"list":[null,false]}`, "/list/-", false},
		{`{"list":[null]}`, "/list/999999999999999999999999", false},
		{`{"01":null}`, "/01", true},
		{`{"x":null}`, "/x/child", false},
		{`{"x":1,"x":2}`, "/x", false},
		{`{"x":1} {}`, "", false},
		{"invalid private-json", "", false},
		{strings.Repeat(" ", jsonBodyLimit+1), "", false},
	} {
		expected, err := parseJSONPresence(tc.pointer)
		if err != nil || expected.matches([]byte(tc.body)) != tc.want {
			t.Fatalf("pointer=%q want=%v err=%v", tc.pointer, tc.want, err)
		}
	}
	for _, pointer := range []string{"private-invalid", "#/x", "/~2", "/dangling~", string([]byte{'/', 0xff}), "/" + strings.Repeat("x", jsonBodyLimit)} {
		if _, err := parseJSONPresence(pointer); err == nil || strings.Contains(err.Error(), "private-invalid") {
			t.Fatal("invalid pointer accepted or echoed")
		}
	}
	if _, err := parseJSONPresence("/" + strings.Repeat("x", jsonBodyLimit-1)); err != nil {
		t.Fatal("exact pointer size limit rejected")
	}
}

func TestJSONPresenceCLICombinedPoliciesAndOutputs(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":"healthy","build":{"id":null},"detail":"private-body-marker"}`))
	}))
	defer server.Close()
	for _, pointer := range []string{"/build/id", "/missing"} {
		for _, mode := range []string{"json", "text", "prometheus", "snapshot", "junit"} {
			args := []string{"-expect-json", `{"pointer":"/status","value":"healthy"}`,
				"-expect-json-exists", pointer, "-expect-json-exists", "", "-expect-json-exists", "/detail"}
			path := filepath.Join(t.TempDir(), "checks.prom")
			if mode == "snapshot" {
				args = append(args, "-prometheus-file", path)
			} else if mode != "text" {
				args = append(args, "-"+mode)
			}
			var out, diag bytes.Buffer
			code := run(append(args, server.URL+"?private-query"), &out, &diag)
			wantCode, wantState := 0, "UP"
			if pointer == "/missing" {
				wantCode, wantState = 1, "MISMATCH"
			}
			if code != wantCode || diag.Len() != 0 {
				t.Fatalf("pointer=%s mode=%s code=%d diag=%s", pointer, mode, code, &diag)
			}
			data := out.Bytes()
			if mode == "snapshot" {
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
				t.Fatal("request or response values leaked")
			}
			switch mode {
			case "json":
				var result CheckResult
				if err := json.Unmarshal(data, &result); err != nil || result.State != wantState || result.JSONMatches == nil || *result.JSONMatches != (wantCode == 0) || result.JSONBodyTooLarge == nil || *result.JSONBodyTooLarge {
					t.Fatalf("result=%+v err=%v", result, err)
				}
			case "text":
				if !bytes.HasPrefix(data, []byte(wantState+" ")) {
					t.Fatalf("wrong text state: %s", data)
				}
			case "junit":
				report := decodeJUnit(t, data)
				if report.Suite.Tests != 1 || report.Suite.Failures != wantCode {
					t.Fatalf("wrong JUnit verdict: %+v", report)
				}
			default:
				if !bytes.Contains(data, []byte(`state="`+wantState+`"} 1`)) {
					t.Fatalf("wrong metric verdict: %s", data)
				}
			}
		}
	}
	if hits.Load() != 10 {
		t.Fatalf("combined assertions made extra requests: %d", hits.Load())
	}
}

func TestJSONPresencePreflightPreservesSnapshot(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer server.Close()
	directory := t.TempDir()
	snapshot := filepath.Join(directory, "checks.prom")
	for _, flags := range [][]string{
		{"-expect-json-exists", "private-invalid-pointer"},
		{"-expect-json-exists", "/~2"},
		{"-expect-json-exists", "/x", "-method", "HEAD"},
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
			if code := run(append(args, server.URL), &out, &diag); code != 2 || out.Len() != 0 || diag.Len() == 0 || strings.Contains(diag.String(), "private-") {
				t.Fatalf("code=%d out=%s diag=%s", code, &out, &diag)
			}
			assertSnapshot(t, snapshot, "previous\n")
		}
	}
	var out, diag bytes.Buffer
	if code := run([]string{"-validate-config", "-expect-json-exists", "/build/id", "-prometheus-file", snapshot, server.URL}, &out, &diag); code != 0 {
		t.Fatalf("valid preflight code=%d diag=%s", code, &diag)
	}
	assertSnapshot(t, snapshot, "previous\n")
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 1 || hits.Load() != 0 {
		t.Fatal("preflight had HTTP or filesystem side effects")
	}
}

func TestJSONPresenceOnlyAndValueConjunction(t *testing.T) {
	present, _ := parseJSONPresence("/build")
	value, _ := parseJSONExpectation(`{"pointer":"/status","value":"healthy"}`)
	for _, tc := range []struct {
		body string
		want bool
	}{
		{`{"status":"healthy","build":null}`, true},
		{`{"status":"unhealthy","build":null}`, false},
		{`{"status":"healthy"}`, false},
	} {
		if got := (jsonExpectations{present, value}).matches([]byte(tc.body)); got != tc.want {
			t.Fatalf("combined verdict=%v want=%v", got, tc.want)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"build":null}`)) }))
	defer server.Close()
	var out, diag bytes.Buffer
	if code := run([]string{"-expect-json-exists", "/build", server.URL}, &out, &diag); code != 0 || !strings.Contains(out.String(), "json_body_too_large=false") {
		t.Fatalf("presence-only code=%d out=%s diag=%s", code, &out, &diag)
	}
}
