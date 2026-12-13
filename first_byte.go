package main

import (
	"sync"
	"time"
)

// One check can observe multiple round trips (redirects or transport retries).
// Keep its earliest observed response byte. Trace hooks can overlap and outlive
// Do: copy only observations recorded by the request-outcome time.
type firstByteObservation struct {
	mu       sync.Mutex
	observed bool
	elapsed  time.Duration
}

func (o *firstByteObservation) observe(elapsed time.Duration) {
	if elapsed < 0 {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.observed || elapsed < o.elapsed {
		o.observed = true
		o.elapsed = elapsed
	}
}

func (o *firstByteObservation) snapshot(outcome time.Duration) *float64 {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.observed || o.elapsed > outcome {
		return nil
	}
	value := float64(o.elapsed) / float64(time.Millisecond)
	return &value
}
