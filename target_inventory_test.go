package main

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// Short comment lines keep this fixture independent of Scanner's line limit.
func inventoryOfSize(prefix string, size int) string {
	padding := size - len(prefix)
	return prefix + strings.Repeat("#\n", padding/2) + strings.Repeat("\n", padding%2)
}

type inventoryCountingReader struct {
	reader io.Reader
	bytes  int
}

func (r *inventoryCountingReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	r.bytes += n
	return n, err
}

func TestTargetInventoryByteBoundary(t *testing.T) {
	const target = "http://127.0.0.1/health"
	for _, delta := range []int{-1, 0, 1, 8192} {
		for _, prefix := range []string{target + "\n", "\uFEFF# inventory\r\n" + target + "\r\n"} {
			reader := &inventoryCountingReader{reader: strings.NewReader(inventoryOfSize(prefix, maxTargetInventoryBytes+delta))}
			targets, err := readTargets(reader, 1)
			if delta > 0 {
				if err == nil || err.Error() != "target inventory exceeds 8 MiB" || targets != nil {
					t.Fatalf("delta=%d targets=%v err=%v", delta, targets, err)
				}
				if reader.bytes != maxTargetInventoryBytes+1 {
					t.Fatalf("overflow read %d bytes", reader.bytes)
				}
			} else if err != nil || len(targets) != 1 || targets[0] != target {
				t.Fatalf("delta=%d targets=%v err=%v", delta, targets, err)
			}
		}
	}
}

type inventoryFailureReader struct{ err error }

func (r inventoryFailureReader) Read([]byte) (int, error) { return 0, r.err }

func TestTargetInventoryDoesNotAcceptPartialRead(t *testing.T) {
	sentinel := errors.New("inventory source failed")
	reader := io.MultiReader(strings.NewReader("http://127.0.0.1/health\n"), inventoryFailureReader{sentinel})
	targets, err := readTargets(reader, 1)
	if !errors.Is(err, sentinel) || targets != nil {
		t.Fatalf("partial inventory accepted: targets=%v err=%v", targets, err)
	}
}

func TestOversizedInventoryHasNoNetworkOrSnapshotEffects(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	directory := t.TempDir()
	inventory := filepath.Join(directory, "targets.txt")
	contents := inventoryOfSize(server.URL+"\n", maxTargetInventoryBytes+1)
	if err := os.WriteFile(inventory, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{"-", inventory} {
		for _, validate := range []bool{false, true} {
			snapshot := filepath.Join(directory, "checks.prom")
			const previous = "# previous snapshot\n"
			if err := os.WriteFile(snapshot, []byte(previous), 0600); err != nil {
				t.Fatal(err)
			}
			args := []string{"-file", source, "-prometheus-file", snapshot}
			if validate {
				args = append(args, "-validate-config")
			}
			var out, diag bytes.Buffer
			code := runWithInput(args, strings.NewReader(contents), &out, &diag)
			if code != 2 || out.Len() != 0 || diag.String() != "read targets: target inventory exceeds 8 MiB\n" {
				t.Fatalf("source=%q validate=%v code=%d out=%q diag=%q", source, validate, code, &out, &diag)
			}
			data, err := os.ReadFile(snapshot)
			if err != nil || string(data) != previous {
				t.Fatalf("snapshot changed: %q err=%v", data, err)
			}
			entries, err := os.ReadDir(directory)
			if err != nil || len(entries) != 2 {
				t.Fatalf("unexpected staging files: %v err=%v", entries, err)
			}
		}
	}
	if requests.Load() != 0 {
		t.Fatalf("issued %d requests before inventory validation", requests.Load())
	}
}

func TestInventoryExistingBoundsRemainActive(t *testing.T) {
	for _, tc := range []struct {
		input string
		count int
	}{
		{"http://127.0.0.1/a\nhttp://127.0.0.1/b\n", 1},
		{strings.Repeat("#", 70*1024), 1},
		{"", -1},
	} {
		if targets, err := readTargets(strings.NewReader(tc.input), tc.count); err == nil || targets != nil {
			t.Fatalf("existing bound bypassed: targets=%v err=%v", targets, err)
		}
	}
}
