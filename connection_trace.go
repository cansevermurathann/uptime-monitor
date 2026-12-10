package main

import (
	"net/http/httptrace"
	"sync"
)

// Hooks may run concurrently and even after Do returns. Each check owns its
// observation; snapshots copy the value rather than exposing mutable state.
// Redirects/retries can acquire multiple connections: retain the latest hook.
type connectionObservation struct {
	mu       sync.Mutex
	observed bool
	reused   bool
}

func (o *connectionObservation) gotConn(info httptrace.GotConnInfo) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.observed = true
	o.reused = info.Reused
}

func (o *connectionObservation) snapshot() *bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.observed {
		return nil
	}
	value := o.reused
	return &value
}
