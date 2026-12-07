package auth

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPasswordHash(t *testing.T) {
	hash, err := HashPassword("123123")
	if err != nil {
		t.Fatal(err)
	}
	if len(hash) < 10 || hash[:10] != "$argon2id$" {
		t.Fatalf("unexpected Argon2id hash: %q", hash)
	}
	if !ComparePassword("123123", hash) {
		t.Fatal("hashed password did not verify")
	}
	if ComparePassword("123124", hash) {
		t.Fatal("wrong password verified")
	}
	if ComparePassword("123123", "bb412a706b8e114d") {
		t.Fatal("unsupported password hash was accepted")
	}
}

func TestHashPasswordUsesRandomSalt(t *testing.T) {
	first, err := HashPassword("same password")
	if err != nil {
		t.Fatal(err)
	}
	second, err := HashPassword("same password")
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("password hashes reused the salt")
	}
}

func TestPasswordLimiterCapsConcurrencyAndShedsLoad(t *testing.T) {
	lim := newLimiter(2, 1)

	hash, err := hashPasswordWithLimiter(t.Context(), lim, "secret-123")
	if err != nil {
		t.Fatalf("hash with limiter: %v", err)
	}

	// Occupy both worker slots manually to test queue cap & deadline shedding deterministically.
	r1, err := lim.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	r2, err := lim.acquire(t.Context())
	if err != nil {
		r1()
		t.Fatal(err)
	}

	// Queue capacity is 1: launch one waiter that blocks, then verify the next
	// concurrent caller immediately receives ErrBusy without allocating Argon2 memory.
	waiterDone := make(chan error, 1)
	go func() {
		rel, acqErr := lim.acquire(t.Context())
		if acqErr == nil {
			rel()
		}
		waiterDone <- acqErr
	}()

	deadline := time.Now().Add(time.Second)
	for lim.waiting.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}

	if _, err := comparePasswordWithLimiter(t.Context(), lim, "secret-123", hash); !errors.Is(err, ErrBusy) {
		r1()
		r2()
		t.Fatalf("expected ErrBusy when queue is full, got %v", err)
	}

	// Release slots and ensure queued waiter succeeds cleanly with zero leaked counters.
	r1()
	r2()
	if err := <-waiterDone; err != nil {
		t.Fatalf("queued waiter failed: %v", err)
	}
	if lim.waiting.Load() != 0 || lim.inFlight.Load() != 0 {
		t.Fatalf("leaked limiter counters: waiting=%d inFlight=%d", lim.waiting.Load(), lim.inFlight.Load())
	}

	// Verify real concurrent Argon2 executions never exceed configured worker cap.
	var peak atomic.Int32
	var wg sync.WaitGroup
	bounded := newLimiter(2, 32)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, cmpErr := comparePasswordWithLimiter(context.Background(), bounded, "secret-123", hash)
			if cmpErr != nil || !ok {
				t.Errorf("concurrent compare failed: ok=%v err=%v", ok, cmpErr)
			}
			if cur := bounded.inFlight.Load(); cur > 2 {
				peak.Store(cur)
			}
		}()
	}
	wg.Wait()
	if p := peak.Load(); p > 2 {
		t.Fatalf("inFlight exceeded worker limit 2: saw %d", p)
	}
}
