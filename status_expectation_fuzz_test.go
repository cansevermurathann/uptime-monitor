package main

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestStatusExpectationExactByteBoundary(t *testing.T) {
	raw := strings.Repeat(" ", 4096-len("200")) + "200"
	statuses, err := parseStatusExpectation(raw)
	if err != nil || !slices.Equal(statuses, []int{200}) {
		t.Fatal("valid configuration at the byte limit was rejected")
	}
	statuses, err = parseStatusExpectation(raw + " ")
	if err == nil || statuses != nil {
		t.Fatal("configuration above the byte limit was accepted")
	}
}

func FuzzStatusExpectation(f *testing.F) {
	for _, seed := range []string{
		"0", "+0", "-0", "200", "599", "200,204", "204,200,204",
		" 200 ,\t204 ", "0xCC", "+200,0xCC,0310", "2_00,204",
		"", " ", ",", "200,", "200,,204", "0,200", "200,0",
		"199", "600", "-200", "200-204", "2xx", "200;204",
		"200\n,204", "200,\x00", "200,\xff", "２００,204",
		"9223372036854775808", "private-synthetic-status",
		strings.Repeat(" ", 4093) + "200", strings.Repeat("2", 4097),
	} {
		f.Add(seed)
	}
	var all []string
	for code := 200; code <= 599; code++ {
		all = append(all, strconv.Itoa(code))
	}
	f.Add(strings.Join(all, ","))
	_, invalid := parseStatusExpectation("")
	if invalid == nil {
		f.Fatal("empty status input must be rejected")
	}
	diagnostic := invalid.Error()
	f.Fuzz(func(t *testing.T, raw string) {
		statuses, err := parseStatusExpectation(raw)
		if err != nil {
			if statuses != nil {
				t.Fatal("rejected input returned a partial status set")
			}
			if err.Error() != diagnostic {
				t.Fatal("rejected input changed the fixed diagnostic")
			}
			return
		}
		if len(raw) == 0 || len(raw) > 4096 || len(statuses) > 400 {
			t.Fatal("accepted an empty or unbounded configuration")
		}
		if len(statuses) == 0 {
			// A default-rule token cannot be combined with an explicit status.
			if _, err := parseStatusExpectation(raw + ",200"); err == nil {
				t.Fatal("default token was accepted inside an explicit set")
			}
			return
		}
		seen := make(map[int]bool, len(statuses))
		parts := make([]string, len(statuses))
		for i, code := range statuses {
			if code < 200 || code > 599 || seen[code] {
				t.Fatal("accepted an out-of-range or duplicate status")
			}
			seen[code] = true
			parts[i] = strconv.Itoa(code)
		}
		canonical := strings.Join(parts, ",")
		// These transformations change syntax but not the selected status set.
		// The canonical maximum is 1599 bytes; both expansions fit the budget.
		for _, equivalent := range []string{
			canonical,
			canonical + "," + canonical,
			" \t" + strings.ReplaceAll(canonical, ",", " ,\t") + " \t",
		} {
			again, err := parseStatusExpectation(equivalent)
			if err != nil || !slices.Equal(statuses, again) {
				t.Fatal("canonical, duplicate or whitespace form changed status semantics")
			}
		}
		// Results from separate invocations must not share mutable storage.
		original := slices.Clone(statuses)
		again, err := parseStatusExpectation(canonical)
		if err != nil {
			t.Fatal("canonical input was rejected")
		}
		statuses[0] = -1
		if !slices.Equal(again, original) {
			t.Fatal("one parse mutated another invocation's result")
		}
	})
}
