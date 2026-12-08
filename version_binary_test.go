//go:build race

package main

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The race suite already builds the race-enabled standard library. Reuse it
// for this native binary smoke test on both Linux and Windows CI runners.
func TestVersionNativeBuildProvenance(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable; VCS metadata is optional")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	revision, err := exec.CommandContext(ctx, "git", "rev-parse", "HEAD").Output()
	if err != nil {
		t.Skip("source checkout has no Git revision")
	}
	status, err := exec.CommandContext(ctx, "git", "status", "--porcelain").Output()
	if err != nil {
		t.Fatal(err)
	}
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	binary := filepath.Join(t.TempDir(), "uptime-monitor"+suffix)
	goTool := filepath.Join(runtime.GOROOT(), "bin", "go"+suffix)
	if output, err := exec.CommandContext(ctx, goTool, "build", "-race", "-buildvcs=true", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, output)
	}
	output, err := exec.CommandContext(ctx, binary, "-version").Output()
	if err != nil {
		t.Fatal(err)
	}
	var got versionInfo
	if err := json.Unmarshal(output, &got); err != nil {
		t.Fatal(err)
	}
	if got.Revision != strings.TrimSpace(string(revision)) || got.Modified == nil || *got.Modified != (len(status) > 0) || got.GoVersion != runtime.Version() || got.OS != runtime.GOOS || got.Arch != runtime.GOARCH {
		t.Fatalf("build provenance mismatch: %s", output)
	}
}
