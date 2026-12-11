package ratelimit

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestMemoryLimiterWindow(t *testing.T) {
	now := time.Now()
	limiter := &Memory{buckets: map[string]*memoryBucket{}, now: func() time.Time { return now }}
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		allowed, remaining, err := limiter.Allow(ctx, "user", 3, time.Minute)
		if err != nil || !allowed {
			t.Fatalf("call %d should be allowed: %v", i, err)
		}
		if remaining != 2-i {
			t.Fatalf("unexpected remaining %d", remaining)
		}
	}
	allowed, remaining, _ := limiter.Allow(ctx, "user", 3, time.Minute)
	if allowed || remaining != 0 {
		t.Fatal("expected the fourth call to be limited")
	}
	now = now.Add(time.Minute + time.Second)
	if allowed, _, _ := limiter.Allow(ctx, "user", 3, time.Minute); !allowed {
		t.Fatal("expected window to reset")
	}
}

func TestMemoryLimiterScopesByKey(t *testing.T) {
	limiter := NewMemory()
	ctx := context.Background()
	if allowed, _, _ := limiter.Allow(ctx, "a", 1, time.Minute); !allowed {
		t.Fatal("first key should pass")
	}
	if allowed, _, _ := limiter.Allow(ctx, "b", 1, time.Minute); !allowed {
		t.Fatal("second key should have its own window")
	}
}

func TestMemoryLimiterConcurrent(t *testing.T) {
	limiter := NewMemory()
	ctx := context.Background()
	var wg sync.WaitGroup
	var mu sync.Mutex
	allowed := 0
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, _, _ := limiter.Allow(ctx, "shared", 10, time.Minute)
			if ok {
				mu.Lock()
				allowed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if allowed != 10 {
		t.Fatalf("expected exactly 10 allowed calls, got %d", allowed)
	}
}
