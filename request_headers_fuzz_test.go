package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestRequestHeadersParserByteBoundary(t *testing.T) {
	prefix, suffix := `{"X-Token":"`, `"}`
	exact := []byte(prefix + strings.Repeat("a", maxRequestHeadersBytes-len(prefix)-len(suffix)) + suffix)
	if len(exact) != 65536 {
		t.Fatal("incorrect boundary fixture")
	}
	parsed, err := parseRequestHeaders(exact)
	if err != nil || len(parsed.Get("X-Token")) != 65536-len(prefix)-len(suffix) {
		t.Fatal("exact 64 KiB configuration rejected")
	}
	loaded, err := loadRequestHeaders(requestHeadersFile(t, string(exact)))
	if err != nil || !reflect.DeepEqual(parsed, loaded) {
		t.Fatal("file and in-memory validation diverged")
	}
	if headers, err := parseRequestHeaders(append(exact, ' ')); err == nil || headers != nil || err.Error() != "request-headers file must be readable and at most 64 KiB" {
		t.Fatal("oversized configuration accepted or diagnostic changed")
	}
}

func FuzzRequestHeaders(f *testing.F) {
	for _, seed := range []string{
		`{"Authorization":"Bearer synthetic-token","X-Correlation-Id":"demo"}`,
		`{"User-Agent":"","Accept":"application/json","X-Note":" tab\tvalue "}`,
		`{"X-Note":"Unicode \u00e9\ud83d\ude00"}`,
		`{"Authorization":"a","authorization":"b"}`,
		`{"X-Test":"a","X-\u0054est":"b"}`,
		`{"Host":"other.test"}`, `{"TE":"trailers"}`, `{"Proxy-Authorization":"synthetic"}`,
		`{"X-Test":"value\r\nInjected: value"}`, `{"X-Test":"\u0000"}`, `{"X-Test":"\u007f"}`,
		`{"X-Test":"\ud800"}`, "{\"X-Test\":\"\xff\"}",
		`{}`, `[]`, `null`, `{"X-Test":123}`, `{"X-Test":["value"]}`, `{"X-Test":"a"} {}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		headers, err := parseRequestHeaders(data)
		if err != nil {
			if headers != nil {
				t.Fatal("rejected input returned partial headers")
			}
			// Exact allowlist prevents paths, raw inputs and secret values from being
			// incorporated into diagnostics, regardless of how the input was mutated.
			switch err.Error() {
			case "request-headers file must be readable and at most 64 KiB",
				"request-headers requires a nonempty JSON object with unique field names and string values",
				"request-headers contains an invalid, reserved, or duplicate field",
				"request-headers contains an invalid field value":
			default:
				t.Fatal("parser returned a non-fixed diagnostic")
			}
			return
		}
		if len(data) > 65536 || len(headers) == 0 {
			t.Fatal("accepted an unbounded or empty configuration")
		}
		// Check reserved fields independently of the production rejection helper.
		forbidden := map[string]bool{"host": true, "content-length": true, "transfer-encoding": true, "connection": true, "trailer": true, "proxy-authorization": true, "proxy-connection": true, "keep-alive": true, "upgrade": true, "te": true}
		canonical := make(map[string]string, len(headers))
		for name, values := range headers {
			if forbidden[strings.ToLower(name)] || len(values) != 1 || name != http.CanonicalHeaderKey(name) {
				t.Fatal("accepted reserved, duplicate or noncanonical field")
			}
			canonical[name] = values[0]
		}
		// Ask the standard HTTP writer and parser to validate the actual wire
		// representation. This is independent of our field-name/value validators.
		request, err := http.NewRequest(http.MethodGet, "http://service.test/health", nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Header = headers.Clone()
		var wire bytes.Buffer
		if err := request.Write(&wire); err != nil {
			t.Fatal("accepted headers cannot be serialized as HTTP")
		}
		decoded, err := http.ReadRequest(bufio.NewReader(&wire))
		if err != nil {
			t.Fatal("accepted headers cannot be parsed as HTTP")
		}
		decoded.Body.Close()
		for name, value := range canonical {
			if decoded.Header.Get(name) != strings.Trim(value, " \t") {
				t.Fatal("HTTP round trip changed a configured field value")
			}
		}
		// Canonical re-encoding should preserve the accepted map. In particular,
		// escapes and field casing must not introduce a second interpretation.
		encoded, err := json.Marshal(canonical)
		if err != nil {
			t.Fatal(err)
		}
		// Canonical JSON can expand escape sequences beyond the original byte
		// budget. Only compare when the re-encoded configuration fits that budget.
		if len(encoded) <= 65536 {
			again, err := parseRequestHeaders(encoded)
			if err != nil || !reflect.DeepEqual(headers, again) {
				t.Fatal("canonical JSON changed accepted headers")
			}
		}
	})
}
