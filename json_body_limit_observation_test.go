package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestJSONBodyLimitObservationBoundariesAndGzip(t *testing.T) {
	const document = `{"status":"healthy","detail":"private-body-marker"}`
	for _, tc := range []struct {
		name, body string
		tooLarge   bool
		passes     bool
	}{
		{"exact limit", document + strings.Repeat(" ", jsonBodyLimit-len(document)), false, true},
		{"one byte over", document + strings.Repeat(" ", jsonBodyLimit+1-len(document)), true, false},
		{"malformed small", "private-malformed-json", false, false},
		{"wrong field", `{"status":"unhealthy"}`, false, false},
	} {
		for _, gzip := range []bool{false, true} {
			t.Run(tc.name+"/"+map[bool]string{false: "plain", true: "gzip"}[gzip], func(t *testing.T) {
				data := []byte(tc.body)
				if gzip {
					data = compressedBody(t, tc.body)
				}
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if gzip {
						w.Header().Set("Content-Encoding", "gzip")
					}
					w.Write(data)
				}))
				defer server.Close()
				var out, diag bytes.Buffer
				code := run([]string{"-json", "-proxy-mode", "direct", "-expect-json", `{"pointer":"/status","value":"healthy"}`, server.URL + "?private-query"}, &out, &diag)
				var result CheckResult
				if err := json.Unmarshal(out.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				wantExit := 1
				if tc.passes {
					wantExit = 0
				}
				if code != wantExit || result.JSONBodyTooLarge == nil || *result.JSONBodyTooLarge != tc.tooLarge || result.JSONMatches == nil || *result.JSONMatches != tc.passes {
					t.Fatalf("code=%d result=%+v diag=%s", code, result, &diag)
				}
				if !tc.passes && (result.State != "MISMATCH" || strings.Join(result.FailureReasons, ",") != "json") {
					t.Fatalf("JSON policy changed: %+v", result)
				}
				if strings.Contains(out.String()+diag.String(), "private-") {
					t.Fatal("response or query data leaked")
				}
			})
		}
	}
}

type jsonObservationBody struct {
	reader io.Reader
	bytes  int
	closed int
}

func (b *jsonObservationBody) Read(p []byte) (int, error) {
	n, err := b.reader.Read(p)
	b.bytes += n
	return n, err
}

func (b *jsonObservationBody) Close() error { b.closed++; return nil }

func TestJSONLimitObservationAddsNoBodyReads(t *testing.T) {
	assertion, err := parseJSONExpectation(`{"pointer":"/status","value":"healthy"}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"none", "substring", "json", "read error"} {
		reader := io.Reader(strings.NewReader(strings.Repeat(" ", jsonBodyLimit+4096)))
		if mode == "read error" {
			reader = io.MultiReader(strings.NewReader(`{"status":"healthy"}`), iotest.ErrReader(errors.New("private-read-error")))
		}
		body := &jsonObservationBody{reader: reader}
		client := &http.Client{Transport: firstByteRoundTripper(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: body, Request: r}, nil
		})}
		var expected jsonExpectations
		substring := ""
		wantBytes := 0
		if mode == "json" || mode == "read error" {
			expected = jsonExpectations{assertion}
			wantBytes = jsonBodyLimit + 1
		} else if mode == "substring" {
			substring = " "
			wantBytes = jsonBodyLimit
		}
		result := check(context.Background(), client, "http://service.test/", "GET", substring, nil, expected)
		if body.closed != 1 {
			t.Fatalf("mode=%s body was not closed", mode)
		}
		if mode == "read error" {
			if result.JSONBodyTooLarge != nil || result.JSONMatches != nil || result.Error != "response body read failed" {
				t.Fatalf("invented an observation after read error: %+v", result)
			}
			continue
		}
		if body.bytes != wantBytes {
			t.Fatalf("mode=%s read %d bytes want %d", mode, body.bytes, wantBytes)
		}
		if mode == "json" {
			if result.JSONBodyTooLarge == nil || !*result.JSONBodyTooLarge {
				t.Fatal("overflow observation missing")
			}
		} else if result.JSONBodyTooLarge != nil {
			t.Fatalf("mode=%s invented JSON observation", mode)
		}
	}
}

func TestJSONBodyLimitObservationAcrossOutputs(t *testing.T) {
	const document = `{"status":"healthy","detail":"private-body-marker"}`
	data := []byte(document + strings.Repeat(" ", jsonBodyLimit+1-len(document)))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(data) }))
	defer server.Close()
	for _, mode := range []string{"json", "text", "prometheus", "snapshot", "junit"} {
		args := []string{"-expect-json", `{"pointer":"/status","value":"healthy"}`, "-expect-body", "healthy"}
		path := filepath.Join(t.TempDir(), "checks.prom")
		if mode == "snapshot" {
			args = append(args, "-prometheus-file", path)
		} else if mode != "text" {
			args = append(args, "-"+mode)
		}
		var out, diag bytes.Buffer
		if code := run(append(args, server.URL+"?private-query"), &out, &diag); code != 1 {
			t.Fatalf("mode=%s code=%d diag=%s", mode, code, &diag)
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
			t.Fatal("private values leaked")
		}
		switch mode {
		case "json":
			var result CheckResult
			if err := json.Unmarshal(data, &result); err != nil || result.JSONBodyTooLarge == nil || !*result.JSONBodyTooLarge || result.BodyMatches == nil || !*result.BodyMatches {
				t.Fatalf("result=%+v err=%v", result, err)
			}
		case "text":
			if !bytes.Contains(data, []byte("json_body_too_large=true")) {
				t.Fatalf("missing text observation: %s", data)
			}
		case "junit":
			var report junitReport
			if err := xml.Unmarshal(data, &report); err != nil || report.Suite.Failures != 1 || len(report.Suite.Cases) != 1 || report.Suite.Cases[0].Failure == nil || !strings.Contains(report.Suite.Cases[0].Failure.Detail, "json_body_too_large=true") {
				t.Fatalf("invalid JUnit report: %s err=%v", data, err)
			}
		default:
			wanted := "uptime_monitor_json_body_too_large{target=\"" + server.URL + "\",check_index=\"1\"} 1"
			if !bytes.Contains(data, []byte(wanted)) {
				t.Fatalf("missing metric: %s", data)
			}
		}
	}
}

func TestJSONBodyLimitMetricDistinguishesUnknownFalseTrue(t *testing.T) {
	yes, no := true, false
	results := []CheckResult{
		{URL: "http://service.test", State: "UP"},
		{URL: "http://service.test", State: "UP", JSONBodyTooLarge: &no},
		{URL: "http://service.test", State: "MISMATCH", JSONBodyTooLarge: &yes},
	}
	var out bytes.Buffer
	if err := writePrometheus(&out, results, time.Now()); err != nil {
		t.Fatal(err)
	}
	var samples []string
	for _, line := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(line, "uptime_monitor_json_body_too_large{") {
			samples = append(samples, line)
		}
	}
	if len(samples) != 2 || !strings.HasSuffix(samples[0], `check_index="2"} 0`) || !strings.HasSuffix(samples[1], `check_index="3"} 1`) {
		t.Fatalf("wrong optional samples: %v", samples)
	}
}
