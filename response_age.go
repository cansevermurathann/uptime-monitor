package main

import (
	"net/http"
	"strings"
)

// RFC 9111 section 1.2.2 permits saturation at 2^31 seconds. Saturate before
// accumulating more digits, so even arbitrarily long values cannot wrap.
const responseAgeLimit int64 = 1 << 31

// Observe a single, unambiguous final Age field, never a computed current age.
// Repeated or comma-merged fields are omitted conservatively; no raw value is
// reported, and missing/invalid metadata is not treated as a fresh response.
func responseAge(response *http.Response) *int64 {
	if response == nil {
		return nil
	}
	value := ""
	fields := 0
	for name, values := range response.Header {
		if !strings.EqualFold(name, "Age") {
			continue
		}
		for _, field := range values {
			fields++
			if fields > 1 {
				return nil
			}
			value = strings.Trim(field, " \t")
		}
	}
	if fields != 1 || value == "" {
		return nil
	}
	var seconds int64
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return nil
		}
		seconds = min(responseAgeLimit, seconds*10+int64(value[i]-'0'))
	}
	return &seconds
}
