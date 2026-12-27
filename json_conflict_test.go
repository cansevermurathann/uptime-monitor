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

func TestJSONConflictIdentityAndStrictValues(t *testing.T) {
	for _, tc := range []struct {
		first, second string
		conflict      bool
	}{
		{`{"pointer":"/x","value":1}`, `{"pointer":"/x","value":2}`, true},
		{`{"pointer":"/x","value":null}`, `{"pointer":"/x","value":false}`, true},
		{`{"pointer":"/x","value":true}`, `{"pointer":"/x","value":"true"}`, true},
		{`{"pointer":"/x","value":1}`, `{"pointer":"/x","value":1.0}`, true},
		{`{"pointer":"/x","value":[1,2]}`, `{"pointer":"/x","value":[2,1]}`, true},
		{`{"pointer":"/x","value":{"a":1}}`, `{"pointer":"/x","value":{"a":2}}`, true},
		{`{"pointer":"/x","value":1}`, `{"pointer":"/\u0078","value":2}`, true},
		{`{"pointer":"","value":null}`, `{"pointer":"","value":true}`, true},
		{`{"pointer":"/","value":1}`, `{"pointer":"/","value":2}`, true},
		{`{"pointer":"/x","value":null}`, `{"pointer":"/x","value":null}`, false},
		{`{"pointer":"/x","value":{"a":1,"b":2}}`, `{"pointer":"/x","value":{"b":2,"a":1}}`, false},
		{`{"pointer":"/x","value":[1,2]}`, `{"pointer":"/x","value":[1,2]}`, false},
		{`{"pointer":"/a~1b","value":1}`, `{"pointer":"/a/b","value":2}`, false},
		{`{"pointer":"/a\u0000b","value":1}`, `{"pointer":"/a/b","value":2}`, false},
		{`{"pointer":"","value":1}`, `{"pointer":"/","value":2}`, false},
		{`{"pointer":"/","value":1}`, `{"pointer":"//","value":2}`, false},
		{`{"pointer":"/1:a","value":1}`, `{"pointer":"/1/a","value":2}`, false},
	} {
		first, err := parseJSONExpectation(tc.first)
		if err != nil {
			t.Fatal(err)
		}
		second, err := parseJSONExpectation(tc.second)
		if err != nil {
			t.Fatal(err)
		}
		// Check both orderings and a repeated first assertion.
		for _, values := range []jsonExpectations{{first, second}, {second, first}, {first, first, second}} {
			if err := validateJSONExpectations(values); (err != nil) != tc.conflict {
				t.Fatalf("conflict=%v err=%v", tc.conflict, err)
			}
		}
	}
	value, _ := parseJSONExpectation(`{"pointer":"/x","value":null}`)
	present, _ := parseJSONPresence("/x")
	if err := validateJSONExpectations(jsonExpectations{present, value, present, value}); err != nil {
		t.Fatal("presence conflicted with a required null value")
	}
	root, _ := parseJSONExpectation(`{"pointer":"","value":1}`)
	emptyTokens := &jsonExpectation{tokens: []string{}, value: json.Number("2")}
	if validateJSONExpectations(jsonExpectations{root, emptyTokens}) == nil {
		t.Fatal("nil and empty root token slices had different identities")
	}
}

func TestJSONConflictPreflightHasNoSideEffects(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer server.Close()
	directory := t.TempDir()
	snapshot := filepath.Join(directory, "checks.prom")
	for _, mode := range []string{"text", "json", "prometheus", "snapshot", "junit"} {
		for _, validate := range []bool{false, true} {
			if err := os.WriteFile(snapshot, []byte("previous\n"), 0600); err != nil {
				t.Fatal(err)
			}
			args := []string{"-summary", "-expect-json", `{"pointer":"/private-field","value":"private-first"}`,
				"-expect-json-exists", "/private-field", "-expect-json", `{"pointer":"/private-field","value":"private-second"}`}
			if mode == "snapshot" {
				args = append(args, "-prometheus-file", snapshot)
			} else if mode != "text" {
				args = append(args, "-"+mode)
			}
			if validate {
				args = append(args, "-validate-config")
			}
			var out, diag bytes.Buffer
			code := run(append(args, server.URL+"?private-query"), &out, &diag)
			if code != 2 || out.Len() != 0 || diag.String() != "expect-json has conflicting values for the same JSON Pointer\n" {
				t.Fatalf("mode=%s validate=%v code=%d out=%s diag=%s", mode, validate, code, &out, &diag)
			}
			if strings.Contains(diag.String(), "private-") {
				t.Fatal("selector or expected value leaked")
			}
			assertSnapshot(t, snapshot, "previous\n")
			entries, err := os.ReadDir(directory)
			if err != nil || len(entries) != 1 {
				t.Fatal("conflicting assertions created a staging file")
			}
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("conflicting assertions issued %d requests", hits.Load())
	}
}

func TestEquivalentJSONAssertionsRemainValid(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte(`{"x":{"a":1,"b":2}}`))
	}))
	defer server.Close()
	common := []string{"-json", "-expect-json", `{"pointer":"/x","value":{"a":1,"b":2}}`,
		"-expect-json", `{"pointer":"/\u0078","value":{"b":2,"a":1}}`, "-expect-json-exists", "/x"}
	for _, validate := range []bool{true, false} {
		args := append([]string(nil), common...)
		if validate {
			args = append(args, "-validate-config")
		}
		var out, diag bytes.Buffer
		if code := run(append(args, server.URL), &out, &diag); code != 0 || diag.Len() != 0 {
			t.Fatalf("validate=%v code=%d diag=%s", validate, code, &diag)
		}
		if validate {
			if hits.Load() != 0 {
				t.Fatal("validation contacted a service")
			}
		} else {
			var result CheckResult
			if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.JSONMatches == nil || !*result.JSONMatches {
				t.Fatalf("result=%+v err=%v", result, err)
			}
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("equivalent assertions made %d requests", hits.Load())
	}
}
