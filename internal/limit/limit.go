// Package limit counts how often something is done, to stop it being done too often.
package limit

import (
	"slices"
	"sync"
	"time"
)

// Window allows Max of something in any stretch of For, to each key by itself. It's forgotten when the server stops.
type Window[K comparable] struct {
	Max int
	For time.Duration

	mu    sync.Mutex
	times map[K][]time.Time
}

// Take uses one up, if there's one left.
func (w *Window[K]) Take(key K) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for k, times := range w.times {
		times = slices.DeleteFunc(times, func(at time.Time) bool { return time.Since(at) > w.For })
		if w.times[k] = times; len(times) == 0 {
			delete(w.times, k)
		}
	}
	if len(w.times[key]) >= w.Max {
		return false
	}
	if w.times == nil {
		w.times = map[K][]time.Time{}
	}
	w.times[key] = append(w.times[key], time.Now())
	return true
}

// Forget gives a key all of them back.
func (w *Window[K]) Forget(key K) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.times, key)
}
