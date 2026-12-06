package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestMinimumTLSVersionNegotiation(t *testing.T) {
	for _, version := range []uint16{tls.VersionTLS12, tls.VersionTLS13} {
		server, ca := tlsInfoServer(t, version)
		for _, minimum := range []string{"", "1.2", "1.3"} {
			t.Run(tls.VersionName(version)+"/minimum="+minimum, func(t *testing.T) {
				var out, diag bytes.Buffer
				code := run([]string{"-ca-file", ca, "-min-tls-version", minimum, "-json", server.URL}, &out, &diag)
				var result CheckResult
				if err := json.Unmarshal(out.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if version == tls.VersionTLS12 && minimum == "1.3" {
					if code != 1 || result.State != "DOWN" || result.Status != 0 || result.TLSVersion != "" || result.TLSCipherSuite != "" {
						t.Fatalf("lower TLS version accepted: code=%d result=%+v", code, result)
					}
				} else if code != 0 || result.State != "UP" || result.TLSVersion != tls.VersionName(version) {
					t.Fatalf("valid version rejected: code=%d result=%+v diag=%s", code, result, &diag)
				}
			})
		}
	}
}

func TestMinimumTLSVersionRejectsConfigurationBeforeNetwork(t *testing.T) {
	var hits atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer plain.Close()
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer secure.Close()
	ca := writeCA(t, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: secure.Certificate().Raw}))
	snapshot := filepath.Join(t.TempDir(), "uptime.prom")
	if err := os.WriteFile(snapshot, []byte("previous\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"-min-tls-version", "1.0", plain.URL},
		{"-min-tls-version", "1.1", plain.URL},
		{"-min-tls-version", "private-invalid-marker", plain.URL},
		{"-min-tls-version", "TLS1.3", plain.URL},
		{"-min-tls-version", "1.2", plain.URL},
		{"-min-tls-version", "1.3", "-ca-file", ca, secure.URL, plain.URL},
	} {
		args = append([]string{"-prometheus-file", snapshot}, args...)
		var out, diag bytes.Buffer
		if code := run(args, &out, &diag); code != 2 || out.Len() != 0 || !strings.Contains(diag.String(), "min-tls-version") {
			t.Fatalf("code=%d out=%s diag=%s", code, &out, &diag)
		}
		assertSnapshot(t, snapshot, "previous\n")
		if strings.Contains(diag.String(), "private-invalid-marker") {
			t.Fatal("invalid flag contents leaked")
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("sent %d requests before validating the whole batch", hits.Load())
	}
}

func TestMinimumTLSVersionPreservesTrustAndClientIdentity(t *testing.T) {
	certificate, bundle := testCertificate(t, false, false)
	certPath, keyPath, clientCertificate := testClientIdentity(t, false)
	roots := x509.NewCertPool()
	roots.AddCert(clientCertificate)
	var hits atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.WriteHeader(204) }))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots, MinVersion: tls.VersionTLS13}
	server.StartTLS()
	defer server.Close()
	ca := writeCA(t, bundle)
	for _, withIdentity := range []bool{false, true} {
		args := []string{"-min-tls-version", "1.3", "-ca-file", ca, "-json"}
		if withIdentity {
			args = append(args, "-client-cert", certPath, "-client-key", keyPath)
		}
		args = append(args, server.URL)
		var out, diag bytes.Buffer
		code := run(args, &out, &diag)
		want := 1
		if withIdentity {
			want = 0
		}
		if code != want {
			t.Fatalf("identity=%v code=%d out=%s diag=%s", withIdentity, code, &out, &diag)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("mTLS hits=%d", hits.Load())
	}
	// A minimum protocol requirement must never substitute for CA verification.
	var out, diag bytes.Buffer
	code := run([]string{"-min-tls-version", "1.3", "-client-cert", certPath, "-client-key", keyPath, "-json", server.URL}, &out, &diag)
	var result CheckResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if code != 1 || result.ErrorKind != "tls_verification" || hits.Load() != 1 {
		t.Fatalf("untrusted certificate accepted: code=%d result=%+v", code, result)
	}
}

func TestMinimumTLSVersionIsolation(t *testing.T) {
	inherited := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: "example.test", RootCAs: x509.NewCertPool()}
	transport := &http.Transport{TLSClientConfig: inherited}
	setMinimumTLSVersion(transport, tls.VersionTLS13)
	if transport.TLSClientConfig == inherited || inherited.MinVersion != tls.VersionTLS12 || transport.TLSClientConfig.MinVersion != tls.VersionTLS13 || transport.TLSClientConfig.RootCAs != inherited.RootCAs || transport.TLSClientConfig.ServerName != inherited.ServerName {
		t.Fatal("minimum changed inherited settings or lost trust")
	}
	current := transport.TLSClientConfig
	setMinimumTLSVersion(transport, 0)
	if transport.TLSClientConfig != current {
		t.Fatal("default mode changed configuration")
	}
	empty := &http.Transport{}
	setMinimumTLSVersion(empty, 0)
	if empty.TLSClientConfig != nil {
		t.Fatal("default mode allocated configuration")
	}
	setMinimumTLSVersion(empty, tls.VersionTLS13)
	if empty.TLSClientConfig.MinVersion != tls.VersionTLS13 {
		t.Fatal("missing explicit minimum")
	}
}

func TestMinimumTLSVersionPublishesProtocolFailureSnapshot(t *testing.T) {
	server, ca := tlsInfoServer(t, tls.VersionTLS12)
	path := filepath.Join(t.TempDir(), "uptime.prom")
	var out, diag bytes.Buffer
	code := run([]string{"-min-tls-version", "1.3", "-ca-file", ca, "-prometheus-file", path, server.URL}, &out, &diag)
	if code != 1 || out.Len() != 0 {
		t.Fatalf("code=%d out=%s diag=%s", code, &out, &diag)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `uptime_monitor_target_success{target="`+server.URL+`",check_index="1"} 0`) || strings.Contains(string(data), "\nuptime_monitor_tls_connection_info{") {
		t.Fatalf("invalid failure snapshot: %s", data)
	}
}
