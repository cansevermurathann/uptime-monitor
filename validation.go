package main

import (
	"encoding/json"
	"io"
)

// A separate report cannot be mistaken for a per-target observation. Count
// only; do not echo URLs, origins, file paths, headers or TLS configuration.
func writeConfigurationValidation(out io.Writer, targetCount int) error {
	return json.NewEncoder(out).Encode(struct {
		Valid       bool `json:"valid"`
		TargetCount int  `json:"target_count"`
	}{Valid: true, TargetCount: targetCount})
}
