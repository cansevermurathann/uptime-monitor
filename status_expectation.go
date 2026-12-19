package main

import (
	"errors"
	"strconv"
	"strings"
)

// Preserve the existing integer flag syntax while allowing one explicit set.
// An empty result represents the existing default: any final 2xx response.
func parseStatusExpectation(raw string) ([]int, error) {
	invalid := func() ([]int, error) {
		return nil, errors.New("expect-status requires 0 alone or a comma-separated list of HTTP statuses from 200 to 599 (at most 4096 bytes)")
	}
	if len(raw) == 0 || len(raw) > 4096 {
		return invalid()
	}
	fields := strings.Split(raw, ",")
	var statuses []int
	var seen [600]bool
	for _, field := range fields {
		code, err := strconv.ParseInt(strings.Trim(field, " \t"), 0, 32)
		if err != nil {
			return invalid()
		}
		if code == 0 && len(fields) == 1 {
			return nil, nil
		}
		if code < 200 || code > 599 {
			return invalid()
		}
		if !seen[code] {
			statuses = append(statuses, int(code))
			seen[code] = true
		}
	}
	return statuses, nil
}
