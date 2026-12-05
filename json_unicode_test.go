package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf16"
	"unicode/utf8"
)

func TestStrictJSONRejectsUnpairedSurrogates(t *testing.T) {
	for _, text := range []string{
		`"\ud800"`, `"\udbff"`, `"\udc00"`, `"\udfff"`,
		`"\ud800x"`, `"\ud800\u0041"`, `"\ud800\ud800"`, `"\udc00\ud800"`,
		`{"\ud800":"healthy"}`, `{"status":["ok","\udfff"]}`,
		`"\uD800\\uDC00"`, `"\ud800\n\udc00"`,
	} {
		if _, err := decodeStrictJSON([]byte(text)); err == nil {
			t.Fatalf("accepted unpaired surrogate: %s", text)
		}
	}
}

func TestStrictJSONKeepsValidUnicodeAndLiteralEscapes(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{`"\ud83d\ude80"`, "🚀"}, {`"\uD800\uDC00"`, "𐀀"}, {`"\uDBFF\uDFFF"`, "\U0010ffff"},
		{`"\ud7ff\ue000"`, "\ud7ff\ue000"}, {`"\ufffd"`, "�"}, {`"�"`, "�"},
		{`"\\ud800"`, `\ud800`}, {`"\\\"ud800"`, `\"ud800`}, {`"\/\b\f\n\r\t"`, "/\b\f\n\r\t"},
		{`"Murathan – Türkçe"`, "Murathan – Türkçe"},
	} {
		got, err := decodeStrictJSON([]byte(tc.raw))
		if err != nil || got != tc.want {
			t.Fatalf("raw=%s got=%q want=%q error=%v", tc.raw, got, tc.want, err)
		}
	}
	value, err := decodeStrictJSON([]byte(`{"\ud83d\ude80":"healthy","literal":"\\ud800"}`))
	if err != nil || value.(map[string]any)["🚀"] != "healthy" {
		t.Fatalf("valid member rejected: %v %v", value, err)
	}
}

func TestInvalidUnicodeConfigurationPreventsRequests(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer server.Close()
	file := requestHeadersFile(t, `{"Authorization":"Bearer private-marker-\ud800"}`)
	for _, args := range [][]string{
		{"-request-headers", file, server.URL},
		{"-expect-json", `{"pointer":"/status","value":"private-marker-\ud800"}`, server.URL},
		{"-expect-json", `{"pointer":"/private-marker-\udc00","value":"healthy"}`, server.URL},
	} {
		var out, diag bytes.Buffer
		if code := run(args, &out, &diag); code != 2 || out.Len() != 0 || diag.Len() == 0 {
			t.Fatalf("code=%d out=%s diagnostics=%s", code, &out, &diag)
		}
		if strings.Contains(diag.String(), "private-marker") {
			t.Fatal("configuration leaked")
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("sent %d requests with malformed configuration", hits.Load())
	}
}

func TestUnpairedSurrogateCannotMatchReplacementCharacter(t *testing.T) {
	for _, document := range []string{`{"status":"\ud800"}`, `{"status":"healthy","unused":"\udfff"}`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(document)) }))
		expected := "�"
		if strings.Contains(document, "healthy") {
			expected = "healthy"
		}
		var out, diag bytes.Buffer
		raw := `{"pointer":"/status","value":"` + expected + `"}`
		code := run([]string{"-expect-json", raw, "-json", server.URL}, &out, &diag)
		server.Close()
		var result CheckResult
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if code != 1 || result.State != "MISMATCH" || result.JSONMatches == nil || *result.JSONMatches {
			t.Fatalf("code=%d result=%+v", code, result)
		}
	}
}

func FuzzStrictJSONSurrogatePairs(f *testing.F) {
	for _, pair := range [][2]uint16{{0xd800, 0xdc00}, {0xdbff, 0xdfff}, {0xd7ff, 0xe000}, {0xd800, 0x0041}, {0xdc00, 0xd800}, {0x005c, 0x0022}} {
		f.Add(pair[0], pair[1])
	}
	f.Fuzz(func(t *testing.T, first, second uint16) {
		raw := fmt.Sprintf(`"\u%04x\u%04x"`, first, second)
		got, err := decodeStrictJSON([]byte(raw))
		highLow := first >= 0xd800 && first <= 0xdbff && second >= 0xdc00 && second <= 0xdfff
		ordinary := !(first >= 0xd800 && first <= 0xdfff) && !(second >= 0xd800 && second <= 0xdfff)
		if !highLow && !ordinary {
			if err == nil {
				t.Fatalf("accepted unpaired sequence: %s", raw)
			}
			return
		}
		want := string(utf16.Decode([]uint16{first, second}))
		if err != nil || got != want {
			t.Fatalf("raw=%s got=%q want=%q error=%v", raw, got, want, err)
		}
	})
}

func FuzzStrictJSONStringRoundTrip(f *testing.F) {
	for _, text := range []string{"", "Murathan – Türkçe", "🚀", `\ud800`, `\"`, "�", "\x00\n\t"} {
		f.Add(text)
	}
	f.Fuzz(func(t *testing.T, text string) {
		if len(text) > 8192 || !utf8.ValidString(text) {
			return
		}
		raw, err := json.Marshal(text)
		if err != nil {
			t.Fatal(err)
		}
		got, err := decodeStrictJSON(raw)
		if err != nil || got != text {
			t.Fatalf("valid Unicode round trip failed: error=%v", err)
		}
	})
}
