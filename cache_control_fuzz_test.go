package main

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
)

// Build a valid quoted extension argument independently of the parser. Control
// bytes that HTTP quoted strings forbid are replaced; quotes/backslashes are
// escaped. Commas, HTAB and obs-text remain inside the quoted value.
func cacheFuzzQuotedArgument(raw string) string {
	var out strings.Builder
	out.WriteByte('"')
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if (c < 32 && c != '\t') || c == 127 {
			c = '_'
		}
		if c == '"' || c == '\\' {
			out.WriteByte('\\')
		}
		out.WriteByte(c)
	}
	out.WriteByte('"')
	return out.String()
}

func FuzzCacheControlNoStore(f *testing.F) {
	for _, seed := range [][2]string{
		{"", ""},
		{"no-store", "private"},
		{"NO-STORE", "max-age=0"},
		{"extension=\"no-store\"", ""},
		{"private=\"a,b\"", "no-store"},
		{"extension=\"a\\\"b,c\"", "NO-STORE"},
		{"extension=\"a\\\\b\"", "no-store"},
		{"no-store", "no-store=1"},
		{"no-store, broken=", "private"},
		{"extension=\"unterminated", "no-store"},
		{"extension=\"cross", "field\", no-store"},
		{"\x00\r\n\t\x7f\x80\xff", "no-store"},
		{",,,", " \tNo-StOrE\t ,,"},
		{"extension=token, no-store", "extension=\"x,no-store\""},
	} {
		f.Add(seed[0], seed[1])
	}
	f.Fuzz(func(t *testing.T, first, second string) {
		// Bound both untrusted inputs and the generated grammar cases so CI can
		// mutate deeply without allocating a full configured header budget.
		if len(first) > 4096 || len(second) > 4096 {
			t.Skip()
		}
		headers := http.Header{
			"Cache-Control": {first},
			"cache-control": {second},
			"X-Unrelated":   {"no-store, broken="},
		}
		before := headers.Clone()
		got := cacheControlNoStore(headers)
		if !reflect.DeepEqual(headers, before) {
			t.Fatal("parser mutated response headers")
		}
		// Field order and spelling cannot change the assertion. Do not join
		// arbitrary invalid fields: an unterminated quote in one field must
		// not be repaired by a later field.
		for _, equivalent := range []http.Header{
			{"Cache-Control": {first, second}},
			{"cAcHe-CoNtRoL": {second, first}},
		} {
			if cacheControlNoStore(equivalent) != got {
				t.Fatal("case folding or repeated-field order changed the verdict")
			}
		}
		broken := headers.Clone()
		broken.Add("Cache-Control", "broken=")
		if cacheControlNoStore(broken) {
			t.Fatal("malformed later field produced a false pass")
		}
		if cacheControlNoStore(http.Header{"X-Unrelated": {first, second, "no-store"}}) {
			t.Fatal("unrelated fields satisfied the assertion")
		}

		// These cases have an independent expected verdict because their
		// structure is generated, rather than inferred by the parser itself.
		extension := "extension=" + cacheFuzzQuotedArgument(first+",no-store,"+second)
		if cacheControlNoStore(http.Header{"Cache-Control": {extension}}) {
			t.Fatal("quoted extension payload impersonated a directive")
		}
		if !cacheControlNoStore(http.Header{"Cache-Control": {" \t" + extension + "\t ", ",, No-StOrE, private,,", "max-age = 0"}}) {
			t.Fatal("valid quoted extension hid a real no-store directive")
		}
		if cacheControlNoStore(http.Header{"Cache-Control": {"no-store=" + cacheFuzzQuotedArgument(first)}}) {
			t.Fatal("no-store argument was accepted")
		}
		if cacheControlNoStore(http.Header{"Cache-Control": {"no-store", extension + ", broken="}}) {
			t.Fatal("a real directive masked malformed trailing syntax")
		}
		if cacheControlNoStore(nil) || !cacheControlNoStore(http.Header{"Cache-Control": {"no-store"}}) || cacheControlNoStore(headers) != got {
			t.Fatal("one response influenced another response")
		}
	})
}
