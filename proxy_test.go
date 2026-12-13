package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// net/http caches environment proxy settings. Isolate each case in a fresh
// process instead of relying on test order or mutating the parent environment.
func TestProxyRouting(t *testing.T) {
	for _, tc := range []struct {
		name, mode                          string
		https, bypass, trust                bool
		status, code, proxyHits, targetHits int
	}{
		{name: "default uses HTTP proxy", status: 503, code: 1, proxyHits: 1},
		{name: "explicit environment uses HTTP proxy", mode: "environment", status: 503, code: 1, proxyHits: 1},
		{name: "direct bypasses HTTP proxy", mode: "direct", status: 204, targetHits: 1},
		{name: "environment honors NO_PROXY", mode: "environment", bypass: true, status: 204, targetHits: 1},
		{name: "environment uses HTTPS CONNECT proxy", mode: "environment", https: true, trust: true, code: 1, proxyHits: 1},
		{name: "direct bypasses HTTPS proxy", mode: "direct", https: true, trust: true, status: 204, targetHits: 1},
		{name: "direct retains TLS verification", mode: "direct", https: true, code: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var targetHits, proxyHits atomic.Int32
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				targetHits.Add(1)
				if r.URL.Path != "/health" || r.URL.Query().Get("token") != "target-private-marker" {
					t.Error("target request changed")
				}
				w.WriteHeader(http.StatusNoContent)
			})
			target := httptest.NewUnstartedServer(handler)
			target.Config.ErrorLog = nil
			if tc.https {
				target.StartTLS()
			} else {
				target.Start()
			}
			defer target.Close()
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				proxyHits.Add(1)
				if tc.https && r.Method != http.MethodConnect {
					t.Error("HTTPS did not use CONNECT")
				}
				if !tc.https && (!r.URL.IsAbs() || r.URL.Host != "example.com") {
					t.Error("HTTP did not use absolute proxy request")
				}
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			defer proxy.Close()
			proxyURL, _ := url.Parse(proxy.URL)
			proxyURL.User = url.UserPassword("operator", "proxy-private-marker")
			scheme, addr := "http", "example.com:80"
			if tc.https {
				scheme, addr = "https", "example.com:443"
			}
			args := []string{"-json", "-timeout", "2s"}
			if tc.mode != "" {
				args = append(args, "-proxy-mode", tc.mode)
			}
			args = append(args, scheme+"://example.com/health?token=target-private-marker#fragment-private-marker")
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			binary, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			command := exec.CommandContext(ctx, binary, "-test.run=^TestProxyRoutingChild$", "--")
			command.Args = append(command.Args, args...)
			// Exclude all inherited proxy forms, including CGI request detection.
			for _, entry := range os.Environ() {
				key, _, _ := strings.Cut(entry, "=")
				switch strings.ToUpper(key) {
				case "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY", "REQUEST_METHOD", "UPTIME_PROXY_CHILD", "UPTIME_PROXY_ADDRESS", "UPTIME_TARGET_ADDRESS", "UPTIME_TARGET_DIAL", "UPTIME_TEST_CA":
					continue
				}
				command.Env = append(command.Env, entry)
			}
			command.Env = append(command.Env, "UPTIME_PROXY_CHILD=1", "HTTP_PROXY="+proxyURL.String(), "HTTPS_PROXY="+proxyURL.String(), "UPTIME_PROXY_ADDRESS="+proxy.Listener.Addr().String(), "UPTIME_TARGET_ADDRESS="+addr, "UPTIME_TARGET_DIAL="+target.Listener.Addr().String())
			if tc.bypass {
				command.Env = append(command.Env, "NO_PROXY=example.com")
			}
			if tc.https && tc.trust {
				command.Env = append(command.Env, "UPTIME_TEST_CA="+string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: target.Certificate().Raw})))
			}
			var out, diagnostics bytes.Buffer
			command.Stdout, command.Stderr = &out, &diagnostics
			err = command.Run()
			code := 0
			if err != nil {
				var exit *exec.ExitError
				if !errors.As(err, &exit) {
					t.Fatal(err)
				}
				code = exit.ExitCode()
			}
			var got CheckResult
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatalf("decode: %v output=%s diagnostics=%s", err, &out, &diagnostics)
			}
			if code != tc.code || got.Status != tc.status || int(proxyHits.Load()) != tc.proxyHits || int(targetHits.Load()) != tc.targetHits {
				t.Fatalf("code=%d status=%d proxy=%d target=%d output=%s diagnostics=%s", code, got.Status, proxyHits.Load(), targetHits.Load(), &out, &diagnostics)
			}
			if tc.https && !tc.trust && got.ErrorKind != "tls_verification" {
				t.Fatalf("TLS verification bypassed: %+v", got)
			}
			for _, private := range []string{"target-private-marker", "fragment-private-marker", "proxy-private-marker", "operator"} {
				if strings.Contains(out.String()+diagnostics.String(), private) {
					t.Fatalf("private marker leaked: %s", private)
				}
			}
		})
	}
}

func TestProxyRoutingChild(t *testing.T) {
	if os.Getenv("UPTIME_PROXY_CHILD") != "1" {
		return
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	// Keep all traffic local, including direct mode's synthetic public hostname.
	// An unexpected address fails rather than reaching the public network.
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address == os.Getenv("UPTIME_TARGET_ADDRESS") {
			address = os.Getenv("UPTIME_TARGET_DIAL")
		} else if address != os.Getenv("UPTIME_PROXY_ADDRESS") {
			return nil, errors.New("unexpected test dial")
		}
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}
	roots := x509.NewCertPool()
	if data := os.Getenv("UPTIME_TEST_CA"); data != "" && !roots.AppendCertsFromPEM([]byte(data)) {
		t.Fatal("invalid test CA")
	}
	transport.TLSClientConfig = &tls.Config{RootCAs: roots}
	http.DefaultTransport = transport
	for i, arg := range os.Args {
		if arg == "--" {
			os.Exit(run(os.Args[i+1:], os.Stdout, os.Stderr))
		}
	}
	t.Fatal("missing child CLI arguments")
}

func TestInvalidProxyModeBeforeNetworkOrFileRead(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer server.Close()
	for _, mode := range []string{"", "DIRECT", "http://private-proxy-marker:8080", "unknown"} {
		var out, diagnostics bytes.Buffer
		code := run([]string{"-proxy-mode", mode, "-file", "missing-targets-file", server.URL}, &out, &diagnostics)
		if code != 2 || out.Len() != 0 || diagnostics.String() != "proxy-mode must be environment or direct\n" {
			t.Fatalf("mode rejected incorrectly: code=%d output=%s diagnostics=%s", code, &out, &diagnostics)
		}
	}
	if hits.Load() != 0 {
		t.Fatal("invalid routing configuration made a network request")
	}
}

func TestDirectProxyModeDoesNotMutateDefaultTransport(t *testing.T) {
	original := http.DefaultTransport.(*http.Transport)
	before := original.Proxy
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.WriteHeader(204) }))
	defer server.Close()
	var diagnostics bytes.Buffer
	if code := run([]string{"-proxy-mode", "direct", server.URL}, io.Discard, &diagnostics); code != 0 {
		t.Fatalf("code=%d diagnostics=%s", code, &diagnostics)
	}
	if hits.Load() != 1 || original != http.DefaultTransport || before == nil || original.Proxy == nil {
		t.Fatal("invocation changed the default proxy transport")
	}
}
