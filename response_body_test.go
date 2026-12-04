package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func compressedBody(t *testing.T, text string) []byte {
	t.Helper()
	var data bytes.Buffer
	writer := gzip.NewWriter(&data)
	if _, err := io.WriteString(writer, text); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestExplicitGzipHeadersKeepBodyAssertionsWorking(t *testing.T) {
	data := compressedBody(t, `{"status":"healthy","detail":"private-response-marker"}`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept-Encoding") != "gzip" {
			t.Error("expected gzip request")
		}
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Type", "application/json")
		w.Write(data)
	}))
	defer server.Close()
	headers := requestHeadersFile(t, `{"Accept-Encoding":"gzip"}`)
	for _, explicit := range []bool{false, true} {
		args := []string{"-json", "-expect-body", "healthy", "-expect-json", `{"pointer":"/status","value":"healthy"}`}
		if explicit {
			args = append(args, "-request-headers", headers, "-expect-header", "Content-Encoding:gzip")
		}
		args = append(args, server.URL)
		var out, diag bytes.Buffer
		code := run(args, &out, &diag)
		var result CheckResult
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if code != 0 || result.State != "UP" || result.JSONMatches == nil || !*result.JSONMatches || result.BodyMatches == nil || !*result.BodyMatches {
			t.Fatalf("explicit=%v code=%d result=%+v diagnostics=%s", explicit, code, result, &diag)
		}
		if strings.Contains(out.String()+diag.String(), "private-response-marker") {
			t.Fatal("response content leaked")
		}
	}
}

func TestEncodedResponseErrorsRemainDownAndPrivate(t *testing.T) {
	valid := compressedBody(t, `{"status":"healthy"}`)
	corrupt := append([]byte(nil), valid...)
	corrupt[len(corrupt)-8] ^= 0xff
	for _, tc := range []struct {
		name, encoding string
		body           []byte
	}{
		{"bad header", "gzip", []byte("private-invalid-gzip-marker")},
		{"bad checksum", "gzip", corrupt},
		{"truncated", "gzip", valid[:len(valid)-5]},
		{"unsupported", "br", []byte(`{"status":"healthy"}`)},
		{"stacked", "gzip, gzip", valid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Encoding", tc.encoding)
				w.Write(tc.body)
			}))
			defer server.Close()
			headers := requestHeadersFile(t, `{"Accept-Encoding":"gzip"}`)
			var out, diag bytes.Buffer
			code := run([]string{"-request-headers", headers, "-expect-json", `{"pointer":"/status","value":"healthy"}`, "-json", server.URL}, &out, &diag)
			var result CheckResult
			if err := json.Unmarshal(out.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if code != 1 || result.State != "DOWN" || result.Status != 200 || result.Error != "response body read failed" || result.JSONMatches != nil {
				t.Fatalf("code=%d result=%+v diagnostics=%s", code, result, &diag)
			}
			if strings.Contains(out.String()+diag.String(), "private-invalid-gzip-marker") {
				t.Fatal("invalid response content leaked")
			}
		})
	}
}

func TestGzipLimitAppliesToDecodedBytes(t *testing.T) {
	for _, size := range []int{jsonBodyLimit, jsonBodyLimit + 1, 1024 * 1024} {
		// A valid JSON document, with whitespace filling the exact decoded size.
		plain := `{"status":"healthy"}`
		data := compressedBody(t, plain+strings.Repeat(" ", size-len(plain)))
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Encoding", "gzip")
			w.Write(data)
		}))
		headers := requestHeadersFile(t, `{"Accept-Encoding":"gzip"}`)
		var out, diag bytes.Buffer
		code := run([]string{"-request-headers", headers, "-expect-json", `{"pointer":"/status","value":"healthy"}`, "-json", server.URL}, &out, &diag)
		server.Close()
		want := 0
		state := "UP"
		if size > jsonBodyLimit {
			want = 1
			state = "MISMATCH"
		}
		var result CheckResult
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if code != want || result.State != state {
			t.Fatalf("decoded size=%d compressed=%d code=%d result=%+v", size, len(data), code, result)
		}
	}
	// Substring assertions deliberately inspect only the first 64 KiB.
	data := compressedBody(t, strings.Repeat("a", jsonBodyLimit)+"healthy")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Write(data)
	}))
	defer server.Close()
	headers := requestHeadersFile(t, `{"Accept-Encoding":"gzip"}`)
	var out, diag bytes.Buffer
	if code := run([]string{"-request-headers", headers, "-expect-body", "healthy", server.URL}, &out, &diag); code != 1 || !strings.Contains(out.String(), "MISMATCH") {
		t.Fatalf("matched beyond decoded prefix: code=%d out=%s", code, &out)
	}
}

func TestEncodedBodyWithoutAssertionsDoesNotRead(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	headers := requestHeadersFile(t, `{"Accept-Encoding":"gzip"}`)
	var out, diag bytes.Buffer
	if code := run([]string{"-request-headers", headers, "-timeout", "2s", server.URL}, &out, &diag); code != 0 {
		t.Fatalf("read body without assertions: code=%d out=%s diag=%s", code, &out, &diag)
	}
}

func TestGzipHeaderReadKeepsTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	headers := requestHeadersFile(t, `{"Accept-Encoding":"gzip"}`)
	var out, diag bytes.Buffer
	code := run([]string{"-request-headers", headers, "-timeout", "100ms", "-expect-body", "healthy", "-json", server.URL}, &out, &diag)
	var result CheckResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if code != 1 || result.Status != 200 || result.ErrorKind != "timeout" || result.Error != "response body read timed out" {
		t.Fatalf("code=%d result=%+v diag=%s", code, result, &diag)
	}
}

func TestGzipHeaderReadKeepsCancellation(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	headers := requestHeadersFile(t, `{"Accept-Encoding":"gzip"}`)
	var out, diag bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- runWithContext(ctx, []string{"-request-headers", headers, "-timeout", "30s", "-expect-body", "healthy", "-json", server.URL}, strings.NewReader(""), &out, &diag)
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("request did not start")
	}
	cancel()
	select {
	case code := <-done:
		var result CheckResult
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if code != 130 || result.ErrorKind != "canceled" || result.State != "DOWN" {
			t.Fatalf("code=%d result=%+v diag=%s", code, result, &diag)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("gzip header read ignored cancellation")
	}
}

func TestAssertionBodyEncodingVariants(t *testing.T) {
	for _, encoding := range []string{"", "identity", "IDENTITY", "GZip", " gzip "} {
		data := []byte("healthy")
		if strings.EqualFold(strings.TrimSpace(encoding), "gzip") {
			data = compressedBody(t, "healthy")
		}
		response := &http.Response{Header: http.Header{"Content-Encoding": []string{encoding}}, Body: io.NopCloser(bytes.NewReader(data))}
		body, err := readAssertionBody(response, jsonBodyLimit)
		response.Body.Close()
		if err != nil || string(body) != "healthy" {
			t.Fatalf("encoding=%q body=%q error=%v", encoding, body, err)
		}
	}
	response := &http.Response{Header: http.Header{"Content-Encoding": []string{"gzip", "gzip"}}, Body: io.NopCloser(strings.NewReader("healthy"))}
	defer response.Body.Close()
	if _, err := readAssertionBody(response, jsonBodyLimit); err == nil {
		t.Fatal("accepted repeated encodings")
	}
}
