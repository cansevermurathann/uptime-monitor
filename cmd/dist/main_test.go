package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArchivesContainOnlyBinaryAndBundledDocsWithStableMetadata(t *testing.T) {
	for _, windows := range []bool{false, true} {
		name := "uptime-monitor"
		if windows {
			name += ".exe"
		}
		files := []archiveFile{{name, []byte("binary fixture"), 0755}, {"README.md", []byte("Run locally\n"), 0644}, {"docs/guide.md", []byte("Complete user guide\n"), 0644}}
		var first, second bytes.Buffer
		if err := writeArchive(&first, files, windows); err != nil {
			t.Fatal(err)
		}
		if err := writeArchive(&second, files, windows); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(first.Bytes(), second.Bytes()) {
			t.Fatal("archive output depends on current time")
		}
		if windows {
			reader, err := zip.NewReader(bytes.NewReader(first.Bytes()), int64(first.Len()))
			if err != nil {
				t.Fatal(err)
			}
			if len(reader.File) != len(files) {
				t.Fatal("unexpected ZIP entries")
			}
			for i, entry := range reader.File {
				if entry.Name != "uptime-monitor/"+files[i].name || entry.Mode().Perm() != os.FileMode(files[i].mode) || entry.Modified.Year() != 1980 {
					t.Fatalf("bad ZIP metadata: %+v", entry.FileHeader)
				}
				data, err := entry.Open()
				if err != nil {
					t.Fatal(err)
				}
				content, readErr := io.ReadAll(data)
				closeErr := data.Close()
				if readErr != nil || closeErr != nil || !bytes.Equal(content, files[i].data) {
					t.Fatalf("ZIP content: %s %v %v", content, readErr, closeErr)
				}
			}
		} else {
			compressed, err := gzip.NewReader(bytes.NewReader(first.Bytes()))
			if err != nil {
				t.Fatal(err)
			}
			reader := tar.NewReader(compressed)
			for _, file := range files {
				header, err := reader.Next()
				if err != nil {
					t.Fatal(err)
				}
				if header.Name != "uptime-monitor/"+file.name || header.Mode != file.mode || header.Typeflag != tar.TypeReg || header.ModTime.Unix() != 0 {
					t.Fatalf("bad tar header: %+v", header)
				}
				content, err := io.ReadAll(reader)
				if err != nil || !bytes.Equal(content, file.data) {
					t.Fatalf("tar content: %s %v", content, err)
				}
			}
			if _, err := reader.Next(); err != io.EOF {
				t.Fatalf("extra tar entry: %v", err)
			}
			if err := compressed.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
}

type failedWriter struct{}

func (failedWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }
func TestArchiveWriteFailuresPropagate(t *testing.T) {
	for _, windows := range []bool{false, true} {
		if err := writeArchive(failedWriter{}, []archiveFile{{"uptime-monitor", []byte("binary"), 0755}}, windows); err == nil {
			t.Fatal("ignored archive write/flush failure")
		}
	}
}

func TestExistingOutputIsNeverReplaced(t *testing.T) {
	output := filepath.Join(t.TempDir(), "dist")
	if err := os.Mkdir(output, 0755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(output, "keep.txt")
	if err := os.WriteFile(marker, []byte("existing content"), 0644); err != nil {
		t.Fatal(err)
	}
	var diagnostics bytes.Buffer
	if code := run([]string{"-out", output}, &diagnostics); code != 1 || !strings.Contains(diagnostics.String(), "already exists") {
		t.Fatalf("exit=%d diagnostics=%s", code, &diagnostics)
	}
	data, err := os.ReadFile(marker)
	if err != nil || string(data) != "existing content" {
		t.Fatal("existing output changed")
	}
}

func TestCrossBuildEnvironmentRemovesConflictingOverrides(t *testing.T) {
	env := targetEnvironment([]string{"GOOS=darwin", "GoArch=arm64", "GOAMD64=v3", "CGO_ENABLED=1", "GOFLAGS=-tags=private", "GOWORK=/private/work", "KEEP=value"}, "windows")
	values := map[string]string{}
	for _, entry := range env {
		name, value, _ := strings.Cut(entry, "=")
		name = strings.ToUpper(name)
		if _, exists := values[name]; exists {
			t.Fatalf("duplicate environment key %s", name)
		}
		values[name] = value
	}
	if values["GOOS"] != "windows" || values["GOARCH"] != "amd64" || values["GOAMD64"] != "v1" || values["CGO_ENABLED"] != "0" || values["GOFLAGS"] != "" || values["GOWORK"] != "off" || values["KEEP"] != "value" {
		t.Fatalf("environment=%v", values)
	}
}

func TestFailedDistributionCleansStagingWithoutPublishing(t *testing.T) {
	t.Chdir(t.TempDir()) // No repository README: fail before invoking any compiler.
	parent := filepath.Join(t.TempDir(), "output")
	output := filepath.Join(parent, "dist")
	if err := buildDistribution(output); err == nil {
		t.Fatal("expected a missing-repository error")
	}
	if _, err := os.Stat(output); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("published a failed distribution: %v", err)
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("staging files left behind: %v", entries)
	}
}

func TestMissingBundledGuideDoesNotPublishAnIncompletePackage(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("README.md", []byte("Overview links to docs/guide.md"), 0644); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(t.TempDir(), "output")
	output := filepath.Join(parent, "dist")
	err := buildDistribution(output)
	if err == nil || !strings.Contains(err.Error(), "bundled user guide") {
		t.Fatalf("missing guide accepted: %v", err)
	}
	if _, err := os.Stat(output); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("incomplete package was published: %v", err)
	}
	entries, err := os.ReadDir(parent)
	if err != nil || len(entries) != 0 {
		t.Fatalf("staging not cleaned: %v %v", entries, err)
	}
}
