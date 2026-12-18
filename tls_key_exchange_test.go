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
	"sync/atomic"
	"testing"
	"time"
)

func TestObservedTLSKeyExchangeRequiresVerifiedCompletedNonzeroState(t *testing.T) {
	verified := [][]*x509.Certificate{{{}}}
	for _, tc := range []struct {
		name  string
		state *tls.ConnectionState
		want  string
	}{
		{name: "nil"},
		{name: "empty", state: &tls.ConnectionState{}},
		{name: "unverified", state: &tls.ConnectionState{HandshakeComplete: true, CurveID: tls.X25519MLKEM768}},
		{name: "incomplete", state: &tls.ConnectionState{VerifiedChains: verified, CurveID: tls.X25519MLKEM768}},
		{name: "zero omitted", state: &tls.ConnectionState{HandshakeComplete: true, VerifiedChains: verified}},
		{name: "hybrid", state: &tls.ConnectionState{HandshakeComplete: true, VerifiedChains: verified, CurveID: tls.X25519MLKEM768}, want: "X25519MLKEM768"},
		{name: "classical", state: &tls.ConnectionState{HandshakeComplete: true, VerifiedChains: verified, CurveID: tls.CurveP384}, want: tls.CurveP384.String()},
		{name: "future bounded ID", state: &tls.ConnectionState{HandshakeComplete: true, VerifiedChains: verified, CurveID: tls.CurveID(65535)}, want: tls.CurveID(65535).String()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := observedTLSKeyExchange(tc.state); got != tc.want {
				t.Fatalf("got=%q want=%q", got, tc.want)
			}
		})
	}
}

func TestTLSKeyExchangeRealNegotiationAndOutputModes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version uint16
		group   tls.CurveID
	}{
		{"TLS12 classical", tls.VersionTLS12, tls.CurveP384},
		{"TLS13 classical", tls.VersionTLS13, tls.CurveP384},
		{"TLS13 hybrid", tls.VersionTLS13, tls.X25519MLKEM768},
	} {
		t.Run(tc.name, func(t *testing.T) {
			certificate, bundle := testCertificate(t, false, false)
			var observed atomic.Uint32
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				observed.Store(uint32(r.TLS.CurveID))
				switch r.URL.Path {
				case "/down":
					w.WriteHeader(503)
				case "/broken":
					w.Header().Set("Content-Length", "100")
					w.WriteHeader(200)
					io.WriteString(w, "short")
				default:
					w.WriteHeader(204)
				}
			}))
			server.Config.ErrorLog = log.New(io.Discard, "", 0)
			// Pin only the local test server; production clients retain Go defaults.
			server.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tc.version, MaxVersion: tc.version, CurvePreferences: []tls.CurveID{tc.group}}
			server.StartTLS()
			defer server.Close()
			ca := writeCA(t, bundle)
			for _, path := range []string{"/up", "/down", "/broken"} {
				for _, mode := range []string{"json", "text", "prometheus", "snapshot"} {
					t.Run(path+"/"+mode, func(t *testing.T) {
						var out, diag bytes.Buffer
						args := []string{"-proxy-mode", "direct", "-ca-file", ca, "-concurrency", "2"}
						snapshot := filepath.Join(t.TempDir(), "uptime.prom")
						switch mode {
						case "json":
							args = append(args, "-json")
						case "prometheus":
							args = append(args, "-prometheus")
						case "snapshot":
							args = append(args, "-prometheus-file", snapshot)
						}
						if path == "/broken" {
							args = append(args, "-expect-body", "healthy")
						}
						args = append(args, server.URL+path+"?token=private-first", server.URL+path+"?token=private-second#private-fragment")
						code := run(args, &out, &diag)
						wantCode := 0
						if path != "/up" {
							wantCode = 1
						}
						if code != wantCode || tls.CurveID(observed.Load()) != tc.group {
							t.Fatalf("exit=%d observed=%d stderr=%s", code, observed.Load(), &diag)
						}
						data := out.Bytes()
						if mode == "snapshot" {
							var err error
							data, err = os.ReadFile(snapshot)
							if err != nil {
								t.Fatal(err)
							}
							if out.Len() != 0 {
								t.Fatal("snapshot leaked stdout")
							}
						}
						if bytes.Contains(data, []byte("private-")) || strings.Contains(diag.String(), "private-") {
							t.Fatal("private query leaked")
						}
						switch mode {
						case "json":
							decoder := json.NewDecoder(bytes.NewReader(data))
							for i := 1; i <= 2; i++ {
								var result CheckResult
								if err := decoder.Decode(&result); err != nil {
									t.Fatal(err)
								}
								if result.TLSKeyExchange != tc.group.String() || result.CheckIndex != i || result.TLSVersion != tls.VersionName(tc.version) {
									t.Fatalf("unexpected observation: %+v", result)
								}
							}
						case "text":
							if strings.Count(string(data), ` tls_key_exchange="`+tc.group.String()+`"`) != 2 {
								t.Fatalf("missing text observations: %s", data)
							}
						default:
							if strings.Count(string(data), "\nuptime_monitor_tls_key_exchange_info{") != 2 || !strings.Contains(string(data), `check_index="1",key_exchange="`+tc.group.String()+`"} 1`) || !strings.Contains(string(data), `check_index="2",key_exchange="`+tc.group.String()+`"} 1`) {
								t.Fatalf("missing metric observations: %s", data)
							}
						}
					})
				}
			}
			transport, err := newTransport(ca, "", "")
			if err != nil {
				t.Fatal(err)
			}
			defer transport.CloseIdleConnections()
			if len(transport.TLSClientConfig.CurvePreferences) != 0 {
				t.Fatal("production transport pins key exchange groups")
			}
		})
	}
}

