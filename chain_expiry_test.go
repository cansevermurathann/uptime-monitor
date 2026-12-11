package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func expiryChainServer(t *testing.T) (*httptest.Server, string, time.Time, time.Time) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	var issuer *x509.Certificate
	var issuerKey *ecdsa.PrivateKey
	var root, intermediate, leaf []byte
	var leafKey *ecdsa.PrivateKey
	for i, lifetime := range []time.Duration{72 * time.Hour, 2 * time.Hour, 24 * time.Hour} {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		template := &x509.Certificate{SerialNumber: big.NewInt(int64(i + 1)), Subject: pkix.Name{CommonName: []string{"local-root", "local-intermediate", "local-leaf"}[i]}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(lifetime), BasicConstraintsValid: true, IsCA: i < 2, KeyUsage: x509.KeyUsageDigitalSignature}
		if i < 2 {
			template.KeyUsage |= x509.KeyUsageCertSign
		} else {
			template.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
			template.IPAddresses = []net.IP{net.ParseIP("127.0.0.1")}
		}
		if i == 0 {
			issuer = template
			issuerKey = key
		}
		der, err := x509.CreateCertificate(rand.Reader, template, issuer, &key.PublicKey, issuerKey)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		switch i {
		case 0:
			root = der
		case 1:
			intermediate = der
		case 2:
			leaf = der
			leafKey = key
		}
		issuer, issuerKey = parsed, key
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/down":
			w.WriteHeader(503)
		case "/broken":
			w.Header().Set("Content-Length", "100")
			w.Write([]byte("short"))
		default:
			w.WriteHeader(204)
		}
	}))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{leaf, intermediate}, PrivateKey: leafKey}}}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server, writeCA(t, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: root})), now.Add(24 * time.Hour), now.Add(2 * time.Hour)
}

func TestVerifiedChainExpiryUsesBestCompletePath(t *testing.T) {
	base := time.Date(2026, 12, 11, 12, 0, 0, 0, time.FixedZone("offset", 3600))
	cert := func(hours int) *x509.Certificate {
		return &x509.Certificate{NotAfter: base.Add(time.Duration(hours) * time.Hour)}
	}
	for _, chains := range [][][]*x509.Certificate{
		{{cert(24), cert(2), cert(72)}, {cert(24), cert(10), cert(48)}},
		{{cert(24), cert(10), cert(48)}, {cert(24), cert(2), cert(72)}},
	} {
		got := verifiedChainExpiry(chains)
		if got == nil || !got.Equal(base.Add(10*time.Hour)) || got.Location() != time.UTC {
			t.Fatalf("best path horizon=%v", got)
		}
	}
	for _, chains := range [][][]*x509.Certificate{nil, {}, {{}}, {{nil}}, {{cert(24), nil}}, {{&x509.Certificate{}}}} {
		if got := verifiedChainExpiry(chains); got != nil {
			t.Fatalf("fabricated horizon: %v", got)
		}
	}
	got := verifiedChainExpiry([][]*x509.Certificate{{cert(24), cert(72), cert(1)}})
	if got == nil || !got.Equal(base.Add(time.Hour)) {
		t.Fatalf("trust anchor did not bound path: %v", got)
	}
}

