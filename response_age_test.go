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
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestResponseAgeGrammarSaturationAndAmbiguity(t *testing.T) {
	for want, values := range map[int64][]string{
		0:                {"0", "000", " \t0\t "},
		12:               {"12", "0012", "\t12 "},
		responseAgeLimit: {"2147483648", "2147483649", "9223372036854775807", strings.Repeat("9", 10000)},
	} {
		for _, value := range values {
			response := &http.Response{Header: http.Header{"Age": []string{value}}}
			got := responseAge(response)
			if got == nil || *got != want {
				t.Fatalf("Age=%q observed=%v want=%d", value, got, want)
			}
			response.Header.Set("Age", "999")
			if *got != want {
				t.Fatal("observation aliases mutable header")
			}
		}
	}
	for _, value := range []string{
		"", " \t", "-1", "+1", "1.0", "1e2", "12, 12", "\"12\"",
		"1 2", "12s", "private-value", "\u00a012", "１２", "12\n",
		strings.Repeat("9", 1000) + "x",
	} {
		if got := responseAge(&http.Response{Header: http.Header{"Age": []string{value}}}); got != nil {
			t.Fatalf("invalid Age accepted: %q", value)
		}
	}
	for _, response := range []*http.Response{
		nil, {}, {Header: http.Header{"Age": nil}},
		{Header: http.Header{"Age": []string{"12", "12"}}},
		{Header: http.Header{"Age": []string{"12"}, "age": []string{"24"}}},
	} {
		if responseAge(response) != nil {
			t.Fatal("missing or ambiguous Age invented an observation")
		}
	}
	if got := responseAge(&http.Response{Header: http.Header{"aGe": []string{"12"}}}); got == nil || *got != 12 {
		t.Fatal("field name was case-sensitive")
	}
}

func TestResponseAgeCLIOutputsStatusAndPrivacy(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/aged":
			w.Header().Set("Age", "120")
		case "/zero":
			w.Header().Set("Age", "0")
		case "/invalid":
			w.Header().Set("Age", "private-response-marker")
		case "/duplicate":
			w.Header().Add("Age", "12")
			w.Header().Add("Age", "12")
		case "/overflow":
			w.Header().Set("Age", "9223372036854775808")
		case "/fail":
			w.Header().Set("Age", "7")
			w.WriteHeader(503)
		}
		io.WriteString(w, "healthy")
	}))
	defer server.Close()
	paths := []string{"/aged", "/zero", "/invalid", "/duplicate", "/missing", "/overflow", "/fail"}
	counts := []*int64{retrySeconds(120), retrySeconds(0), nil, nil, nil, retrySeconds(responseAgeLimit), retrySeconds(7)}
	for _, method := range []string{"GET", "HEAD"} {
		for _, mode := range []string{"json", "text", "prometheus", "snapshot"} {
			t.Run(method+"/"+mode, func(t *testing.T) {
				args := []string{"-proxy-mode", "direct", "-method", method, "-concurrency", "4"}
				path := filepath.Join(t.TempDir(), "checks.prom")
				switch mode {
				case "json":
					args = append(args, "-json")
				case "prometheus":
					args = append(args, "-prometheus")
				case "snapshot":
					args = append(args, "-prometheus-file", path)
				}
				for _, p := range paths {
					args = append(args, server.URL+p+"?private-query#private-fragment")
				}
				before := calls.Load()
				var out, diag bytes.Buffer
				if code := run(args, &out, &diag); code != 1 {
					t.Fatalf("exit=%d diag=%s", code, &diag)
				}
				if calls.Load()-before != int32(len(paths)) {
					t.Fatal("age metadata changed the number of requests")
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
					t.Fatal("raw Age or private query leaked")
				}
				switch mode {
				case "json":
					decoder := json.NewDecoder(bytes.NewReader(data))
					for i, want := range counts {
						var got CheckResult
						if err := decoder.Decode(&got); err != nil {
							t.Fatal(err)
						}
						if got.CheckIndex != i+1 || (got.ResponseAgeSeconds == nil) != (want == nil) || (want != nil && *got.ResponseAgeSeconds != *want) {
							t.Fatalf("result %d=%+v", i+1, got)
						}
						state := "UP"
						if i == len(paths)-1 {
							state = "DOWN"
						}
						if got.State != state {
							t.Fatal("Age changed the status policy")
						}
					}
				case "text":
					lines := strings.Split(strings.TrimSpace(string(data)), "\n")
					for i, want := range counts {
						if want == nil {
							if strings.Contains(lines[i], " response_age=") {
								t.Fatal("unknown age became a text value")
							}
						} else if !strings.Contains(lines[i], " response_age="+strconv.FormatInt(*want, 10)+"s") {
							t.Fatalf("missing age on line %d: %s", i, lines[i])
						}
					}
				default:
					if strings.Count(string(data), "\nuptime_monitor_response_age_seconds{") != 4 {
						t.Fatalf("missing/duplicate age series: %s", data)
					}
					for i, want := range counts {
						if want == nil {
							continue
						}
						sample := "uptime_monitor_response_age_seconds{target=\"" + server.URL + paths[i] + "\",check_index=\"" + strconv.Itoa(i+1) + "\"} " + strconv.FormatInt(*want, 10)
						if !bytes.Contains(data, []byte(sample+"\n")) {
							t.Fatalf("missing %s", sample)
						}
					}
				}
			})
		}
	}
}

