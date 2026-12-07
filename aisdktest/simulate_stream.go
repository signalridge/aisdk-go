package aisdktest

import (
	"context"
	"iter"
	"sync/atomic"
	"time"

	"github.com/signalridge/aisdk-go/spec"
)

type simulateStreamConfig struct {
	initialDelay time.Duration
	chunkDelay   time.Duration
	request      spec.RequestMetadata
	response     spec.ResponseMetadata
}

// SimulateStreamOption configures [SimulateStream] and [SimulateSeq].
type SimulateStreamOption func(*simulateStreamConfig)

// WithInitialDelay sets the delay before yielding the first chunk.
func WithInitialDelay(d time.Duration) SimulateStreamOption {
	return func(c *simulateStreamConfig) {
		if d > 0 {
			c.initialDelay = d
		}
	}
}

// WithChunkDelay sets the delay between consecutive chunks after the first.
func WithChunkDelay(d time.Duration) SimulateStreamOption {
	return func(c *simulateStreamConfig) {
		if d > 0 {
			c.chunkDelay = d
		}
	}
}

// WithStreamMetadata attaches request and response metadata to the simulated
// [spec.StreamResult].
func WithStreamMetadata(req spec.RequestMetadata, resp spec.ResponseMetadata) SimulateStreamOption {
	return func(c *simulateStreamConfig) {
		c.request = req
		c.response = resp
	}
}

// SimulateStream returns a single-use [spec.StreamResult] that yields parts in
// order with optional initial and inter-chunk delays. It spawns no background
// goroutines; calling Close or canceling ctx interrupts any pending delay
// immediately.
//
// If a part has Type == [spec.StreamPartError] and a non-nil Err, that error is
// yielded as the iterator error and iteration stops.
func SimulateStream(ctx context.Context, parts []spec.StreamPart, opts ...SimulateStreamOption) *spec.StreamResult {
	if ctx == nil {
		ctx = context.Background()
	}
	var cfg simulateStreamConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	copied := append([]spec.StreamPart(nil), parts...)
	streamCtx, cancel := context.WithCancel(ctx)
	var closed atomic.Bool

	seq := func(yield func(spec.StreamPart, error) bool) {
		defer cancel()
		for i, part := range copied {
			delay := cfg.chunkDelay
			if i == 0 {
				delay = cfg.initialDelay
			}
			if err := sleepContext(streamCtx, delay); err != nil {
				if closed.Load() {
					return
				}
				yield(spec.StreamPart{Type: spec.StreamPartError, Err: err}, err)
				return
			}
			if closed.Load() {
				return
			}
			if err := ctx.Err(); err != nil {
				yield(spec.StreamPart{Type: spec.StreamPartError, Err: err}, err)
				return
			}
			if part.Type == spec.StreamPartError && part.Err != nil {
				yield(part, part.Err)
				return
			}
			if !yield(part, nil) {
				return
			}
		}
	}

	return spec.NewStreamResult(seq, cfg.request, cfg.response, func() error {
		closed.Store(true)
		cancel()
		return nil
	})
}

// SimulateSeq returns an [iter.Seq2] that yields chunks in order with optional
// initial and inter-chunk delays, stopping immediately when ctx is canceled or
// the consumer breaks out of the loop.
func SimulateSeq[T any](ctx context.Context, chunks []T, opts ...SimulateStreamOption) iter.Seq2[T, error] {
	if ctx == nil {
		ctx = context.Background()
	}
	var cfg simulateStreamConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	copied := append([]T(nil), chunks...)

	return func(yield func(T, error) bool) {
		var zero T
		for i, chunk := range copied {
			delay := cfg.chunkDelay
			if i == 0 {
				delay = cfg.initialDelay
			}
			if err := sleepContext(ctx, delay); err != nil {
				yield(zero, err)
				return
			}
			if err := ctx.Err(); err != nil {
				yield(zero, err)
				return
			}
			if !yield(chunk, nil) {
				return
			}
		}
	}
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