func TestChainExpiryFindsIntermediateBeforeLeaf(t *testing.T) {
	server, ca, leafExpiry, chainExpiry := expiryChainServer(t)
	for _, tc := range []struct {
		path  string
		args  []string
		state string
		exit  int
	}{
		{"/ok", nil, "UP", 0},
		{"/ok", []string{"-cert-expiry", "3h"}, "UP", 0},
		{"/ok", []string{"-cert-chain-expiry", "3h"}, "EXPIRING", 1},
		{"/ok", []string{"-cert-chain-expiry", "30m"}, "UP", 0},
		{"/ok", []string{"-cert-chain-expiry", "3h", "-expect-header", "X-Health:healthy"}, "MISMATCH", 1},
		{"/down", []string{"-cert-chain-expiry", "3h"}, "DOWN", 1},
		{"/down", []string{"-cert-chain-expiry", "3h", "-expect-status", "503"}, "EXPIRING", 1},
		{"/broken", []string{"-cert-chain-expiry", "3h", "-expect-body", "healthy"}, "DOWN", 1},
	} {
		var out, diag bytes.Buffer
		args := append([]string{"-json", "-ca-file", ca}, tc.args...)
		code := run(append(args, server.URL+tc.path+"?token=private-marker"), &out, &diag)
		var got CheckResult
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if code != tc.exit || got.State != tc.state || got.TLSExpiresAt == nil || !got.TLSExpiresAt.Equal(leafExpiry) || got.TLSChainExpiresAt == nil || !got.TLSChainExpiresAt.Equal(chainExpiry) {
			t.Fatalf("%+v: exit=%d result=%+v stderr=%s", tc, code, got, &diag)
		}
		if strings.Contains(out.String()+diag.String(), "private-marker") {
			t.Fatal("private query leaked")
		}
	}
	for _, mode := range []string{"text", "prometheus", "snapshot"} {
		var out, diag bytes.Buffer
		args := []string{"-ca-file", ca, "-cert-chain-expiry", "3h"}
		path := filepath.Join(t.TempDir(), "uptime.prom")
		if mode == "prometheus" {
			args = append(args, "-prometheus")
		} else if mode == "snapshot" {
			args = append(args, "-prometheus-file", path)
		}
		if code := run(append(args, server.URL), &out, &diag); code != 1 {
			t.Fatalf("exit=%d stderr=%s", code, &diag)
		}
		data := out.Bytes()
		if mode == "snapshot" {
			var err error
			data, err = os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
		}
		want := "tls_chain_expires_at=" + chainExpiry.Format(time.RFC3339)
		if mode != "text" {
			want = `uptime_monitor_tls_chain_expiry_timestamp_seconds{target="` + server.URL + `",check_index="1"} ` + strconv.FormatInt(chainExpiry.Unix(), 10)
		}
		if !bytes.Contains(data, []byte(want)) {
			t.Fatalf("%s missing %s: %s", mode, want, data)
		}
	}
}

func TestChainExpiryUnknownAndNegativePreflight(t *testing.T) {
	var calls atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(204) }))
	defer plain.Close()
	var out, diag bytes.Buffer
	if code := run([]string{"-cert-chain-expiry", "-1s", plain.URL}, &out, &diag); code != 2 || calls.Load() != 0 || out.Len() != 0 {
		t.Fatalf("invalid policy: exit=%d requests=%d stdout=%s", code, calls.Load(), &out)
	}
	secure, _, _, _ := expiryChainServer(t)
	for _, target := range []string{plain.URL, secure.URL} {
		out.Reset()
		diag.Reset()
		want := 0
		if target == secure.URL {
			want = 1
		}
		if code := run([]string{"-json", "-cert-chain-expiry", "3h", target}, &out, &diag); code != want || strings.Contains(out.String(), "tls_chain_expires_at") {
			t.Fatalf("unverified metadata: exit=%d out=%s", code, &out)
		}
	}
	out.Reset()
	if err := writePrometheus(&out, []CheckResult{{URL: "https://example.test", State: "DOWN"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "\nuptime_monitor_tls_chain_expiry_timestamp_seconds{") {
		t.Fatal("fabricated chain metric")
	}
}

func TestChainExpiryPolicyBoundariesAndPrecedence(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	boundary := now.Add(time.Hour)
	later := boundary.Add(time.Nanosecond)
	for _, tc := range []struct {
		expiry *time.Time
		status int
		slow   bool
		want   string
	}{
		{&boundary, 200, false, "EXPIRING"}, {&later, 200, false, "UP"}, {nil, 200, false, "UP"}, {&boundary, 503, false, "DOWN"}, {&boundary, 200, true, "SLOW"},
	} {
		policy := checkPolicy{certChainExpiry: time.Hour}
		if tc.slow {
			policy.maxLatency = time.Nanosecond
		}
		got := policy.apply(CheckResult{Status: tc.status, TLSChainExpiresAt: tc.expiry, DurationMS: 1}, now)
		if got.State != tc.want {
			t.Fatalf("result=%+v want=%s", got, tc.want)
		}
	}
}
