package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestJSONAssertions(t *testing.T) {
	for _, tc := range []struct {
		name, body, assertion string
		match                 bool
	}{
		{"formatting and extra fields", "{\n \"other\": 1, \"status\" : \"healthy\"\n}", `{"pointer":"/status","value":"healthy"}`, true},
		{"wrong string", `{"status":"unhealthy"}`, `{"pointer":"/status","value":"healthy"}`, false},
		{"typed bool", `{"ready":true}`, `{"pointer":"/ready","value":true}`, true},
		{"string is not bool", `{"ready":"true"}`, `{"pointer":"/ready","value":true}`, false},
		{"null exists", `{"optional":null}`, `{"pointer":"/optional","value":null}`, true},
		{"missing is not null", `{}`, `{"pointer":"/optional","value":null}`, false},
		{"nested array", `{"checks":[{"status":"healthy"}]}`, `{"pointer":"/checks/0/status","value":"healthy"}`, true},
		{"escaped keys", `{"a/b":{"m~n":"healthy"}}`, `{"pointer":"/a~1b/m~0n","value":"healthy"}`, true},
		{"escape order", `{"~1":"healthy"}`, `{"pointer":"/~01","value":"healthy"}`, true},
		{"empty key", `{"":true}`, `{"pointer":"/","value":true}`, true},
		{"root and reordered object", `{"b":2,"a":1}`, `{"pointer":"","value":{"a":1,"b":2}}`, true},
		{"empty array", `[]`, `{"pointer":"","value":[]}`, true},
		{"large integer exact", `{"id":9007199254740993}`, `{"pointer":"/id","value":9007199254740993}`, true},
		{"large integers remain distinct", `{"id":9007199254740992}`, `{"pointer":"/id","value":9007199254740993}`, false},
		{"numeric spelling exact", `{"id":1.0}`, `{"pointer":"/id","value":1}`, false},
		{"array index leading zero", `[true,true]`, `{"pointer":"/01","value":true}`, false},
		{"array index sign", `[true,true]`, `{"pointer":"/+1","value":true}`, false},
		{"array end token", `[true]`, `{"pointer":"/-","value":true}`, false},
		{"array index overflow", `[true]`, `{"pointer":"/9999999999999999999999","value":true}`, false},
		{"cannot descend into scalar", `{"status":"healthy"}`, `{"pointer":"/status/0","value":"h"}`, false},
		{"invalid document", `not-json`, `{"pointer":"","value":true}`, false},
		{"trailing document", `true false`, `{"pointer":"","value":true}`, false},
		{"duplicate keys", `{"status":"unhealthy","status":"healthy"}`, `{"pointer":"/status","value":"healthy"}`, false},
		{"escaped duplicate key", `{"status":"unhealthy","sta\u0074us":"healthy"}`, `{"pointer":"/status","value":"healthy"}`, false},
		{"invalid UTF8", string([]byte{'"', 0xff, '"'}), `{"pointer":"","value":"�"}`, false},
		{"nesting bounded", strings.Repeat("[", 130) + "true" + strings.Repeat("]", 130), `{"pointer":"","value":true}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expectation, err := parseJSONExpectation(tc.assertion)
			if err != nil {
				t.Fatal(err)
			}
			if got := expectation.matches([]byte(tc.body)); got != tc.match {
				t.Fatalf("matches=%v want=%v", got, tc.match)
			}
		})
	}
}

func TestJSONAssertionBodyBoundaries(t *testing.T) {
	prefix, suffix := `{"status":"healthy","pad":"`, `"}`
	exact := prefix + strings.Repeat("x", jsonBodyLimit-len(prefix)-len(suffix)) + suffix
	for _, tc := range []struct {
		name, body string
		match      bool
	}{
		{"exact limit", exact, true},
		{"over limit", exact + " ", false},
		{"incomplete prefix", exact[:len(exact)-1], false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(tc.body)) }))
			defer server.Close()
			var out, diagnostics bytes.Buffer
			code := run([]string{"-json", "-expect-json", `{"pointer":"/status","value":"healthy"}`, server.URL}, &out, &diagnostics)
			var result CheckResult
			if err := json.Unmarshal(out.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			wantState, wantCode := "MISMATCH", 1
			if tc.match {
				wantState, wantCode = "UP", 0
			}
			if code != wantCode || result.State != wantState || result.JSONMatches == nil || *result.JSONMatches != tc.match {
				t.Fatalf("exit=%d result=%+v", code, result)
			}
		})
	}
}

func TestJSONAssertionCLIAndPrivacy(t *testing.T) {
	for _, tc := range []struct {
		name, extra, state string
		status, code       int
	}{
		{"matches", "", "UP", 200, 0},
		{"wrong status", "", "DOWN", 503, 1},
		{"body assertion also required", "missing", "MISMATCH", 200, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				w.Write([]byte(`{"status" : "private-healthy-marker"}`))
			}))
			defer server.Close()
			args := []string{"-json", "-expect-json", `{"pointer":"/status","value":"private-healthy-marker"}`}
			if tc.extra != "" {
				args = append(args, "-expect-body", tc.extra)
			}
			var out, diagnostics bytes.Buffer
			code := run(append(args, server.URL), &out, &diagnostics)
			var result CheckResult
			if err := json.Unmarshal(out.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if code != tc.code || result.State != tc.state || result.JSONMatches == nil || !*result.JSONMatches {
				t.Fatalf("exit=%d result=%+v", code, result)
			}
			if strings.Contains(out.String()+diagnostics.String(), "private-healthy-marker") {
				t.Fatal("JSON values leaked")
			}
		})
	}
}

func TestInvalidJSONAssertionBeforeRequests(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1) }))
	defer server.Close()
	for _, assertion := range []string{
		"", `private-invalid-marker`, `{}`, `{"pointer":"/status"}`, `{"pointer":1,"value":true}`, `{"pointer":"status","value":true}`,
		`{"pointer":"/~2","value":true}`, `{"pointer":"/~","value":true}`, `{"pointer":"","value":true,"extra":"private-marker"}`,
		`{"pointer":"","value":true,"value":false}`, strings.Repeat("x", jsonBodyLimit+1),
	} {
		var out, diagnostics bytes.Buffer
		code := run([]string{"-expect-json", assertion, server.URL}, &out, &diagnostics)
		if code != 2 || out.Len() != 0 || diagnostics.Len() == 0 || strings.Contains(diagnostics.String(), "private-") {
			t.Fatalf("exit=%d diagnostics=%s", code, &diagnostics)
		}
	}
	var out, diagnostics bytes.Buffer
	if code := run([]string{"-method", "HEAD", "-expect-json", `{"pointer":"","value":true}`, server.URL}, &out, &diagnostics); code != 2 {
		t.Fatalf("HEAD exit=%d", code)
	}
	if requests.Load() != 0 {
		t.Fatal("invalid settings made requests")
	}
}

func TestJSONAssertionReadTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.Write([]byte(`{"status":`))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	var out, diagnostics bytes.Buffer
	code := run([]string{"-json", "-timeout", "200ms", "-expect-json", `{"pointer":"/status","value":"healthy"}`, server.URL}, &out, &diagnostics)
	var result CheckResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if code != 1 || result.State != "DOWN" || result.Status != 200 || result.ErrorKind != "timeout" || result.JSONMatches != nil {
		t.Fatalf("exit=%d result=%+v", code, result)
	}
}

func TestJSONMismatchPolicyAndSummary(t *testing.T) {
	mismatched := false
	result := checkPolicy{maxLatency: time.Millisecond}.apply(CheckResult{State: "UP", Status: 200, DurationMS: 2, JSONMatches: &mismatched}, time.Now())
	if result.State != "MISMATCH" {
		t.Fatalf("state=%s", result.State)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"status":"unhealthy"}`)) }))
	defer server.Close()
	var out, diagnostics bytes.Buffer
	code := run([]string{"-summary", "-expect-json", `{"pointer":"/status","value":"healthy"}`, server.URL}, &out, &diagnostics)
	if code != 1 || !strings.HasPrefix(out.String(), "MISMATCH ") || !strings.Contains(diagnostics.String(), "mismatch=1") {
		t.Fatalf("exit=%d out=%s diagnostics=%s", code, &out, &diagnostics)
	}
}

