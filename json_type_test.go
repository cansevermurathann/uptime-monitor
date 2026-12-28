package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestJSONTypeMatrix(t *testing.T) {
	for _, sample := range []struct{ raw, kind string }{
		{`{}`, "object"}, {`{"x":1}`, "object"}, {`[]`, "array"}, {`[null]`, "array"},
		{`""`, "string"}, {`"123"`, "string"}, {`"true"`, "string"},
		{`0`, "number"}, {`1.0`, "number"}, {`-2.5e-3`, "number"},
		{`1e99999`, "number"}, {`9007199254740993`, "number"},
		{`true`, "boolean"}, {`false`, "boolean"}, {`null`, "null"},
	} {
		for _, kind := range []string{"object", "array", "string", "number", "boolean", "null"} {
			raw, err := json.Marshal(map[string]string{"pointer": "", "type": kind})
			if err != nil {
				t.Fatal(err)
			}
			expected, err := parseJSONTypeExpectation(string(raw))
			if err != nil || expected.matches([]byte(sample.raw)) != (kind == sample.kind) {
				t.Fatalf("document=%s type=%s error=%v", sample.raw, kind, err)
			}
		}
	}
}

func TestJSONTypeSelectorAndStrictDocument(t *testing.T) {
	for _, tc := range []struct {
		body, pointer, kind string
		want                bool
	}{
		{`{"items":[{"a/b":{"~name":null}}]}`, "/items/0/a~1b/~0name", "null", true},
		{`{"":[]}`, "/", "array", true},
		{`{"01":false}`, "/01", "boolean", true},
		{`[null]`, "/01", "null", false},
		{`[null]`, "/-", "null", false},
		{`[null]`, "/99999999999999999999", "null", false},
		{`[null]`, "/1", "null", false},
		{`{}`, "/missing", "null", false},
		{`{"x":null}`, "/x/child", "null", false},
		{`{"x":1,"\u0078":1}`, "/x", "number", false},
		{`{"x":"\ud800"}`, "/x", "string", false},
		{`{"x":1} {}`, "/x", "number", false},
		{"\"\xff\"", "", "string", false},
		{strings.Repeat("[", 130) + "0" + strings.Repeat("]", 130), "", "array", false},
		{strings.Repeat(" ", jsonBodyLimit+1), "", "null", false},
	} {
		raw, _ := json.Marshal(map[string]string{"pointer": tc.pointer, "type": tc.kind})
		expected, err := parseJSONTypeExpectation(string(raw))
		if err != nil || expected.matches([]byte(tc.body)) != tc.want {
			t.Fatalf("pointer=%q type=%s want=%v error=%v", tc.pointer, tc.kind, tc.want, err)
		}
	}
}

func TestJSONTypeConfigurationAndInputBoundary(t *testing.T) {
	for _, raw := range []string{
		"", "private-invalid", `{}`, `[]`, `null`, `{"pointer":"/x"}`,
		`{"pointer":1,"type":"number"}`, `{"pointer":"/x","type":null}`,
		`{"pointer":"/x","type":"integer"}`, `{"pointer":"/x","type":"Number"}`,
		`{"pointer":"/x","type":""}`, `{"pointer":"private-pointer","type":"number"}`,
		`{"pointer":"/~2","type":"number"}`, `{"pointer":"/x","type":"number","extra":true}`,
		`{"pointer":"/x","type":"number","type":"string"}`,
		`{"pointer":"/\ud800","type":"number"}`, string([]byte{0xff}),
		strings.Repeat(" ", jsonBodyLimit+1),
	} {
		if _, err := parseJSONTypeExpectation(raw); err == nil || strings.Contains(err.Error(), "private-") {
			t.Fatal("invalid type assertion accepted or echoed")
		}
	}
	base := `{"pointer":"/x","type":"number"}`
	exact := base + strings.Repeat(" ", jsonBodyLimit-len(base))
	if _, err := parseJSONTypeExpectation(exact); err != nil {
		t.Fatal("exact input boundary rejected")
	}
	if _, err := parseJSONTypeExpectation(exact + " "); err == nil {
		t.Fatal("oversized type assertion accepted")
	}
}

