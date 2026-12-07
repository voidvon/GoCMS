package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/argon2"
)

const (
	argonVersion        = "v=19"
	argonMemory         = 64 * 1024
	argonTime           = 3
	argonThreads        = 2
	argonSaltLength     = 16
	argonKeyLength      = 32
	defaultQueueLimit   = 128
	defaultAcquireDelay = 10 * time.Second
)

// ErrBusy reports that password hashing concurrency and wait queue limits are
// saturated. Callers should return HTTP 503 rather than recording bad-password failures.
var ErrBusy = errors.New("password hashing service busy")

type limiter struct {
	sem      chan struct{}
	waiting  atomic.Int32
	inFlight atomic.Int32
	maxWait  int32
}

func newLimiter(workers, maxQueue int) *limiter {
	if workers < 1 {
		workers = 1
	}
	if maxQueue < 0 {
		maxQueue = 0
	}
	return &limiter{
		sem:     make(chan struct{}, workers),
		maxWait: int32(maxQueue),
	}
}

func defaultWorkers() int {
	return max(2, min(4, runtime.NumCPU()/2))
}

var defaultLimiter = newLimiter(defaultWorkers(), defaultQueueLimit)

func (l *limiter) acquire(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Fast path: non-blocking slot acquisition without touching wait counter.
	select {
	case l.sem <- struct{}{}:
		l.inFlight.Add(1)
		return func() {
			l.inFlight.Add(-1)
			<-l.sem
		}, nil
	default:
	}

	if l.waiting.Add(1) > l.maxWait {
		l.waiting.Add(-1)
		return nil, ErrBusy
	}
	select {
	case l.sem <- struct{}{}:
		l.waiting.Add(-1)
		l.inFlight.Add(1)
		return func() {
			l.inFlight.Add(-1)
			<-l.sem
		}, nil
	case <-ctx.Done():
		l.waiting.Add(-1)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, ErrBusy
		}
		return nil, ctx.Err()
	}
}

// HashPassword returns a PHC-formatted Argon2id password hash using bounded concurrency.
func HashPassword(password string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), defaultAcquireDelay)
	defer cancel()
	return HashPasswordContext(ctx, password)
}

// HashPasswordContext returns a PHC-formatted Argon2id password hash, respecting
// ctx cancellation and global Argon2id concurrency limits.
func HashPasswordContext(ctx context.Context, password string) (string, error) {
	return hashPasswordWithLimiter(ctx, defaultLimiter, password)
}

func hashPasswordWithLimiter(ctx context.Context, lim *limiter, password string) (string, error) {
	if password == "" {
		return "", errors.New("password cannot be empty")
	}

	salt := make([]byte, argonSaltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate password salt: %w", err)
	}

	release, err := lim.acquire(ctx)
	if err != nil {
		return "", err
	}
	defer release()

	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLength)

	return fmt.Sprintf(
		"$argon2id$%s$m=%d,t=%d,p=%d$%s$%s",
		argonVersion,
		argonMemory,
		argonTime,
		argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	), nil
}

// ComparePassword verifies a password against a PHC-formatted Argon2id hash.
func ComparePassword(password, encoded string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), defaultAcquireDelay)
	defer cancel()
	ok, err := ComparePasswordContext(ctx, password, encoded)
	return err == nil && ok
}

// ComparePasswordContext verifies a password against a PHC-formatted Argon2id hash,
// returning ErrBusy when concurrency limits are saturated so callers can shed load cleanly.
func ComparePasswordContext(ctx context.Context, password, encoded string) (bool, error) {
	return comparePasswordWithLimiter(ctx, defaultLimiter, password, encoded)
}

func comparePasswordWithLimiter(ctx context.Context, lim *limiter, password, encoded string) (bool, error) {
	memory, timeCost, threads, salt, expected, ok := parseHash(encoded)
	if !ok {
		return false, nil
	}
	release, err := lim.acquire(ctx)
	if err != nil {
		return false, err
	}
	defer release()

	derived := argon2.IDKey([]byte(password), salt, timeCost, memory, threads, uint32(len(expected)))
	return subtle.ConstantTimeCompare(derived, expected) == 1, nil
}

func parseHash(encoded string) (uint32, uint32, uint8, []byte, []byte, bool) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" || parts[2] != argonVersion {
		return 0, 0, 0, nil, nil, false
	}

	var memory, timeCost uint64
	var threads uint64
	for _, parameter := range strings.Split(parts[3], ",") {
		keyValue := strings.SplitN(parameter, "=", 2)
		if len(keyValue) != 2 {
			return 0, 0, 0, nil, nil, false
		}
		value, err := strconv.ParseUint(keyValue[1], 10, 32)
		if err != nil {
			return 0, 0, 0, nil, nil, false
		}
		switch keyValue[0] {
		case "m":
			memory = value
		case "t":
			timeCost = value
		case "p":
			threads = value
		default:
			return 0, 0, 0, nil, nil, false
		}
	}
	if memory < 8*1024 || memory > 256*1024 || timeCost < 1 || timeCost > 10 || threads < 1 || threads > 8 {
		return 0, 0, 0, nil, nil, false
	}

	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) < 16 || len(salt) > 64 {
		return 0, 0, 0, nil, nil, false
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(expected) < 16 || len(expected) > 64 {
		return 0, 0, 0, nil, nil, false
	}

	return uint32(memory), uint32(timeCost), uint8(threads), salt, expected, true
}
