package serverlock

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLockSerialisesSameID(t *testing.T) {
	var inside, maxInside int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			unlock, err := Lock(context.Background(), "srv")
			if err != nil {
				t.Error(err)
				return
			}
			n := atomic.AddInt32(&inside, 1)
			for {
				m := atomic.LoadInt32(&maxInside)
				if n <= m || atomic.CompareAndSwapInt32(&maxInside, m, n) {
					break
				}
			}
			time.Sleep(time.Millisecond)
			atomic.AddInt32(&inside, -1)
			unlock()
		}()
	}
	wg.Wait()
	if maxInside != 1 {
		t.Fatalf("expected at most 1 holder, saw %d", maxInside)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(locks) != 0 {
		t.Fatalf("lock table leaked %d entries", len(locks))
	}
}

func TestDifferentIDsDoNotBlock(t *testing.T) {
	u1, err := Lock(context.Background(), "a")
	if err != nil {
		t.Fatal(err)
	}
	defer u1()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	u2, err := Lock(ctx, "b")
	if err != nil {
		t.Fatalf("lock on other id blocked: %v", err)
	}
	u2()
}

func TestLockHonoursContextAndTryLock(t *testing.T) {
	u, err := Lock(context.Background(), "x")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := TryLock("x"); ok {
		t.Fatal("TryLock succeeded on a held lock")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := Lock(ctx, "x"); err == nil {
		t.Fatal("expected context error")
	}
	u()
	u() // double unlock is a no-op
	u2, ok := TryLock("x")
	if !ok {
		t.Fatal("TryLock failed on a free lock")
	}
	u2()
}
