package provider

import (
	"context"
	"errors"
	"math"
	"math/rand/v2"
	"time"
)

// RetryPolicy configures exponential backoff around provider calls.
type RetryPolicy struct {
	MaxAttempts int
	BaseDelay   time.Duration
	MaxDelay    time.Duration
	Jitter      func() float64
	Sleep       func(ctx context.Context, delay time.Duration) error
}

// DefaultRetryPolicy retries four times with 500ms doubling backoff capped at 8s.
func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{
		MaxAttempts: 4,
		BaseDelay:   500 * time.Millisecond,
		MaxDelay:    8 * time.Second,
	}
}

type retryingProvider struct {
	next   Provider
	policy RetryPolicy
}

// WithRetry wraps a provider so retryable failures are retried with backoff.
func WithRetry(next Provider, policy RetryPolicy) Provider {
	return &retryingProvider{next: next, policy: policy.withDefaults()}
}

func (r *retryingProvider) Name() string {
	return r.next.Name()
}

func (r *retryingProvider) Complete(ctx context.Context, request Request) (Response, error) {
	var lastErr error
	for attempt := 1; attempt <= r.policy.MaxAttempts; attempt++ {
		response, err := r.next.Complete(ctx, request)
		if err == nil {
			return response, nil
		}
		lastErr = err
		if attempt == r.policy.MaxAttempts || !shouldRetry(ctx, err) {
			break
		}
		delay := r.policy.delay(attempt, err)
		if err := r.policy.Sleep(ctx, delay); err != nil {
			return Response{}, err
		}
	}
	return Response{}, lastErr
}

func (p RetryPolicy) withDefaults() RetryPolicy {
	if p.MaxAttempts <= 0 {
		p.MaxAttempts = 4
	}
	if p.BaseDelay <= 0 {
		p.BaseDelay = 500 * time.Millisecond
	}
	if p.MaxDelay <= 0 {
		p.MaxDelay = 8 * time.Second
	}
	if p.Jitter == nil {
		p.Jitter = rand.Float64
	}
	if p.Sleep == nil {
		p.Sleep = sleepWithContext
	}
	return p
}

func (p RetryPolicy) delay(attempt int, err error) time.Duration {
	exponential := float64(p.BaseDelay) * math.Pow(2, float64(attempt-1))
	capped := math.Min(exponential, float64(p.MaxDelay))
	jitter := p.Jitter()
	if jitter < 0 {
		jitter = 0
	}
	if jitter > 1 {
		jitter = 1
	}
	delay := time.Duration(capped * (0.5 + 0.5*jitter))

	var statusErr *HTTPStatusError
	if errors.As(err, &statusErr) && statusErr.RetryAfter > delay {
		delay = statusErr.RetryAfter
	}
	return delay
}

func shouldRetry(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	var statusErr *HTTPStatusError
	if errors.As(err, &statusErr) {
		return statusErr.Retryable()
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	return true
}

func sleepWithContext(ctx context.Context, delay time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
