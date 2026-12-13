package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestFirstByteBeforeCompleteHeadersAndInformationalResponse(t *testing.T) {
	for _, informational := range []bool{false, true} {
		t.Run(fmt.Sprint(informational), func(t *testing.T) {
			seen := make(chan struct{})
			var once sync.Once
			var hookCalls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, rw, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.Close()
				if informational {
					fmt.Fprint(rw, "HTTP/1.1 103 Early Hints\r\n\r\n")
				} else {
					fmt.Fprint(rw, "HTTP/1.1 204 No Content\r\nX-Ready: ")
				}
				if err := rw.Flush(); err != nil {
					t.Error(err)
					return
				}
				// The client has seen a response byte but cannot complete final headers.
				// Coordinate with its composed trace hook rather than relying on sleeps.
				select {
				case <-seen:
				case <-time.After(3 * time.Second):
					t.Error("first-byte hook not called")
					return
				}
				if informational {
					fmt.Fprint(rw, "HTTP/1.1 204 No Content\r\n\r\n")
				} else {
					fmt.Fprint(rw, "yes\r\n\r\n")
				}
				if err := rw.Flush(); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			ctx := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{GotFirstResponseByte: func() { hookCalls.Add(1); once.Do(func() { close(seen) }) }})
			transport := http.DefaultTransport.(*http.Transport).Clone()
			transport.Proxy = nil
			defer transport.CloseIdleConnections()
			result := check(ctx, &http.Client{Transport: transport, Timeout: 5 * time.Second}, server.URL+"?secret=private-first-byte-marker#private-fragment", http.MethodGet, "", nil, nil)
			// Windows clock resolution can make causally ordered events equal.
			// The server/hook handshake above proves ordering without timing gaps.
			if result.Status != 204 || result.Error != "" || result.FirstByteMS == nil || *result.FirstByteMS < 0 || *result.FirstByteMS > result.DurationMS || hookCalls.Load() == 0 {
				t.Fatalf("result=%+v hooks=%d", result, hookCalls.Load())
			}
			data, _ := json.Marshal(result)
			if bytes.Contains(data, []byte("private-")) {
				t.Fatal("private URL data leaked")
			}
		})
	}
}

func TestFirstByteOnHTTP2AndRetainedAfterBodyFailure(t *testing.T) {
	for _, mode := range []string{"http2", "body-failure"} {
		t.Run(mode, func(t *testing.T) {
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if mode == "body-failure" {
					w.Header().Set("Content-Length", "100")
					io.WriteString(w, "short")
					return
				}
				w.WriteHeader(204)
			}))
			var client *http.Client
			if mode == "http2" {
				server.EnableHTTP2 = true
				server.StartTLS()
				client = server.Client()
			} else {
				server.Start()
				client = server.Client()
			}
			defer server.Close()
			defer client.CloseIdleConnections()
			expected := ""
			if mode == "body-failure" {
				expected = "healthy"
			}
			result := check(context.Background(), client, server.URL, http.MethodGet, expected, nil, nil)
			if result.FirstByteMS == nil || *result.FirstByteMS < 0 || *result.FirstByteMS > result.DurationMS {
				t.Fatalf("missing/invalid first byte: %+v", result)
			}
			if mode == "http2" && result.HTTPVersion != "HTTP/2.0" {
				t.Fatalf("did not negotiate HTTP/2: %+v", result)
			}
			if mode == "body-failure" && result.Error != "response body read failed" {
				t.Fatalf("missing read error: %+v", result)
			}
		})
	}
}

