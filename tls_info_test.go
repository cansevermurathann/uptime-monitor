package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func tlsInfoServer(t *testing.T, version uint16) (*httptest.Server, string) {
	t.Helper()
	certificate, bundle := testCertificate(t, false, false)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/down":
			w.WriteHeader(503)
		case "/broken":
			w.Header().Set("Content-Length", "100")
			w.WriteHeader(200)
			w.Write([]byte("short"))
		default:
			w.WriteHeader(204)
		}
	}))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: version, MaxVersion: version}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server, writeCA(t, bundle)
}

func TestTLSNegotiationDetailsFromVerifiedConnections(t *testing.T) {
	for _, version := range []uint16{tls.VersionTLS12, tls.VersionTLS13} {
		t.Run(tls.VersionName(version), func(t *testing.T) {
			server, ca := tlsInfoServer(t, version)
			for _, path := range []string{"/up", "/down", "/broken"} {
				args := []string{"-ca-file", ca, "-json"}
				want := 0
				if path != "/up" {
					want = 1
				}
				if path == "/broken" {
					args = append(args, "-expect-body", "healthy")
				}
				args = append(args, server.URL+path+"?token=private-query-marker")
				var out, diag bytes.Buffer
				code := run(args, &out, &diag)
				var result CheckResult
				if err := json.Unmarshal(out.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if code != want || result.TLSVersion != tls.VersionName(version) || !knownCipherName(result.TLSCipherSuite) || result.TLSExpiresAt == nil {
					t.Fatalf("path=%s code=%d result=%+v diagnostics=%s", path, code, result, &diag)
				}
				if strings.Contains(out.String()+diag.String(), "private-query-marker") {
					t.Fatal("private URL leaked")
				}
			}
		})
	}
}

func knownCipherName(name string) bool {
	for _, suite := range tls.CipherSuites() {
		if suite.Name == name {
			return true
		}
	}
	return false
}

func TestTLSInfoTextAndPrometheusFile(t *testing.T) {
	server, ca := tlsInfoServer(t, tls.VersionTLS13)
	var out, diag bytes.Buffer
	if code := run([]string{"-ca-file", ca, server.URL}, &out, &diag); code != 0 || !strings.Contains(out.String(), `tls_version="TLS 1.3"`) || !strings.Contains(out.String(), `tls_cipher_suite="TLS_`) {
		t.Fatalf("code=%d text=%s diag=%s", code, &out, &diag)
	}
	// Confirm metadata is also retained by the textfile publication path.
	path := filepath.Join(t.TempDir(), "uptime.prom")
	out.Reset()
	diag.Reset()
	if code := run([]string{"-ca-file", ca, "-prometheus-file", path, server.URL}, &out, &diag); code != 0 || out.Len() != 0 {
		t.Fatalf("code=%d out=%s diag=%s", code, &out, &diag)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `uptime_monitor_tls_connection_info{target="`+server.URL+`",check_index="1",version="TLS 1.3",cipher_suite="TLS_`) {
		t.Fatalf("missing TLS info: %s", data)
	}
}

func TestTLSInfoAbsentForPlainHTTPAndVerificationFailures(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer plain.Close()
	secure, _ := tlsInfoServer(t, tls.VersionTLS13)
	for _, target := range []string{plain.URL, secure.URL} {
		for _, prometheus := range []bool{false, true} {
			mode := "-json"
			if prometheus {
				mode = "-prometheus"
			}
			var out, diag bytes.Buffer
			code := run([]string{mode, target}, &out, &diag)
			want := 0
			if target == secure.URL {
				want = 1
			}
			if code != want {
				t.Fatalf("code=%d want=%d out=%s", code, want, &out)
			}
			if prometheus {
				if strings.Contains(out.String(), "\nuptime_monitor_tls_connection_info{") {
					t.Fatalf("fabricated TLS sample: %s", &out)
				}
			} else if strings.Contains(out.String(), "tls_version") || strings.Contains(out.String(), "tls_cipher_suite") {
				t.Fatalf("fabricated JSON metadata: %s", &out)
			}
		}
	}
}

func TestUnverifiedInjectedTLSStateDoesNotPublishNegotiation(t *testing.T) {
	client := &http.Client{Transport: errorTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 204, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header), TLS: &tls.ConnectionState{Version: tls.VersionTLS13, CipherSuite: tls.TLS_AES_128_GCM_SHA256, PeerCertificates: []*x509.Certificate{{NotAfter: time.Now().Add(time.Hour)}}}}, nil
	})}
	result := check(context.Background(), client, "https://example.test", http.MethodGet, "", nil, nil)
	if result.TLSVersion != "" || result.TLSCipherSuite != "" {
		t.Fatalf("reported unverified handshake: %+v", result)
	}
}

func TestTLSInfoMetricEscapingAndOutputErrors(t *testing.T) {
	results := []CheckResult{
		{URL: "https://example.test", TLSVersion: "TLS 1.3", TLSCipherSuite: "TLS_AES_128_GCM_SHA256"},
		{URL: "http://example.test"},
		{URL: "https://example.test", TLSVersion: "TLS 1.2", TLSCipherSuite: "TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256"},
	}
	var out bytes.Buffer
	if err := writeTLSConnectionInfo(&out, results); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "\nuptime_monitor_tls_connection_info{") != 2 || !strings.Contains(out.String(), `check_index="3",version="TLS 1.2"`) || strings.Contains(out.String(), `check_index="2"`) {
		t.Fatalf("unexpected samples: %s", &out)
	}
	// Writer failures must propagate both during metadata and during samples.
	for _, limit := range []int{1, 2, 3} {
		if err := writeTLSConnectionInfo(&metricFailWriter{limit: limit}, results); err == nil {
			t.Fatalf("ignored failure at %d", limit)
		}
	}
	out.Reset()
	if err := writeTLSConnectionInfo(&out, []CheckResult{{URL: "https://example.test/\"", TLSVersion: "TLS\n1.3", TLSCipherSuite: "suite\\name"}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `version="TLS\n1.3",cipher_suite="suite\\name"`) {
		t.Fatalf("labels not escaped: %s", &out)
	}
}