func FuzzJSONAssertions(f *testing.F) {
	for _, seed := range []struct{ assertion, body string }{
		{`{"pointer":"/status","value":"healthy"}`, `{"status":"healthy"}`},
		{`{"pointer":"/uptime","type":"number"}`, `{"uptime":1.25}`},
		{`{"pointer":"/x","type":"null"}`, `{"x":null}`},
		{`{"pointer":"/x","type":"string"}`, `{"x":42}`},
		{`{"pointer":"/~01","value":null}`, `{"~1":null}`},
		{`{"pointer":"/999999999999999999999","value":true}`, `[true]`},
		{`{"pointer":"/~2","value":true}`, `{}`},
		{`{"pointer":"","value":true}`, `{"x":true,"x":false}`},
	} {
		f.Add(seed.assertion, seed.body)
	}
	f.Fuzz(func(t *testing.T, assertion, body string) {
		if len(assertion) > jsonBodyLimit+1 || len(body) > jsonBodyLimit+1 {
			t.Skip()
		}
		expected, err := parseJSONExpectation(assertion)
		if err == nil {
			expected.matches([]byte(body))
		}
		typed, err := parseJSONTypeExpectation(assertion)
		if err == nil {
			typed.matches([]byte(body))
		}
	})
}

type countedJSONBody struct {
	remaining, read int
	closed          bool
}

func (body *countedJSONBody) Read(p []byte) (int, error) {
	if body.remaining == 0 {
		return 0, io.EOF
	}
	n := min(len(p), body.remaining)
	for i := 0; i < n; i++ {
		p[i] = ' '
	}
	body.remaining -= n
	body.read += n
	return n, nil
}
func (body *countedJSONBody) Close() error { body.closed = true; return nil }

func TestJSONAssertionLimitsBodyReadAndClosesIt(t *testing.T) {
	body := &countedJSONBody{remaining: 1024 * 1024}
	client := &http.Client{Transport: errorTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: body, Header: make(http.Header)}, nil
	})}
	expected, err := parseJSONExpectation(`{"pointer":"","value":true}`)
	if err != nil {
		t.Fatal(err)
	}
	result := check(context.Background(), client, "http://example.test", http.MethodGet, "", nil, jsonExpectations{expected, expected})
	if body.read != jsonBodyLimit+1 || !body.closed || result.JSONMatches == nil || *result.JSONMatches {
		t.Fatalf("read=%d closed=%v result=%+v", body.read, body.closed, result)
	}
}
