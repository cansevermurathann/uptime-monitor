package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func indexTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	fastStarted := make(chan struct{})
	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("key") == "private-beta" {
			once.Do(func() { close(fastStarted) })
			w.WriteHeader(503)
			return
		}
		select {
		case <-fastStarted:
		case <-r.Context().Done():
			return
		}
		w.WriteHeader(204)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestCheckIndicesDisambiguateRedactedConcurrentTargets(t *testing.T) {
	for _, mode := range []string{"json", "text", "prometheus", "snapshot"} {
		t.Run(mode, func(t *testing.T) {
			server := indexTestServer(t)
			target := server.URL + "/health"
			args := []string{"-concurrency", "3"}
			snapshot := filepath.Join(t.TempDir(), "uptime.prom")
			switch mode {
			case "json":
				args = append(args, "-json")
			case "prometheus":
				args = append(args, "-prometheus")
			case "snapshot":
				args = append(args, "-prometheus-file", snapshot)
			}
			// First and third are exact duplicates; the second differs only by query.
			args = append(args, target+"?key=private-alpha", target+"?key=private-beta", target+"?key=private-alpha")
			var out, diag bytes.Buffer
			if code := run(args, &out, &diag); code != 1 {
				t.Fatalf("exit=%d stdout=%s stderr=%s", code, &out, &diag)
			}
			data := out.Bytes()
			if mode == "snapshot" {
				var err error
				data, err = os.ReadFile(snapshot)
				if err != nil {
					t.Fatal(err)
				}
			}
			if bytes.Contains(data, []byte("private-")) || bytes.Contains(data, []byte("?key=")) || strings.Contains(diag.String(), "private-") {
				t.Fatal("query leaked")
			}
			if mode == "json" {
				decoder := json.NewDecoder(bytes.NewReader(data))
				for i, status := range []int{204, 503, 204} {
					var got CheckResult
					if err := decoder.Decode(&got); err != nil {
						t.Fatal(err)
					}
					if got.CheckIndex != i+1 || got.URL != target || got.Status != status {
						t.Fatalf("index %d: %+v", i+1, got)
					}
				}
				if err := decoder.Decode(new(CheckResult)); err != io.EOF {
					t.Fatalf("extra result: %v", err)
				}
			} else if mode == "text" {
				lines := strings.Split(strings.TrimSpace(string(data)), "\n")
				if len(lines) != 3 {
					t.Fatalf("text=%s", data)
				}
				for i, line := range lines {
					if !strings.Contains(line, fmt.Sprintf(" check_index=%d", i+1)) || !strings.Contains(line, fmt.Sprintf("url=%q", target)) {
						t.Fatalf("line %d: %s", i+1, line)
					}
				}
			} else {
				for i, status := range []int{204, 503, 204} {
					want := fmt.Sprintf("uptime_monitor_http_status_code{target=%q,check_index=%q} %d", target, fmt.Sprint(i+1), status)
					if !bytes.Contains(data, []byte(want)) {
						t.Fatalf("missing %s in %s", want, data)
					}
				}
			}
		})
	}
}

func TestCheckIndicesCountMergedTargetsNotFileLines(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer server.Close()
	content := "\uFEFF# comment\n\n" + server.URL + "/file-first?key=private-alpha\n# another comment\n" + server.URL + "/file-second\n"
	for _, source := range []string{"-", "file"} {
		path := source
		if source == "file" {
			path = filepath.Join(t.TempDir(), "targets.txt")
			if err := os.WriteFile(path, []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
		}
		var out, diag bytes.Buffer
		code := runWithInput([]string{"-json", "-file", path, "-concurrency", "2", server.URL + "/argument"}, strings.NewReader(content), &out, &diag)
		if code != 0 {
			t.Fatalf("exit=%d stderr=%s", code, &diag)
		}
		decoder := json.NewDecoder(&out)
		for i, path := range []string{"/file-first", "/file-second", "/argument"} {
			var got CheckResult
			if err := decoder.Decode(&got); err != nil {
				t.Fatal(err)
			}
			if got.CheckIndex != i+1 || got.URL != server.URL+path {
				t.Fatalf("source=%s result=%+v", source, got)
			}
		}
	}
}

func TestCanceledChecksStillHaveInputIndices(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); w.WriteHeader(204) }))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, diag bytes.Buffer
	code := runWithContext(ctx, []string{"-json", "-concurrency", "2", server.URL, server.URL, server.URL}, strings.NewReader(""), &out, &diag)
	if code != 130 || requests.Load() != 0 {
		t.Fatalf("exit=%d requests=%d stderr=%s", code, requests.Load(), &diag)
	}
	decoder := json.NewDecoder(&out)
	for i := 1; i <= 3; i++ {
		var got CheckResult
		if err := decoder.Decode(&got); err != nil {
			t.Fatal(err)
		}
		if got.CheckIndex != i || got.State != "DOWN" || got.ErrorKind != "canceled" {
			t.Fatalf("canceled check %d: %+v", i, got)
		}
	}
}
