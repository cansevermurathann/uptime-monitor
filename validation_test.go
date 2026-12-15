package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestValidateConfigNeverDialsAndPreservesSnapshots(t *testing.T) {
	original := http.DefaultTransport
	transport := original.(*http.Transport).Clone()
	var dials atomic.Int32
	transport.DialContext = func(context.Context, string, string) (net.Conn, error) {
		dials.Add(1)
		return nil, errors.New("unexpected network access")
	}
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = original; transport.CloseIdleConnections() })
	dir := t.TempDir()
	path := filepath.Join(dir, "uptime.prom")
	existing := []byte("previous valid snapshot\n")
	if err := os.WriteFile(path, existing, 0600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"text", "json", "prometheus", "snapshot", "new-snapshot"} {
		t.Run(mode, func(t *testing.T) {
			var out, diag bytes.Buffer
			args := []string{"-validate-config", "-proxy-mode", "direct", "-summary", "-file", "-"}
			switch mode {
			case "json":
				args = append(args, "-json")
			case "prometheus":
				args = append(args, "-prometheus")
			case "snapshot":
				args = append(args, "-prometheus-file", path)
			case "new-snapshot":
				args = append(args, "-prometheus-file", filepath.Join(dir, "new.prom"))
			}
			args = append(args, "https://service.test/health?secret=private-argument-marker")
			input := strings.NewReader("\ufeff# targets\nhttp://127.0.0.1:1/private-target-marker\n\n")
			code := runWithInput(args, input, &out, &diag)
			if code != 0 || out.String() != "{\"valid\":true,\"target_count\":2}\n" || diag.Len() != 0 {
				t.Fatalf("mode=%s code=%d output=%s diagnostics=%s", mode, code, &out, &diag)
			}
			data, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(data, existing) {
				t.Fatal("validation changed the previous snapshot")
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 {
				t.Fatal("validation created a snapshot or staging file")
			}
		})
	}
	if dials.Load() != 0 {
		t.Fatalf("validation made %d network dials", dials.Load())
	}
}

func TestValidateConfigRejectsInvalidConfigurationWithoutRequests(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer server.Close()
	badCA := filepath.Join(t.TempDir(), "bad-ca.pem")
	if err := os.WriteFile(badCA, []byte("not a certificate"), 0600); err != nil {
		t.Fatal(err)
	}
	badHeaders := requestHeadersFile(t, `{"Authorization":"private-config-marker\r\nInjected: value"}`)
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"empty inventory", []string{}},
		{"invalid target", []string{"https://service.test:0/"}},
		{"bad timeout", []string{"-timeout", "0", server.URL}},
		{"bad assertion", []string{"-expect-json", `{"pointer":"bad","value":true}`, server.URL}},
		{"bad request headers", []string{"-request-headers", badHeaders, server.URL}},
		{"mixed origins with credentials", []string{"-request-headers", requestHeadersFile(t, `{"Authorization":"private-config-marker"}`), server.URL, "https://other.test/"}},
		{"bad CA", []string{"-ca-file", badCA, server.URL}},
		{"incomplete mTLS pair", []string{"-client-cert", "missing.pem", server.URL}},
		{"missing parent", []string{"-prometheus-file", filepath.Join(t.TempDir(), "absent", "uptime.prom"), server.URL}},
		{"bad snapshot suffix", []string{"-prometheus-file", filepath.Join(t.TempDir(), "uptime.txt"), server.URL}},
		{"snapshot is directory", []string{"-prometheus-file", makeSnapshotDirectory(t), server.URL}},
		{"conflicting output modes", []string{"-json", "-prometheus", server.URL}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, diag bytes.Buffer
			code := run(append([]string{"-validate-config"}, tc.args...), &out, &diag)
			if code != 2 || out.Len() != 0 || diag.Len() == 0 {
				t.Fatalf("code=%d output=%s diagnostics=%s", code, &out, &diag)
			}
			if strings.Contains(diag.String(), "private-config-marker") {
				t.Fatal("configuration value leaked")
			}
		})
	}
	if hits.Load() != 0 {
		t.Fatal("invalid configuration sent a request")
	}
}

func makeSnapshotDirectory(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "directory.prom")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestValidateConfigLoadsTLSAndHeadersButDoesNotHandshake(t *testing.T) {
	cert, ca := testCertificate(t, false, false)
	var hits atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.WriteHeader(204) }))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	server.StartTLS()
	defer server.Close()
	var out, diag bytes.Buffer
	args := []string{"-validate-config", "-ca-file", writeCA(t, ca), "-request-headers", requestHeadersFile(t, `{"Authorization":"private-credential-marker"}`), "-min-tls-version", "1.3", server.URL}
	if code := run(args, &out, &diag); code != 0 || hits.Load() != 0 || diag.Len() != 0 || out.String() != "{\"valid\":true,\"target_count\":1}\n" {
		t.Fatalf("code=%d hits=%d out=%s diagnostics=%s", code, hits.Load(), &out, &diag)
	}
	// Normal execution of the same request settings still makes a real check.
	out.Reset()
	diag.Reset()
	if code := run(args[1:], &out, &diag); code != 0 || hits.Load() != 1 {
		t.Fatalf("normal check: code=%d hits=%d diagnostics=%s", code, hits.Load(), &diag)
	}
}

func TestValidateConfigFileInventoryAndVersionPrecedence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "targets.txt")
	if err := os.WriteFile(path, []byte("# list\nhttps://service.test/health\nhttps://service.test/health\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	if code := run([]string{"-validate-config", "-file", path}, &out, &diag); code != 0 || out.String() != "{\"valid\":true,\"target_count\":2}\n" {
		t.Fatalf("code=%d out=%s diagnostics=%s", code, &out, &diag)
	}
	out.Reset()
	diag.Reset()
	if code := run([]string{"-validate-config", "-version", "-ca-file", "missing.pem"}, &out, &diag); code != 0 || !strings.Contains(out.String(), `"name":"uptime-monitor"`) || strings.Contains(out.String(), "target_count") {
		t.Fatalf("version precedence: code=%d out=%s diagnostics=%s", code, &out, &diag)
	}
}

type validationFailWriter struct{}

func (validationFailWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
func TestValidateConfigOutputFailure(t *testing.T) {
	var diag bytes.Buffer
	if code := run([]string{"-validate-config", "https://service.test/health"}, validationFailWriter{}, &diag); code != 2 || !strings.Contains(diag.String(), "write validation:") {
		t.Fatalf("code=%d diagnostics=%s", code, &diag)
	}
}
