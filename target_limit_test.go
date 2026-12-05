package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCombinedTargetLimitAcceptsBoundaryAndPreservesOrder(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.WriteHeader(204) }))
	defer server.Close()
	input := "\ufeff# health endpoints\r\n\r\n" + server.URL + "/first\r\n # comment\r\n" + server.URL + "/second\r\n"
	for _, fromFile := range []bool{false, true} {
		path := "-"
		if fromFile {
			path = filepath.Join(t.TempDir(), "targets.txt")
			if err := os.WriteFile(path, []byte(input), 0600); err != nil {
				t.Fatal(err)
			}
		}
		var out, diag bytes.Buffer
		code := runWithInput([]string{"-max-targets", "3", "-file", path, "-concurrency", "3", server.URL + "/last"}, strings.NewReader(input), &out, &diag)
		if code != 0 || diag.Len() != 0 {
			t.Fatalf("file=%v code=%d diag=%s", fromFile, code, &diag)
		}
		text := out.String()
		if strings.Index(text, "/first") < 0 || strings.Index(text, "/first") >= strings.Index(text, "/second") || strings.Index(text, "/second") >= strings.Index(text, "/last") {
			t.Fatalf("input order lost: %s", text)
		}
	}
	if hits.Load() != 6 {
		t.Fatalf("hits=%d", hits.Load())
	}
}

func TestTargetLimitRejectsWholeBatchAndKeepsSnapshot(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer server.Close()
	dir := t.TempDir()
	snapshot := filepath.Join(dir, "uptime.prom")
	if err := os.WriteFile(snapshot, []byte("previous\n"), 0600); err != nil {
		t.Fatal(err)
	}
	targets := filepath.Join(dir, "targets.txt")
	if err := os.WriteFile(targets, []byte(server.URL+"\n"+server.URL+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"-max-targets", "1", server.URL, server.URL},
		{"-max-targets", "1", "-file", targets},
		{"-max-targets", "2", "-file", targets, server.URL},
		{"-max-targets", "2", "-file", "-", server.URL},
		{"-max-targets", "0", server.URL},
		{"-max-targets", "10001", server.URL},
		{"-max-targets", "-1", server.URL},
	} {
		args = append([]string{"-prometheus-file", snapshot}, args...)
		var out, diag bytes.Buffer
		code := runWithInput(args, strings.NewReader(server.URL+"\n"+server.URL+"\n"), &out, &diag)
		if code != 2 || out.Len() != 0 || !strings.Contains(diag.String(), "max-targets") {
			t.Fatalf("code=%d out=%s diag=%s", code, &out, &diag)
		}
		assertSnapshot(t, snapshot, "previous\n")
	}
	if hits.Load() != 0 {
		t.Fatalf("sent %d requests for rejected batch", hits.Load())
	}
}

// Supply a single line per read, then fail if the scanner continues after the
// first excess target. This models an enormous or unfinished input stream.
type boundedTargetReader struct {
	reads  int
	target string
}

func (r *boundedTargetReader) Read(p []byte) (int, error) {
	r.reads++
	if r.reads > 4 {
		return 0, io.ErrUnexpectedEOF
	}
	return copy(p, r.target+"\n"), nil
}

func TestTargetLimitStopsReadingAtFirstExcessTarget(t *testing.T) {
	reader := &boundedTargetReader{target: "https://example.test/health?token=private-marker"}
	targets, err := readTargets(reader, 3)
	if err == nil || targets != nil || reader.reads != 4 || strings.Contains(err.Error(), "private-marker") {
		t.Fatalf("targets=%v err=%v reads=%d", targets, err, reader.reads)
	}
}

func TestTargetLimitCountsOnlyTargetsAndHandlesZeroRemaining(t *testing.T) {
	for _, text := range []string{"", "\ufeff# comment\r\n \r\n # another comment\n"} {
		got, err := readTargets(strings.NewReader(text), 0)
		if err != nil || len(got) != 0 {
			t.Fatalf("zero remaining with comments: %v %v", got, err)
		}
	}
	if _, err := readTargets(strings.NewReader("https://example.test"), 0); err == nil {
		t.Fatal("accepted target with no slots")
	}
	if _, err := readTargets(strings.NewReader(""), -1); err == nil {
		t.Fatal("accepted negative budget")
	}
}

func TestDefaultTargetLimitRejectsOversizedInputWithoutNetwork(t *testing.T) {
	var out, diag bytes.Buffer
	code := runWithInput([]string{"-file", "-"}, strings.NewReader(strings.Repeat("http://127.0.0.1:1/\n", 1001)), &out, &diag)
	if code != 2 || out.Len() != 0 || !strings.Contains(diag.String(), "max-targets") {
		t.Fatalf("code=%d out=%s diag=%s", code, &out, &diag)
	}
}

func TestPositionalOverflowDoesNotReadStdin(t *testing.T) {
	reader := &boundedTargetReader{target: "https://example.test"}
	var out, diag bytes.Buffer
	code := runWithInput([]string{"-max-targets", "1", "-file", "-", "http://example.test/one", "http://example.test/two"}, reader, &out, &diag)
	if code != 2 || reader.reads != 0 || out.Len() != 0 {
		t.Fatalf("code=%d reads=%d", code, reader.reads)
	}
}
