package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestObservedRedirectCountBoundsAndIncompleteChains(t *testing.T) {
	chain := func(hops int) *http.Response {
		request := &http.Request{}
		for i := 0; i < hops; i++ {
			request = &http.Request{Response: &http.Response{StatusCode: 302, Request: request}}
		}
		return &http.Response{Request: request}
	}
	for _, hops := range []int{0, 1, maxRedirectsLimit} {
		response := chain(hops)
		first, second := observedRedirectCount(response), observedRedirectCount(response)
		if first == nil || second == nil || *first != hops || *second != hops {
			t.Fatalf("hops=%d first=%v second=%v", hops, first, second)
		}
		*first = -1
		if *second != hops {
			t.Fatal("independent observations alias")
		}
	}
	cycle := &http.Request{}
	cycle.Response = &http.Response{StatusCode: 302, Request: cycle}
	for _, response := range []*http.Response{
		nil, {}, chain(maxRedirectsLimit + 1),
		{Request: &http.Request{Response: &http.Response{StatusCode: 302}}},
		{Request: &http.Request{Response: &http.Response{StatusCode: 200, Request: &http.Request{}}}},
		{Request: cycle},
	} {
		if got := observedRedirectCount(response); got != nil {
			t.Fatalf("fabricated observation for incomplete/invalid chain: %d", *got)
		}
	}
	for _, status := range []int{301, 302, 303, 307, 308} {
		response := chain(1)
		response.Request.Response.StatusCode = status
		if count := observedRedirectCount(response); count == nil || *count != 1 {
			t.Fatalf("redirect status=%d count=%v", status, count)
		}
	}
}

func TestRedirectCountFinalResponsesMethodsAndBudgets(t *testing.T) {
	for _, method := range []string{"GET", "HEAD"} {
		for _, limit := range []int{0, 1, 2, 10} {
			t.Run(fmt.Sprintf("%s/limit%d", method, limit), func(t *testing.T) {
				var calls atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					if r.Method != method {
						t.Errorf("method=%s want=%s", r.Method, method)
					}
					switch r.URL.Path {
					case "/start":
						http.Redirect(w, r, "/middle?private-middle", 301)
					case "/middle":
						http.Redirect(w, r, "/end?private-end", 308)
					default:
						w.WriteHeader(204)
					}
				}))
				defer server.Close()
				var out, diag bytes.Buffer
				code := run([]string{"-json", "-proxy-mode", "direct", "-method", method, "-max-redirects", fmt.Sprint(limit), server.URL + "/start?private-query#private-fragment"}, &out, &diag)
				var result CheckResult
				if err := json.Unmarshal(out.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				want := min(limit, 2)
				wantCode := 1
				if want == 2 {
					wantCode = 0
				}
				if code != wantCode || result.RedirectCount == nil || *result.RedirectCount != want || calls.Load() != int32(want+1) || result.URL != server.URL+"/start" {
					t.Fatalf("exit=%d count=%v calls=%d result=%+v diag=%s", code, result.RedirectCount, calls.Load(), result, &diag)
				}
				if strings.Contains(out.String()+diag.String(), "private-") {
					t.Fatal("intermediate destination or original query leaked")
				}
			})
		}
	}
}

func TestRedirectCountConcurrentOutputsAndSnapshots(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, "/middle?private-location", 302)
		case "/middle":
			http.Redirect(w, r, "/end", 303)
		default:
			w.WriteHeader(204)
		}
	}))
	defer server.Close()
	for _, mode := range []string{"json", "text", "prometheus", "snapshot"} {
		t.Run(mode, func(t *testing.T) {
			args := []string{"-proxy-mode", "direct", "-max-redirects", "2", "-concurrency", "4"}
			path := filepath.Join(t.TempDir(), "checks.prom")
			switch mode {
			case "json":
				args = append(args, "-json")
			case "prometheus":
				args = append(args, "-prometheus")
			case "snapshot":
				args = append(args, "-prometheus-file", path)
			}
			counts := []int{2, 0, 1, 2, 0, 1}
			for _, target := range []string{"/start", "/end", "/middle", "/start", "/end", "/middle"} {
				args = append(args, server.URL+target+"?private-original")
			}
			var out, diag bytes.Buffer
			if code := run(args, &out, &diag); code != 0 {
				t.Fatalf("exit=%d diag=%s", code, &diag)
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
				t.Fatal("redirect metadata leaked a private value")
			}
			switch mode {
			case "json":
				decoder := json.NewDecoder(bytes.NewReader(data))
				for i, want := range counts {
					var result CheckResult
					if err := decoder.Decode(&result); err != nil {
						t.Fatal(err)
					}
					if result.RedirectCount == nil || *result.RedirectCount != want || result.CheckIndex != i+1 {
						t.Fatalf("target %d result=%+v", i+1, result)
					}
				}
			case "text":
				lines := strings.Split(strings.TrimSpace(string(data)), "\n")
				for i, want := range counts {
					if !strings.Contains(lines[i], fmt.Sprintf(" redirect_count=%d", want)) {
						t.Fatalf("line %d=%s", i, lines[i])
					}
				}
			default:
				if strings.Count(string(data), "\nuptime_monitor_redirects_followed{") != len(counts) {
					t.Fatalf("missing/duplicate redirect series: %s", data)
				}
				for i, want := range counts {
					sample := fmt.Sprintf("check_index=\"%d\"} %d\n", i+1, want)
					found := false
					for _, line := range strings.SplitAfter(string(data), "\n") {
						if strings.HasPrefix(line, "uptime_monitor_redirects_followed{") && strings.HasSuffix(line, sample) {
							found = true
						}
					}
					if !found {
						t.Fatalf("missing indexed redirect sample %s", sample)
					}
				}
			}
		})
	}
}

