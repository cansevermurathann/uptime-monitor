//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// This helper runs only in an isolated child process. Native signals never
// target the go test runner or any unrelated process.
func TestShutdownSignalChild(t *testing.T) {
	if os.Getenv("UPTIME_MONITOR_SIGNAL_TEST_CHILD") != "1" {
		return
	}
	target := os.Getenv("UPTIME_MONITOR_SIGNAL_TEST_URL")
	os.Exit(run([]string{"-json", "-summary", "-concurrency", "2", "-timeout", "30s", target + "/first", target + "/second"}, os.Stdout, os.Stderr))
}

func TestNativeShutdownSignalsCancelRequestsAndReportResults(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			started := make(chan struct{}, 2)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				started <- struct{}{}
				<-r.Context().Done()
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			command := exec.CommandContext(ctx, executable, "-test.run=^TestShutdownSignalChild$")
			command.Env = append(os.Environ(), "UPTIME_MONITOR_SIGNAL_TEST_CHILD=1", "UPTIME_MONITOR_SIGNAL_TEST_URL="+server.URL)
			var out, diagnostics bytes.Buffer
			command.Stdout = &out
			command.Stderr = &diagnostics
			if err := command.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- command.Wait() }()
			defer command.Process.Kill() // Cleanup also covers test failures before signaling.
			// Request arrival is the readiness barrier: signal handling is installed
			// before workers start. No sleeps or assumptions about process startup.
			for i := 0; i < 2; i++ {
				select {
				case <-started:
				case err := <-done:
					t.Fatalf("child exited before requests started: %v; stderr=%s", err, &diagnostics)
				case <-ctx.Done():
					t.Fatal("child did not start both requests")
				}
			}
			if err := command.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			var exitErr error
			select {
			case exitErr = <-done:
			case <-ctx.Done():
				t.Fatal("child did not exit after shutdown signal")
			}
			var status *exec.ExitError
			if !errors.As(exitErr, &status) || status.ExitCode() != 130 {
				t.Fatalf("exit=%v stdout=%s stderr=%s", exitErr, &out, &diagnostics)
			}
			decoder := json.NewDecoder(&out)
			for _, path := range []string{"/first", "/second"} {
				var result CheckResult
				if err := decoder.Decode(&result); err != nil {
					t.Fatal(err)
				}
				if result.URL != server.URL+path || result.State != "DOWN" || result.ErrorKind != "canceled" {
					t.Fatalf("result=%+v", result)
				}
			}
			var extra CheckResult
			if err := decoder.Decode(&extra); err != io.EOF {
				t.Fatalf("unexpected output: %v", err)
			}
			if !strings.Contains(diagnostics.String(), "SUMMARY total=2 up=0 down=2") || !strings.Contains(diagnostics.String(), "canceled=2") {
				t.Fatalf("summary=%s", &diagnostics)
			}
		})
	}
}
