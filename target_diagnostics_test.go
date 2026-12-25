package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestIndexedTargetDiagnosticsRejectWholeBatchPrivately(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	for _, tc := range []struct {
		name, invalid, reason string
		flags                 []string
		https                 bool
	}{
		{"credentials", "http://private-user:private-password@127.0.0.1/private-path?private-query#private-fragment", "each target must be an HTTP(S) URL without credentials", nil, false},
		{"bad escape", server.URL + "/private-%zz?private-query", "each target must be an HTTP(S) URL without credentials", nil, false},
		{"bad authority", "http://private-host.test:0/private-path?private-query", "each target must have a valid host and a port from 1 to 65535; IPv6 literals require brackets", nil, false},
		{"HTTPS policy", server.URL + "/private-path?private-query", "min-tls-version requires HTTPS targets", []string{"-min-tls-version", "1.3"}, true},
		{"header origin", "http://private-origin.test/private-path?private-query", "request-headers requires all targets to share one origin (scheme, host, and port)", []string{"-request-headers", requestHeadersFile(t, `{"Authorization":"private-header"}`)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			valid := server.URL + "/health"
			if tc.https {
				valid = strings.Replace(valid, "http://", "https://", 1)
			}
			for _, source := range []string{"arguments", "file", "stdin", "file then argument", "invalid file then argument"} {
				for _, validate := range []bool{false, true} {
					directory := t.TempDir()
					snapshot := filepath.Join(directory, "checks.prom")
					if err := os.WriteFile(snapshot, []byte("previous snapshot\n"), 0600); err != nil {
						t.Fatal(err)
					}
					args := append([]string{"-timeout", "100ms", "-prometheus-file", snapshot}, tc.flags...)
					if validate {
						args = append(args, "-validate-config")
					}
					inventory := []string{valid, valid, tc.invalid}
					wantIndex := 3
					positional := []string(nil)
					switch source {
					case "arguments":
						args = append(args, inventory...)
					case "file then argument":
						inventory = []string{valid, valid}
						positional = []string{tc.invalid}
					case "invalid file then argument":
						inventory = []string{valid, tc.invalid}
						positional = []string{valid}
						wantIndex = 2
					}
					input := "\uFEFF# inventory\r\n\r\n" + strings.Join(inventory, "\r\n # comment\r\n") + "\r\n"
					if source != "arguments" {
						path := "-"
						if source != "stdin" {
							path = filepath.Join(directory, "targets.txt")
							if err := os.WriteFile(path, []byte(input), 0600); err != nil {
								t.Fatal(err)
							}
						}
						args = append(args, "-file", path)
						args = append(args, positional...)
					}
					before, err := os.ReadDir(directory)
					if err != nil {
						t.Fatal(err)
					}
					var out, diag bytes.Buffer
					code := runWithInput(args, strings.NewReader(input), &out, &diag)
					wanted := fmt.Sprintf("target %d: %s\n", wantIndex, tc.reason)
					if code != 2 || out.Len() != 0 || diag.String() != wanted {
						t.Fatalf("source=%s validate=%v code=%d out=%q diag=%q want=%q", source, validate, code, &out, &diag, wanted)
					}
					if strings.Contains(out.String()+diag.String(), "private-") {
						t.Fatal("private target or header value leaked")
					}
					assertSnapshot(t, snapshot, "previous snapshot\n")
					after, err := os.ReadDir(directory)
					if err != nil || len(before) != len(after) {
						t.Fatal("rejected inventory created a staging file")
					}
				}
			}
		})
	}
	if hits.Load() != 0 {
		t.Fatalf("invalid inventories issued %d HTTP requests", hits.Load())
	}
}

func TestIndexedTargetDiagnosticsReportFirstFailure(t *testing.T) {
	for _, validate := range []bool{false, true} {
		args := []string{"-json"}
		if validate {
			args = append(args, "-validate-config")
		}
		args = append(args, "http://127.0.0.1:0/private-first", "ftp://private-second/")
		var out, diag bytes.Buffer
		code := run(args, &out, &diag)
		const wanted = "target 1: each target must have a valid host and a port from 1 to 65535; IPv6 literals require brackets\n"
		if code != 2 || out.Len() != 0 || diag.String() != wanted {
			t.Fatalf("code=%d out=%q diag=%q", code, &out, &diag)
		}
	}
}
