// Package ratelimit provides a process local fixed window counter. The service
// runs as a single instance, so a per-process limiter is the whole limit: no
// Redis, no cross-replica coordination. It only protects the GPU from a runaway
// client, it is not a billing mechanism.
package ratelimit

import (
	"context"
	"sync"
	"time"
)

// Limiter counts requests per key inside a window.
type Limiter interface {
	// Allow increments the counter and reports whether the key is still within
	// the limit. It returns the remaining allowance.
	Allow(ctx context.Context, key string, limit int, window time.Duration) (bool, int, error)
	Close() error
}

// Memory is a process local limiter: the effective limit is per instance, which
// is exactly what a single process deployment needs.
type Memory struct {
	mu      sync.Mutex
	buckets map[string]*memoryBucket
	now     func() time.Time
}

type memoryBucket struct {
	count     int
	expiresAt time.Time
}

// NewMemory returns an in-memory limiter.
func NewMemory() *Memory {
	return &Memory{buckets: map[string]*memoryBucket{}, now: time.Now}
}

// Allow implements Limiter.
func (m *Memory) Allow(_ context.Context, key string, limit int, window time.Duration) (bool, int, error) {
	if limit <= 0 {
		return true, 0, nil
	}
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.buckets[key]
	if !ok || now.After(b.expiresAt) {
		b = &memoryBucket{count: 0, expiresAt: now.Add(window)}
		m.buckets[key] = b
	}
	b.count++
	// Opportunistic cleanup keeps the map from growing without bound.
	if len(m.buckets) > 10000 {
		for k, v := range m.buckets {
			if now.After(v.expiresAt) {
				delete(m.buckets, k)
			}
		}
	}
	remaining := limit - b.count
	if remaining < 0 {
		remaining = 0
	}
	return b.count <= limit, remaining, nil
}

// Close implements Limiter.
func (m *Memory) Close() error { return nil }
