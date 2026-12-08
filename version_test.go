package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"testing"
)

func TestVersionBuildMetadata(t *testing.T) {
	for _, modified := range []string{"true", "false", "unknown"} {
		t.Run(modified, func(t *testing.T) {
			info := &debug.BuildInfo{Main: debug.Module{Path: "private-module", Version: "v1.2.3"}, Settings: []debug.BuildSetting{
				{Key: "vcs.revision", Value: "abc123"}, {Key: "vcs.modified", Value: modified}, {Key: "-ldflags", Value: "private-marker"},
			}}
			got := versionFromBuild(info, "go1.test", "test-os", "test-arch")
			if got.Name != "uptime-monitor" || got.Version != "v1.2.3" || got.Revision != "abc123" || got.GoVersion != "go1.test" || got.OS != "test-os" || got.Arch != "test-arch" {
				t.Fatalf("unexpected metadata: %+v", got)
			}
			if modified == "unknown" {
				if got.Modified != nil {
					t.Fatal("unknown dirty status must be omitted")
				}
			} else if got.Modified == nil || *got.Modified != (modified == "true") {
				t.Fatalf("incorrect dirty status: %v", got.Modified)
			}
			encoded, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(encoded, []byte("private-")) {
				t.Fatalf("private build settings exposed: %s", encoded)
			}
		})
	}
	for _, info := range []*debug.BuildInfo{nil, {}, {Main: debug.Module{Version: "(devel)"}}} {
		got := versionFromBuild(info, "go1.test", "linux", "amd64")
		encoded, _ := json.Marshal(got)
		if got.Version != "devel" || got.Modified != nil || strings.Contains(string(encoded), "revision") || strings.Contains(string(encoded), "modified") {
			t.Fatalf("unknown metadata: %s", encoded)
		}
	}
}

type versionUnreadInput struct{ t *testing.T }

func (r versionUnreadInput) Read([]byte) (int, error) {
	r.t.Error("version must not read stdin")
	return 0, errors.New("unexpected read")
}

type versionFailWriter struct{}

func (versionFailWriter) Write([]byte) (int, error) { return 0, errors.New("output unavailable") }

func TestVersionSkipsTargetLoadingAndChecks(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1) }))
	defer server.Close()
	for _, file := range []string{"-", "missing-targets-file"} {
		var out, diagnostics bytes.Buffer
		code := runWithInput([]string{"-version", "-file", file, "-ca-file", "missing-ca-file", "-timeout", "-1s", server.URL}, versionUnreadInput{t}, &out, &diagnostics)
		if code != 0 || diagnostics.Len() != 0 {
			t.Fatalf("exit=%d stderr=%s", code, &diagnostics)
		}
		var got versionInfo
		decoder := json.NewDecoder(&out)
		if err := decoder.Decode(&got); err != nil {
			t.Fatal(err)
		}
		if got.Name != "uptime-monitor" || got.GoVersion != runtime.Version() || got.OS != runtime.GOOS || got.Arch != runtime.GOARCH {
			t.Fatalf("unexpected version: %+v", got)
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			t.Fatalf("expected a single JSON object, trailing decode: %v", err)
		}
	}
	if requests.Load() != 0 {
		t.Fatal("version sent a network request")
	}
}

func TestVersionFailureAndFlagErrors(t *testing.T) {
	var diagnostics bytes.Buffer
	if code := run([]string{"-version"}, versionFailWriter{}, &diagnostics); code != 2 || !strings.Contains(diagnostics.String(), "write version:") {
		t.Fatalf("exit=%d stderr=%s", code, &diagnostics)
	}
	var out bytes.Buffer
	diagnostics.Reset()
	if code := run([]string{"-version", "-unknown-flag"}, &out, &diagnostics); code != 2 || out.Len() != 0 {
		t.Fatalf("exit=%d stdout=%s", code, &out)
	}
}
