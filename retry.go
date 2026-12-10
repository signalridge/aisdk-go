package aisdk

import (
	"context"
	"errors"
	"io"
	"math"
	"math/rand/v2"
	"net"
	"syscall"
	"time"

	"github.com/signalridge/aisdk-go/internal/httpx"
	"github.com/signalridge/aisdk-go/spec"
)

// RetryEvent describes a retry attempt delivered to RetryPolicy.OnRetry.
type RetryEvent struct {
	Attempt  int
	Err      error
	Delay    time.Duration
	Provider string
	ModelID  string
}

// RetryPolicy controls automatic exponential backoff and Retry-After handling.
type RetryPolicy struct {
	MaxRetries      int
	InitialDelay    time.Duration
	MaxDelay        time.Duration
	Multiplier      float64
	Jitter          bool
	HonorRetryAfter bool
	MaxRetryAfter   time.Duration // a larger server Retry-After ends retrying and returns the error
	ShouldRetry     func(err error) bool
	OnRetry         func(RetryEvent)

	// Optional deterministic test hooks (zero values use real time & math/rand/v2).
	now   func() time.Time
	sleep func(ctx context.Context, d time.Duration) error
	rand  func() float64
}

// DefaultRetryPolicy returns the default retry configuration (2 retries / 3 total attempts).
func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{
		MaxRetries:      2,
		InitialDelay:    500 * time.Millisecond,
		MaxDelay:        30 * time.Second,
		Multiplier:      2.0,
		Jitter:          true,
		HonorRetryAfter: true,
		MaxRetryAfter:   60 * time.Second,
	}
}

// IsRetryableError reports whether err is transient and eligible for retry by default.
func IsRetryableError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(err, spec.ErrAuth) ||
		errors.Is(err, spec.ErrContextLength) ||
		errors.Is(err, spec.ErrContentFilter) ||
		errors.Is(err, spec.ErrInvalidRequest) ||
		errors.Is(err, spec.ErrModelNotFound) ||
		errors.Is(err, spec.ErrUnsupportedFeature) ||
		errors.Is(err, spec.ErrSchemaValidation) ||
		errors.Is(err, spec.ErrInvalidResponse) {
		return false
	}
	var rlErr *spec.RateLimitError
	if errors.As(err, &rlErr) {
		return true
	}
	var apiErr *spec.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Retryable
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	// Transport failures before any response byte was read are safe to repeat:
	// a stale keep-alive connection (io.EOF; Go does not replay POSTs), a reset
	// peer, or a server that is still restarting (e.g. a local Ollama).
	var pre *httpx.PreResponseError
	if errors.As(err, &pre) &&
		(errors.Is(err, io.EOF) ||
			errors.Is(err, syscall.ECONNRESET) ||
			errors.Is(err, syscall.ECONNREFUSED)) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return netErr.Timeout()
	}
	return false
}

func (p RetryPolicy) normalize() RetryPolicy {
	if p.InitialDelay <= 0 {
		p.InitialDelay = 500 * time.Millisecond
	}
	if p.MaxDelay <= 0 {
		p.MaxDelay = 30 * time.Second
	}
	if p.Multiplier <= 0 {
		p.Multiplier = 2.0
	}
	if p.MaxRetryAfter <= 0 {
		p.MaxRetryAfter = 60 * time.Second
	}
	if p.now == nil {
		p.now = time.Now
	}
	if p.sleep == nil {
		p.sleep = sleepWithContext
	}
	if p.rand == nil {
		p.rand = rand.Float64
	}
	return p
}

// computeDelay returns how long to wait before the next attempt. giveUp is true
// when the server asked for a wait longer than MaxRetryAfter: retrying sooner
// would be rude and guaranteed to fail, so the caller must return the error.
func (p RetryPolicy) computeDelay(attempt int, err error) (d time.Duration, giveUp bool) {
	exp := float64(p.InitialDelay) * math.Pow(p.Multiplier, float64(attempt))
	if exp > float64(p.MaxDelay) {
		exp = float64(p.MaxDelay)
	}
	d = time.Duration(exp)
	if p.Jitter && d > 0 {
		// Equal jitter in [0.5*d, 1.0*d] avoids near-zero thundering herd while preserving spread.
		factor := 0.5 + 0.5*p.rand()
		d = time.Duration(float64(d) * factor)
	}

	// Honor server-supplied Retry-After / retry-after-ms headers on any retryable API error.
	if p.HonorRetryAfter {
		if ra, ok := extractRetryAfter(err, p.now()); ok {
			if ra > p.MaxRetryAfter {
				return 0, true
			}
			if p.Jitter && ra > 0 {
				// Never earlier than the server asked, spread up to +10%.
				ra += time.Duration(float64(ra) * 0.1 * p.rand())
			}
			return ra, false
		}
	}

	return d, false
}

func extractRetryAfter(err error, now time.Time) (time.Duration, bool) {
	var apiErr *spec.APIError
	if errors.As(err, &apiErr) && apiErr != nil && len(apiErr.Headers) > 0 {
		if d, _, ok := httpx.ParseRetryAfterHeader(apiErr.Headers, now); ok {
			return d, true
		}
	}
	var rlErr *spec.RateLimitError
	if errors.As(err, &rlErr) && rlErr != nil && rlErr.RetryAfter > 0 {
		return rlErr.RetryAfter, true
	}
	return 0, false
}

func doWithRetry[T any](
	ctx context.Context,
	policy RetryPolicy,
	provider, modelID string,
	fn func(ctx context.Context) (T, error),
) (T, error) {
	p := policy.normalize()
	shouldRetry := p.ShouldRetry
	if shouldRetry == nil {
		shouldRetry = IsRetryableError
	}

	var zero T
	maxAttempts := p.MaxRetries + 1
	if maxAttempts < 1 {
		maxAttempts = 1
	}

	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		res, err := fn(ctx)
		if err == nil {
			return res, nil
		}
		lastErr = err
		if attempt+1 >= maxAttempts || !shouldRetry(err) {
			return zero, err
		}

		delay, giveUp := p.computeDelay(attempt, err)
		if giveUp {
			return zero, err
		}
		if deadline, ok := ctx.Deadline(); ok {
			if p.now().Add(delay).After(deadline) {
				// Fail fast instead of sleeping past context deadline.
				return zero, err
			}
		}

		if p.OnRetry != nil {
			p.OnRetry(RetryEvent{
				Attempt:  attempt + 1,
				Err:      err,
				Delay:    delay,
				Provider: provider,
				ModelID:  modelID,
			})
		}

		if sleepErr := p.sleep(ctx, delay); sleepErr != nil {
			return zero, sleepErr
		}
	}
	return zero, lastErr
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer func() {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