func TestResponseAgeFinalScopeBodyErrorAndCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			w.Header().Set("Age", "999")
			http.Redirect(w, r, "/final", 302)
		case "/missing-start":
			w.Header().Set("Age", "999")
			http.Redirect(w, r, "/missing", 302)
		case "/final":
			w.Header().Set("Age", "12")
			w.Header().Set("Content-Length", "100")
			io.WriteString(w, "short")
		default:
			w.WriteHeader(204)
		}
	}))
	defer server.Close()
	var out, diag bytes.Buffer
	code := run([]string{"-json", "-proxy-mode", "direct", "-max-redirects", "1", "-expect-body", "healthy", server.URL + "/start"}, &out, &diag)
	var got CheckResult
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if code != 1 || got.Error != "response body read failed" || got.ResponseAgeSeconds == nil || *got.ResponseAgeSeconds != 12 {
		t.Fatalf("final metadata lost after body failure: %+v", got)
	}
	out.Reset()
	diag.Reset()
	code = run([]string{"-json", "-proxy-mode", "direct", "-max-redirects", "1", server.URL + "/missing-start"}, &out, &diag)
	if code != 0 || strings.Contains(out.String(), "response_age_seconds") {
		t.Fatal("intermediate Age was reported as final metadata")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out.Reset()
	diag.Reset()
	code = runWithContext(ctx, []string{"-json", "-proxy-mode", "direct", server.URL}, strings.NewReader(""), &out, &diag)
	if code != 130 || strings.Contains(out.String(), "response_age_seconds") {
		t.Fatalf("cancellation invented metadata: exit=%d out=%s", code, &out)
	}
}

func TestResponseAgeHTTP2AndTrailerBoundary(t *testing.T) {
	certificate, bundle := testCertificate(t, false, false)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/trailer" {
			w.Header().Set("Trailer", "Age")
			io.WriteString(w, "healthy")
			w.Header().Set("Age", "99")
			return
		}
		w.Header().Set("Age", "42")
		io.WriteString(w, "healthy")
	}))
	server.EnableHTTP2 = true
	server.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}}
	server.StartTLS()
	defer server.Close()
	ca := writeCA(t, bundle)
	for _, path := range []string{"/header", "/trailer"} {
		var out, diag bytes.Buffer
		code := run([]string{"-json", "-proxy-mode", "direct", "-ca-file", ca, "-expect-http-version", "2.0", "-expect-body", "healthy", server.URL + path}, &out, &diag)
		var got CheckResult
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if code != 0 || got.HTTPVersion != "HTTP/2.0" || (got.ResponseAgeSeconds != nil) != (path == "/header") || (got.ResponseAgeSeconds != nil && *got.ResponseAgeSeconds != 42) {
			t.Fatalf("path=%s exit=%d result=%+v diag=%s", path, code, got, &diag)
		}
	}
}

func TestResponseAgeMetricUnknownAndInvalidNotZero(t *testing.T) {
	zero, negative, excessive := int64(0), int64(-1), responseAgeLimit+1
	var out bytes.Buffer
	if err := writePrometheus(&out, []CheckResult{{ResponseAgeSeconds: &zero}, {}, {ResponseAgeSeconds: &negative}, {ResponseAgeSeconds: &excessive}}, time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "\nuptime_monitor_response_age_seconds{") != 1 || !strings.Contains(out.String(), "uptime_monitor_response_age_seconds{target=\"\",check_index=\"1\"} 0\n") {
		t.Fatalf("age omission contract=%s", &out)
	}
}
