package main

import (
	"bytes"
	"crypto/tls"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPrometheusTLSExpiryIsOptionalObservation(t *testing.T) {
	expiry := time.Unix(1800000000, 0).UTC()
	results := []CheckResult{
		{URL: "http://example.test", State: "UP", Status: 200},
		{URL: "https://example.test", State: "UP", Status: 200, TLSExpiresAt: &expiry},
		{URL: "https://untrusted.test", State: "DOWN", ErrorKind: "tls_verification"},
	}
	var out bytes.Buffer
	if err := writePrometheus(&out, results, expiry.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	var samples []string
	for _, line := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(line, "uptime_monitor_tls_expiry_timestamp_seconds{") {
			samples = append(samples, line)
		}
	}
	want := `uptime_monitor_tls_expiry_timestamp_seconds{target="https://example.test",check_index="2"} 1800000000`
	if len(samples) != 1 || samples[0] != want {
		t.Fatalf("expiry samples=%q", samples)
	}
}

func TestPrometheusTLSExpiryFromVerifiedLocalServer(t *testing.T) {
	certificate, bundle := testCertificate(t, false, false)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}}
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	ca := writeCA(t, bundle)
	expiry := server.Certificate().NotAfter.Unix()
	for _, tc := range []struct {
		name    string
		flags   []string
		code    int
		present bool
	}{
		{"trusted without expiry policy", []string{"-ca-file", ca}, 0, true},
		{"trusted renewal warning", []string{"-ca-file", ca, "-cert-expiry", "2h"}, 1, true},
		{"untrusted has no observed expiry", nil, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"-prometheus"}, tc.flags...)
			var out, diagnostics bytes.Buffer
			code := run(append(args, server.URL+"?token=private-query-marker"), &out, &diagnostics)
			var samples []string
			for _, line := range strings.Split(out.String(), "\n") {
				if strings.HasPrefix(line, "uptime_monitor_tls_expiry_timestamp_seconds{") {
					samples = append(samples, line)
				}
			}
			if code != tc.code || (len(samples) == 1) != tc.present {
				t.Fatalf("exit=%d expiry samples=%q diagnostics=%s", code, samples, &diagnostics)
			}
			if tc.present && !strings.HasSuffix(samples[0], fmt.Sprint(" ", expiry)) {
				t.Fatalf("expiry sample=%s want=%d", samples[0], expiry)
			}
			if strings.Contains(out.String()+diagnostics.String(), "private-query-marker") {
				t.Fatal("private query leaked")
			}
		})
	}
}