func TestJSONTypeConflictsAndCompatibility(t *testing.T) {
	for _, tc := range []struct {
		pointer, kind, value string
		conflict             bool
	}{
		{"/x", "null", `null`, false}, {"/x", "number", `1.0`, false},
		{"/x", "number", `1e99999`, false}, {"/x", "object", `{"a":1}`, false},
		{"/x", "array", `[]`, false}, {"/x", "boolean", `false`, false},
		{"/x", "string", `""`, false}, {"/x", "number", `"1"`, true},
		{"/x", "null", `false`, true}, {"/x", "string", `null`, true},
	} {
		raw, _ := json.Marshal(map[string]string{"pointer": tc.pointer, "type": tc.kind})
		typed, _ := parseJSONTypeExpectation(string(raw))
		value, err := parseJSONExpectation(`{"pointer":"/\u0078","value":` + tc.value + `}`)
		if err != nil {
			t.Fatal(err)
		}
		present, _ := parseJSONPresence(tc.pointer)
		for _, expectations := range []jsonExpectations{{typed, value, present}, {value, present, typed}, {typed, typed, value}} {
			if err := validateJSONExpectations(expectations); (err != nil) != tc.conflict {
				t.Fatalf("kind=%s conflict=%v error=%v", tc.kind, tc.conflict, err)
			}
		}
	}
	first, _ := parseJSONTypeExpectation(`{"pointer":"/a~1b","type":"number"}`)
	second, _ := parseJSONTypeExpectation(`{"pointer":"/a/b","type":"string"}`)
	if err := validateJSONExpectations(jsonExpectations{first, second}); err != nil {
		t.Fatal("different pointer token sequences conflicted")
	}
}

func TestJSONTypePreflightHasNoSideEffects(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer server.Close()
	directory := t.TempDir()
	snapshot := filepath.Join(directory, "checks.prom")
	valid := `{"pointer":"/private-field","type":"number"}`
	for _, extra := range [][]string{
		{"-expect-json-type", "private-invalid"},
		{"-expect-json-type", valid, "-method", "HEAD"},
		{"-expect-json-type", valid, "-expect-json-type", `{"pointer":"/private-field","type":"string"}`},
		{"-expect-json-type", valid, "-expect-json", `{"pointer":"/private-field","value":"private-value"}`},
	} {
		for _, validate := range []bool{false, true} {
			if err := os.WriteFile(snapshot, []byte("previous\n"), 0600); err != nil {
				t.Fatal(err)
			}
			args := append([]string{"-prometheus-file", snapshot}, extra...)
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
	if code := run([]string{"-validate-config", "-expect-json-type", valid, "-prometheus-file", snapshot, server.URL}, &out, &diag); code != 0 || diag.Len() != 0 {
		t.Fatalf("valid preflight code=%d diag=%s", code, &diag)
	}
	assertSnapshot(t, snapshot, "previous\n")
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 1 || hits.Load() != 0 {
		t.Fatal("type preflight had network or filesystem side effects")
	}
}

func TestJSONTypeWorkersAndPolicyPrecedence(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/down" {
			w.WriteHeader(503)
		}
		value := `123`
		if r.URL.Path != "/pass" {
			value = `"private-wrong-type"`
		}
		w.Write([]byte(`{"ready":true,"uptime":` + value + `}`))
	}))
	defer server.Close()
	args := []string{"-json", "-concurrency", "3", "-expect-json", `{"pointer":"/ready","value":true}`,
		"-expect-json-exists", "/uptime", "-expect-json-type", `{"pointer":"/uptime","type":"number"}`}
	for _, path := range []string{"/pass", "/wrong", "/down", "/pass"} {
		args = append(args, server.URL+path+"?private-query")
	}
	var out, diag bytes.Buffer
	if code := run(args, &out, &diag); code != 1 || diag.Len() != 0 || hits.Load() != 4 {
		t.Fatalf("code=%d hits=%d diag=%s", code, hits.Load(), &diag)
	}
	if strings.Contains(out.String(), "private-") {
		t.Fatal("type output leaked response or query")
	}
	decoder := json.NewDecoder(&out)
	for i, state := range []string{"UP", "MISMATCH", "DOWN", "UP"} {
		var result CheckResult
		if err := decoder.Decode(&result); err != nil || result.State != state || result.CheckIndex != i+1 || result.JSONMatches == nil || *result.JSONMatches != (state == "UP") {
			t.Fatalf("index=%d result=%+v error=%v", i, result, err)
		}
	}
}

func TestJSONTypeOnlyLimitsBodyRead(t *testing.T) {
	body := &countedJSONBody{remaining: 1024 * 1024}
	client := &http.Client{Transport: errorTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: body, Header: make(http.Header)}, nil
	})}
	expected, _ := parseJSONTypeExpectation(`{"pointer":"","type":"object"}`)
	result := check(context.Background(), client, "http://example.test", http.MethodGet, "", nil, jsonExpectations{expected})
	if body.read != jsonBodyLimit+1 || !body.closed || result.JSONMatches == nil || *result.JSONMatches || result.JSONBodyTooLarge == nil || !*result.JSONBodyTooLarge {
		t.Fatalf("read=%d closed=%v result=%+v", body.read, body.closed, result)
	}
}
