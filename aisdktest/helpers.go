package aisdktest

import (
	"strconv"
	"sync"
	"sync/atomic"
)

// MockID returns a concurrency-safe function that generates deterministic
// sequential identifiers prefixed with prefix (defaulting to "id-" when
// prefix is empty): "<prefix>0", "<prefix>1", "<prefix>2", ...
func MockID(prefix string) func() string {
	if prefix == "" {
		prefix = "id-"
	}
	var counter atomic.Int64
	return func() string {
		n := counter.Add(1) - 1
		return prefix + strconv.FormatInt(n, 10)
	}
}

// MockValues returns a concurrency-safe function that yields each value in
// values in order and repeats the final value on all subsequent calls, matching
// Vercel AI SDK's mockValues helper. If no values are supplied, it always
// returns the zero value of T.
func MockValues[T any](values ...T) func() T {
	copied := append([]T(nil), values...)
	var (
		mu  sync.Mutex
		idx int
	)
	return func() T {
		if len(copied) == 0 {
			var zero T
			return zero
		}
		mu.Lock()
		defer mu.Unlock()
		v := copied[idx]
		if idx < len(copied)-1 {
			idx++
		}
		return v
	}
}
