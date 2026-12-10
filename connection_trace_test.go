package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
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

func TestConnectionReuseObservedOnHTTP1AndHTTP2(t *testing.T) {
	for _, mode := range []string{"http1", "http2", "close"} {
		t.Run(mode, func(t *testing.T) {
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if mode == "close" {
					w.Header().Set("Connection", "close")
				}
				w.WriteHeader(204)
			})
			server := httptest.NewUnstartedServer(handler)
			args := []string{"-json"}
			if mode == "http2" {
				cert, bundle := testCertificate(t, false, false)
				server.EnableHTTP2 = true
				server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
				server.StartTLS()
				args = append(args, "-ca-file", writeCA(t, bundle))
			} else {
				server.Start()
			}
			defer server.Close()
			args = append(args, server.URL, server.URL)
			var out, diag bytes.Buffer
			if code := run(args, &out, &diag); code != 0 {
				t.Fatalf("exit=%d stderr=%s", code, &diag)
			}
			decoder := json.NewDecoder(&out)
			for i := 0; i < 2; i++ {
				var got CheckResult
				if err := decoder.Decode(&got); err != nil {
					t.Fatal(err)
				}
				expected := i == 1 && mode != "close"
				if got.ConnectionReused == nil || *got.ConnectionReused != expected {
					t.Fatalf("check %d: reused=%v want=%v result=%+v", i, got.ConnectionReused, expected, got)
				}
				if mode == "http2" && got.HTTPVersion != "HTTP/2.0" {
					t.Fatalf("did not negotiate HTTP/2: %+v", got)
				}
			}
		})
	}
}

func TestConnectionReuseReflectsLastRedirectConnection(t *testing.T) {
	for _, closeRedirect := range []bool{false, true} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/start" {
				if closeRedirect {
					w.Header().Set("Connection", "close")
				}
				w.Header().Set("Location", "/end")
				w.Header().Set("Content-Length", "0")
				w.WriteHeader(302)
				return
			}
			w.WriteHeader(204)
		}))
		var out, diag bytes.Buffer
		code := run([]string{"-json", "-max-redirects", "1", server.URL + "/start"}, &out, &diag)
		server.Close()
		var got CheckResult
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if code != 0 || got.ConnectionReused == nil || *got.ConnectionReused == closeRedirect {
			t.Fatalf("close=%v exit=%d result=%+v stderr=%s", closeRedirect, code, got, &diag)
		}
	}
}

func TestConnectionObservationAbsentBeforeAcquisition(t *testing.T) {
	server, _ := tlsInfoServer(t, tls.VersionTLS13)
	var out, diag bytes.Buffer
	if code := run([]string{"-json", server.URL}, &out, &diag); code != 1 || strings.Contains(out.String(), "connection_reused") {
		t.Fatalf("unverified TLS: exit=%d output=%s", code, &out)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out.Reset()
	diag.Reset()
	if code := runWithContext(ctx, []string{"-json", "http://127.0.0.1:1"}, strings.NewReader(""), &out, &diag); code != 130 || strings.Contains(out.String(), "connection_reused") {
		t.Fatalf("cancellation: exit=%d output=%s", code, &out)
	}
}

func TestConnectionObservationRetainedAfterBodyFailureAndComposesHooks(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.Write([]byte("short"))
	}))
	defer server.Close()
	transport := http.DefaultTransport.(*http.Transport).Clone()
	defer transport.CloseIdleConnections()
	var calls atomic.Int32
	ctx := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { calls.Add(1) }})
	result := check(ctx, &http.Client{Transport: transport}, server.URL+"?token=private-marker", http.MethodGet, "healthy", nil, nil)
	if result.State != "DOWN" || result.Status != 200 || result.ConnectionReused == nil || *result.ConnectionReused || calls.Load() != 1 {
		t.Fatalf("result=%+v hooks=%d", result, calls.Load())
	}
	encoded, _ := json.Marshal(result)
	if bytes.Contains(encoded, []byte("private-marker")) {
		t.Fatal("query leaked")
	}
}

func TestConnectionObservationSnapshotsAndConcurrentHooks(t *testing.T) {
	observation := &connectionObservation{}
	if observation.snapshot() != nil {
		t.Fatal("fabricated observation")
	}
	observation.gotConn(httptrace.GotConnInfo{Reused: false})
	first := observation.snapshot()
	observation.gotConn(httptrace.GotConnInfo{Reused: true})
	if first == nil || *first || !*observation.snapshot() {
		t.Fatal("snapshot changed with later hook")
	}
	var group sync.WaitGroup
	for i := 0; i < 32; i++ {
		group.Add(1)
		go func(i int) {
			defer group.Done()
			for j := 0; j < 100; j++ {
				observation.gotConn(httptrace.GotConnInfo{Reused: i%2 == 0})
				_ = observation.snapshot()
			}
		}(i)
	}
	group.Wait()
}

func TestConnectionReuseTextAndPrometheusSnapshots(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer server.Close()
	for _, mode := range []string{"text", "prometheus", "snapshot"} {
		var out, diag bytes.Buffer
		args := []string{}
		path := filepath.Join(t.TempDir(), "uptime.prom")
		if mode == "prometheus" {
			args = append(args, "-prometheus")
		} else if mode == "snapshot" {
			args = append(args, "-prometheus-file", path)
		}
		if code := run(append(args, server.URL, server.URL), &out, &diag); code != 0 {
			t.Fatalf("exit=%d stderr=%s", code, &diag)
		}
		data := out.Bytes()
		if mode == "snapshot" {
			var err error
			data, err = os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
		}
		if mode == "text" {
			if !bytes.Contains(data, []byte("connection_reused=false")) || !bytes.Contains(data, []byte("connection_reused=true")) {
				t.Fatalf("text=%s", data)
			}
		} else {
			for i, value := range []string{"0", "1"} {
				index := "1"
				if i == 1 {
					index = "2"
				}
				want := `uptime_monitor_connection_reused{target="` + server.URL + `",check_index="` + index + `"} ` + value
				if !bytes.Contains(data, []byte(want)) {
					t.Fatalf("missing %s in %s", want, data)
				}
			}
		}
	}
	var out bytes.Buffer
	if err := writePrometheus(&out, []CheckResult{{URL: "https://example.test", State: "DOWN"}}, time.Unix(1800000000, 0)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "\nuptime_monitor_connection_reused{") {
		t.Fatalf("fabricated sample: %s", &out)
	}
}