func TestFirstByteAbsentWithoutHookAndOnCancellation(t *testing.T) {
	client := &http.Client{Transport: firstByteRoundTripper(func(r *http.Request) (*http.Response, error) { return nil, errors.New("private-failure-marker") })}
	result := check(context.Background(), client, "http://service.test/?private-query-marker", http.MethodGet, "", nil, nil)
	if result.FirstByteMS != nil {
		t.Fatal("fabricated first byte")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, diag bytes.Buffer
	code := runWithContext(ctx, []string{"-json", "-proxy-mode", "direct", "http://127.0.0.1:1"}, strings.NewReader(""), &out, &diag)
	if code != 130 || strings.Contains(out.String(), "first_byte_ms") {
		t.Fatalf("code=%d output=%s diagnostics=%s", code, &out, &diag)
	}
}

type firstByteRoundTripper func(*http.Request) (*http.Response, error)

func (f firstByteRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFirstByteKeepsInitialRedirectAndRequestErrorObservation(t *testing.T) {
	for _, fail := range []bool{false, true} {
		var initial, final time.Duration
		origin := time.Now()
		client := &http.Client{CheckRedirect: redirectPolicy(1), Transport: firstByteRoundTripper(func(r *http.Request) (*http.Response, error) {
			httptrace.ContextClientTrace(r.Context()).GotFirstResponseByte()
			response := &http.Response{StatusCode: 204, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("")), Request: r}
			if r.URL.Path == "/start" {
				initial = time.Since(origin)
				response.StatusCode = 302
				response.Header.Set("Location", "/end")
			} else {
				final = time.Since(origin)
				if fail {
					return nil, errors.New("private-error-marker")
				}
			}
			return response, nil
		})}
		result := check(context.Background(), client, "http://service.test/start", http.MethodGet, "", nil, nil)
		// Each callback executes before its timestamp is captured above, so the
		// first observation must predate the completion of the first round trip.
		if result.FirstByteMS == nil || *result.FirstByteMS > float64(initial)/float64(time.Millisecond) || final < initial {
			t.Fatalf("result=%+v initial=%s final=%s", result, initial, final)
		}
		if fail && result.Error == "" {
			t.Fatal("missing later-hop error")
		}
	}
}

func TestFirstByteConcurrentSnapshotsAreCopiesAndBoundedByOutcome(t *testing.T) {
	observation := &firstByteObservation{}
	if observation.snapshot(time.Second) != nil {
		t.Fatal("fabricated observation")
	}
	observation.observe(-time.Second)
	if observation.snapshot(time.Second) != nil {
		t.Fatal("negative observation accepted")
	}
	observation.observe(3 * time.Millisecond)
	if observation.snapshot(time.Millisecond) != nil {
		t.Fatal("post-outcome event published")
	}
	old := observation.snapshot(time.Second)
	var group sync.WaitGroup
	for i := 0; i < 32; i++ {
		group.Add(1)
		go func(i int) {
			defer group.Done()
			for j := 0; j < 100; j++ {
				observation.observe(time.Duration(i) * time.Millisecond)
				_ = observation.snapshot(time.Second)
			}
		}(i)
	}
	group.Wait()
	if old == nil || *old != 3 || *observation.snapshot(time.Second) != 0 {
		t.Fatal("snapshot mutated or earliest event lost")
	}
}

func TestFirstByteTextJSONAndMetricSnapshot(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer server.Close()
	for _, mode := range []string{"text", "json", "prometheus", "snapshot"} {
		var out, diag bytes.Buffer
		args := []string{"-proxy-mode", "direct", "-concurrency", "2"}
		path := filepath.Join(t.TempDir(), "uptime.prom")
		switch mode {
		case "json":
			args = append(args, "-json")
		case "prometheus":
			args = append(args, "-prometheus")
		case "snapshot":
			args = append(args, "-prometheus-file", path)
		}
		code := run(append(args, server.URL+"?private-first-marker", server.URL+"?private-second-marker"), &out, &diag)
		if code != 0 {
			t.Fatalf("mode=%s code=%d diagnostics=%s", mode, code, &diag)
		}
		data := out.Bytes()
		if mode == "snapshot" {
			var err error
			data, err = os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
		}
		switch mode {
		case "text":
			if strings.Count(string(data), " first_byte=") != 2 {
				t.Fatalf("missing text observation: %s", data)
			}
		case "json":
			decoder := json.NewDecoder(bytes.NewReader(data))
			for i := 1; i <= 2; i++ {
				var got CheckResult
				if err := decoder.Decode(&got); err != nil {
					t.Fatal(err)
				}
				if got.FirstByteMS == nil || got.CheckIndex != i {
					t.Fatalf("invalid result: %+v", got)
				}
			}
		default:
			for _, index := range []string{"1", "2"} {
				if !strings.Contains(string(data), `uptime_monitor_first_response_byte_duration_seconds{target="`+server.URL+`",check_index="`+index+`"} `) {
					t.Fatalf("missing metric: %s", data)
				}
			}
		}
		if bytes.Contains(data, []byte("private-")) {
			t.Fatal("query leaked")
		}
	}
	var out bytes.Buffer
	if err := writePrometheus(&out, []CheckResult{{URL: "http://service.test", State: "DOWN"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "\nuptime_monitor_first_response_byte_duration_seconds{") {
		t.Fatal("fabricated missing metric")
	}
}