func TestRedirectCountExcludesBlockedCrossOriginHop(t *testing.T) {
	var destinationCalls atomic.Int32
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { destinationCalls.Add(1) }))
	defer destination.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/middle", 302)
			return
		}
		http.Redirect(w, r, destination.URL+"/private-destination", 302)
	}))
	defer server.Close()
	var out, diag bytes.Buffer
	code := run([]string{"-json", "-proxy-mode", "direct", "-max-redirects", "10", "-expect-status", "302", server.URL + "/start"}, &out, &diag)
	var result CheckResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if code != 0 || result.RedirectCount == nil || *result.RedirectCount != 1 || destinationCalls.Load() != 0 || strings.Contains(out.String()+diag.String(), "private-") {
		t.Fatalf("exit=%d result=%+v destinationCalls=%d", code, result, destinationCalls.Load())
	}
}

func TestRedirectCountOmissionOnRequestFailureAndRetentionOnBodyFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, "/blocked", 302)
		case "/body-start":
			http.Redirect(w, r, "/body", 302)
		case "/body":
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			<-r.Context().Done()
		}
	}))
	defer server.Close()
	for _, path := range []string{"/start", "/body-start"} {
		var out, diag bytes.Buffer
		args := []string{"-json", "-proxy-mode", "direct", "-max-redirects", "1", "-timeout", "500ms"}
		if path == "/body-start" {
			args = append(args, "-expect-body", "healthy")
		}
		args = append(args, server.URL+path)
		code := run(args, &out, &diag)
		var result CheckResult
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if code != 1 || result.ErrorKind != "timeout" {
			t.Fatalf("exit=%d result=%+v", code, result)
		}
		if path == "/start" && (result.RedirectCount != nil || strings.Contains(out.String(), "redirect_count")) {
			t.Fatal("request failure invented a complete chain count")
		}
		if path == "/body-start" && (result.RedirectCount == nil || *result.RedirectCount != 1) {
			t.Fatal("body failure erased an observed response chain")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, diag bytes.Buffer
	code := runWithContext(ctx, []string{"-json", "-proxy-mode", "direct", server.URL}, strings.NewReader(""), &out, &diag)
	if code != 130 || strings.Contains(out.String(), "redirect_count") {
		t.Fatalf("canceled exit=%d out=%s", code, &out)
	}
}

func TestRedirectCountHTTP2AndAbsentMetric(t *testing.T) {
	certificate, bundle := testCertificate(t, false, false)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/end", 307)
			return
		}
		w.WriteHeader(204)
	}))
	server.EnableHTTP2 = true
	server.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}}
	server.StartTLS()
	defer server.Close()
	var out, diag bytes.Buffer
	code := run([]string{"-json", "-proxy-mode", "direct", "-ca-file", writeCA(t, bundle), "-expect-http-version", "2.0", "-max-redirects", "1", server.URL + "/start"}, &out, &diag)
	var result CheckResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if code != 0 || result.HTTPVersion != "HTTP/2.0" || result.RedirectCount == nil || *result.RedirectCount != 1 {
		t.Fatalf("exit=%d result=%+v diag=%s", code, result, &diag)
	}
	zero, bad := 0, -1
	out.Reset()
	if err := writePrometheus(&out, []CheckResult{{RedirectCount: &zero}, {}, {RedirectCount: &bad}}, time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "\nuptime_monitor_redirects_followed{") != 1 || !strings.Contains(out.String(), "uptime_monitor_redirects_followed{target=\"\",check_index=\"1\"} 0\n") {
		t.Fatalf("zero/nil/invalid metric contract=%s", &out)
	}
}
