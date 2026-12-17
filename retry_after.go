package main

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Observe one unambiguous backoff hint on the final 429/503 response. It is
// metadata only: never sleep or retry, and never expose the raw header value.
func responseRetryAfter(response *http.Response, observedAt time.Time) *int64 {
	if response == nil || (response.StatusCode != http.StatusTooManyRequests && response.StatusCode != http.StatusServiceUnavailable) {
		return nil
	}
	values := response.Header.Values("Retry-After")
	if len(values) != 1 {
		return nil
	}
	value := strings.Trim(values[0], " \t")
	if value == "" {
		return nil
	}
	digits := true
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			digits = false
			break
		}
	}
	var seconds int64
	if digits {
		parsed, err := strconv.ParseUint(value, 10, 63)
		if err != nil {
			return nil
		}
		seconds = int64(parsed)
	} else {
		date, err := http.ParseTime(value)
		if err != nil {
			return nil
		}
		// HTTP dates have whole-second precision. Unix-second subtraction rounds
		// future subsecond waits upward without time.Duration overflow for distant
		// dates; past dates report an already-elapsed wait (zero).
		seconds = max(int64(0), date.Unix()-observedAt.Unix())
	}
	return &seconds
}
