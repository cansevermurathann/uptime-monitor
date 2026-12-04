package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func assertSnapshot(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != want {
		t.Fatalf("snapshot=%q error=%v want=%q", data, err, want)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".uptime-monitor-") {
			t.Fatalf("staging file leaked: %s", entry.Name())
		}
	}
}

func TestPrometheusFilePublishesPassingAndFailingChecks(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/down" {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "uptime.prom")
	for _, tc := range []struct {
		path    string
		code    int
		status  string
		success string
	}{{"/up", 0, "204", "1"}, {"/down", 1, "503", "0"}, {"/up", 0, "204", "1"}} {
		var out, diag bytes.Buffer
		code := run([]string{"-prometheus-file", path, "-summary", server.URL + tc.path + "?token=private-marker"}, &out, &diag)
		if code != tc.code || out.Len() != 0 || !strings.HasPrefix(diag.String(), "SUMMARY ") {
			t.Fatalf("code=%d out=%s diag=%s", code, &out, &diag)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		if !strings.Contains(text, `uptime_monitor_http_status_code{target="`+server.URL+tc.path+`",check_index="1"} `+tc.status+"\n") ||
			!strings.Contains(text, `uptime_monitor_target_success{target="`+server.URL+tc.path+`",check_index="1"} `+tc.success+"\n") ||
			!strings.Contains(text, "uptime_monitor_batch_completed_timestamp_seconds ") || strings.Contains(text, "private-marker") {
			t.Fatalf("unexpected metrics: %s", text)
		}
		assertSnapshot(t, path, text)
		if runtime.GOOS != "windows" {
			info, _ := os.Stat(path)
			if info.Mode().Perm() != 0644 {
				t.Fatalf("mode=%v", info.Mode())
			}
		}
	}
}

func TestPrometheusFileInvalidConfigurationPreservesSnapshot(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "uptime.prom")
	if err := os.WriteFile(path, []byte("previous\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"-prometheus-file", path, "-json", server.URL},
		{"-prometheus-file", path, "-prometheus", server.URL},
		{"-prometheus-file", path, "invalid-url"},
		{"-prometheus-file", filepath.Join(filepath.Dir(path), "missing", "uptime.prom"), server.URL},
		{"-prometheus-file", filepath.Join(filepath.Dir(path), "uptime.txt"), server.URL},
		{"-prometheus-file", path, "-concurrency", "0", server.URL},
	} {
		var out, diag bytes.Buffer
		if code := run(args, &out, &diag); code != 2 || out.Len() != 0 {
			t.Fatalf("code=%d out=%s diag=%s", code, &out, &diag)
		}
		assertSnapshot(t, path, "previous\n")
	}
	if hits.Load() != 0 {
		t.Fatalf("invalid configuration sent %d requests", hits.Load())
	}
}

func TestPrometheusFileCancellationAndDeadlinePreserveSnapshot(t *testing.T) {
	for _, deadline := range []bool{false, true} {
		t.Run(map[bool]string{false: "cancel", true: "deadline"}[deadline], func(t *testing.T) {
			started := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(started); <-r.Context().Done() }))
			defer server.Close()
			path := filepath.Join(t.TempDir(), "uptime.prom")
			if err := os.WriteFile(path, []byte("previous\n"), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			args := []string{"-prometheus-file", path, "-timeout", "5s", "-summary"}
			want := 130
			if deadline {
				args = append(args, "-deadline", "100ms")
				want = 1
			}
			args = append(args, server.URL)
			var out, diag bytes.Buffer
			done := make(chan int, 1)
			go func() { done <- runWithContext(ctx, args, strings.NewReader(""), &out, &diag) }()
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("request not started")
			}
			if !deadline {
				cancel()
			}
			select {
			case code := <-done:
				if code != want || out.Len() != 0 {
					t.Fatalf("code=%d want=%d out=%s diag=%s", code, want, &out, &diag)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("batch did not stop")
			}
			assertSnapshot(t, path, "previous\n")
		})
	}
}

func TestMetricSnapshotStagingFailuresPreserveOldFile(t *testing.T) {
	for _, failure := range []string{"write", "sync", "rename", "canceled-before", "canceled-during"} {
		t.Run(failure, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "uptime.prom")
			if err := os.WriteFile(path, []byte("previous\n"), 0600); err != nil {
				t.Fatal(err)
			}
			staged, err := newMetricSnapshot(path)
			if err != nil {
				t.Fatal(err)
			}
			defer staged.cleanup()
			if filepath.Ext(staged.file.Name()) == ".prom" {
				t.Fatal("collector can see staging file")
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if failure == "canceled-before" {
				cancel()
			}
			if failure == "sync" {
				staged.file.Close()
			}
			if failure == "rename" {
				// Keep the old snapshot elsewhere and make the destination unreplaceable.
				if err := os.Rename(path, filepath.Join(dir, "old")); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			}
			err = staged.publish(ctx, func(w io.Writer) error {
				if failure == "sync" {
					return nil
				}
				if _, err := io.WriteString(w, "partial-or-new\n"); err != nil {
					return err
				}
				if failure == "write" {
					return errors.New("injected writer failure")
				}
				if failure == "canceled-during" {
					cancel()
				}
				return nil
			})
			if err == nil {
				t.Fatal("expected staging failure")
			}
			staged.cleanup()
			if failure == "rename" {
				info, err := os.Stat(path)
				if err != nil || !info.IsDir() {
					t.Fatal("rename failure removed destination")
				}
				assertSnapshot(t, filepath.Join(dir, "old"), "previous\n")
			} else {
				assertSnapshot(t, path, "previous\n")
			}
		})
	}
}

func TestPrometheusFileSummaryFailureDoesNotPublish(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "uptime.prom")
	if err := os.WriteFile(path, []byte("previous\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := run([]string{"-prometheus-file", path, "-summary", server.URL}, &out, failingMetricWriter{}); code != 2 {
		t.Fatalf("code=%d", code)
	}
	assertSnapshot(t, path, "previous\n")
}

type failingMetricWriter struct{}

func (failingMetricWriter) Write([]byte) (int, error) { return 0, errors.New("injected write failure") }

func TestMetricSnapshotRejectsNonRegularDestinations(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "directory.prom")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := newMetricSnapshot(path); err == nil {
		t.Fatal("accepted directory")
	}
	if runtime.GOOS == "windows" {
		return
	} // Symlinks may require elevated privileges.
	target := filepath.Join(dir, "real.prom")
	if err := os.WriteFile(target, []byte("previous\n"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.prom")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := newMetricSnapshot(link); err == nil {
		t.Fatal("accepted symlink")
	}
	assertSnapshot(t, target, "previous\n")
}
