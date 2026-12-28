// Package cooldown remembers recent failures, so repeated page views do not
// repeat slow provider requests.
package cooldown

import (
	"maps"
	"sync"
	"time"
)

const maxEntries = 4096

type Set struct {
	ttl   time.Duration
	mu    sync.Mutex
	until map[string]time.Time
}

func New(ttl time.Duration) *Set {
	return &Set{ttl: ttl, until: make(map[string]time.Time)}
}

func (s *Set) Active(key string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return now.Before(s.until[key])
}

func (s *Set) Start(key string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.until) >= maxEntries {
		maps.DeleteFunc(s.until, func(_ string, until time.Time) bool { return !now.Before(until) })
	}
	if len(s.until) < maxEntries {
		s.until[key] = now.Add(s.ttl)
	}
}