func TestTLSKeyExchangeAbsentOnHTTPUntrustedAndCanceledChecks(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer plain.Close()
	secure, _ := tlsInfoServer(t, tls.VersionTLS13)
	for _, target := range []string{plain.URL, secure.URL} {
		for _, mode := range []string{"-json", "-prometheus"} {
			var out, diag bytes.Buffer
			code := run([]string{mode, "-proxy-mode", "direct", target}, &out, &diag)
			want := 0
			if target == secure.URL {
				want = 1
			}
			if code != want {
				t.Fatalf("exit=%d stderr=%s", code, &diag)
			}
			if strings.Contains(out.String(), `"tls_key_exchange"`) || strings.Contains(out.String(), "\nuptime_monitor_tls_key_exchange_info{") {
				t.Fatalf("fabricated key exchange: %s", &out)
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, diag bytes.Buffer
	if code := runWithContext(ctx, []string{"-json", plain.URL}, strings.NewReader(""), &out, &diag); code != 130 || strings.Contains(out.String(), `"tls_key_exchange"`) {
		t.Fatalf("cancel exit=%d out=%s", code, &out)
	}
	client := &http.Client{Transport: errorTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 204, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("")), TLS: &tls.ConnectionState{HandshakeComplete: true, Version: tls.VersionTLS13, CurveID: tls.X25519MLKEM768, PeerCertificates: []*x509.Certificate{{NotAfter: time.Now().Add(time.Hour)}}}}, nil
	})}
	result := check(context.Background(), client, "https://example.test", http.MethodGet, "", nil, nil)
	if result.TLSKeyExchange != "" {
		t.Fatal("unverified injected state published a group")
	}
}

func TestTLSKeyExchangeMetricEscapingAndWriteErrors(t *testing.T) {
	results := []CheckResult{{URL: "https://example.test/\"", TLSKeyExchange: "group\n\\\""}, {URL: "http://example.test"}, {URL: "https://example.test", TLSKeyExchange: "X25519MLKEM768"}}
	var out bytes.Buffer
	if err := writeTLSKeyExchangeInfo(&out, results); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "\nuptime_monitor_tls_key_exchange_info{") != 2 || strings.Contains(out.String(), `check_index="2"`) || !strings.Contains(out.String(), `key_exchange="group\n\\\""} 1`) {
		t.Fatalf("metric escaping/index: %s", &out)
	}
	for _, limit := range []int{1, 2, 3} {
		if err := writeTLSKeyExchangeInfo(&metricFailWriter{limit: limit}, results); err == nil {
			t.Fatalf("ignored output failure at %d", limit)
		}
	}
}
