package provider

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"
)

type providerFunc struct {
	name     string
	complete func(ctx context.Context, request Request) (Response, error)
}

func (p providerFunc) Name() string {
	if p.name == "" {
		return "func"
	}
	return p.name
}

func (p providerFunc) Complete(ctx context.Context, request Request) (Response, error) {
	return p.complete(ctx, request)
}

func TestWithRetryRetriesRateLimitsAndServerErrors(t *testing.T) {
	calls := 0
	next := providerFunc{complete: func(ctx context.Context, request Request) (Response, error) {
		calls++
		switch calls {
		case 1:
			return Response{}, &HTTPStatusError{StatusCode: http.StatusTooManyRequests, Status: "429 Too Many Requests", RetryAfter: 2 * time.Second}
		case 2:
			return Response{}, &HTTPStatusError{StatusCode: http.StatusServiceUnavailable, Status: "503 Service Unavailable"}
		default:
			return Response{Text: "recovered"}, nil
		}
	}}

	var delays []time.Duration
	policy := RetryPolicy{
		MaxAttempts: 4,
		BaseDelay:   10 * time.Millisecond,
		MaxDelay:    100 * time.Millisecond,
		Jitter:      func() float64 { return 1 },
		Sleep: func(ctx context.Context, delay time.Duration) error {
			delays = append(delays, delay)
			return nil
		},
	}

	response, err := WithRetry(next, policy).Complete(context.Background(), Request{})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if response.Text != "recovered" || calls != 3 {
		t.Fatalf("unexpected result %+v after %d calls", response, calls)
	}
	expected := []time.Duration{2 * time.Second, 20 * time.Millisecond}
	if len(delays) != 2 || delays[0] != expected[0] || delays[1] != expected[1] {
		t.Fatalf("expected delays %v, got %v", expected, delays)
	}
}

func TestWithRetryAppliesJitterAndBackoff(t *testing.T) {
	next := providerFunc{complete: func(ctx context.Context, request Request) (Response, error) {
		return Response{}, errors.New("connection reset")
	}}
	var delays []time.Duration
	policy := RetryPolicy{
		MaxAttempts: 3,
		BaseDelay:   100 * time.Millisecond,
		MaxDelay:    10 * time.Second,
		Jitter:      func() float64 { return 0 },
		Sleep: func(ctx context.Context, delay time.Duration) error {
			delays = append(delays, delay)
			return nil
		},
	}

	_, err := WithRetry(next, policy).Complete(context.Background(), Request{})
	if err == nil {
		t.Fatal("expected the final error")
	}
	expected := []time.Duration{50 * time.Millisecond, 100 * time.Millisecond}
	if len(delays) != len(expected) || delays[0] != expected[0] || delays[1] != expected[1] {
		t.Fatalf("expected delays %v, got %v", expected, delays)
	}
}

func TestWithRetryStopsOnNonRetryableStatus(t *testing.T) {
	calls := 0
	next := providerFunc{complete: func(ctx context.Context, request Request) (Response, error) {
		calls++
		return Response{}, &HTTPStatusError{StatusCode: http.StatusBadRequest, Status: "400 Bad Request"}
	}}
	sleeps := 0
	policy := RetryPolicy{
		MaxAttempts: 4,
		Jitter:      func() float64 { return 1 },
		Sleep: func(ctx context.Context, delay time.Duration) error {
			sleeps++
			return nil
		},
	}

	_, err := WithRetry(next, policy).Complete(context.Background(), Request{})
	var statusErr *HTTPStatusError
	if !errors.As(err, &statusErr) || statusErr.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 error, got %v", err)
	}
	if calls != 1 || sleeps != 0 {
		t.Fatalf("expected no retries, got %d calls and %d sleeps", calls, sleeps)
	}
}

func TestWithRetryStopsWhenContextCancelled(t *testing.T) {
	calls := 0
	next := providerFunc{complete: func(ctx context.Context, request Request) (Response, error) {
		calls++
		return Response{}, errors.New("connection refused")
	}}
	ctx, cancel := context.WithCancel(context.Background())
	policy := RetryPolicy{
		MaxAttempts: 4,
		Jitter:      func() float64 { return 1 },
		Sleep: func(ctx context.Context, delay time.Duration) error {
			cancel()
			return ctx.Err()
		},
	}

	_, err := WithRetry(next, policy).Complete(ctx, Request{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context cancellation, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected a single call, got %d", calls)
	}

	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	calls = 0
	_, err = WithRetry(next, RetryPolicy{MaxAttempts: 4}).Complete(canceledCtx, Request{})
	if err == nil {
		t.Fatal("expected an error on a cancelled context")
	}
	if calls != 1 {
		t.Fatalf("expected no retries after cancellation, got %d calls", calls)
	}
}

func TestRetryPolicyDefaults(t *testing.T) {
	defaults := RetryPolicy{}.withDefaults()
	if defaults.MaxAttempts != 4 {
		t.Fatalf("unexpected max attempts %d", defaults.MaxAttempts)
	}
	if defaults.BaseDelay != 500*time.Millisecond || defaults.MaxDelay != 8*time.Second {
		t.Fatalf("unexpected delays %s %s", defaults.BaseDelay, defaults.MaxDelay)
	}
	if defaults.Jitter == nil || defaults.Sleep == nil {
		t.Fatal("expected default jitter and sleep functions")
	}

	configured := RetryPolicy{MaxAttempts: 2, BaseDelay: time.Second, MaxDelay: 2 * time.Second}.withDefaults()
	if configured.MaxAttempts != 2 || configured.BaseDelay != time.Second || configured.MaxDelay != 2*time.Second {
		t.Fatalf("configured policy was overwritten: %+v", configured)
	}
	preset := DefaultRetryPolicy()
	if preset.MaxAttempts != 4 || preset.BaseDelay != 500*time.Millisecond || preset.MaxDelay != 8*time.Second {
		t.Fatalf("unexpected default policy %+v", preset)
	}
}

func TestSleepWithContext(t *testing.T) {
	if err := sleepWithContext(context.Background(), 0); err != nil {
		t.Fatalf("zero delay: %v", err)
	}
	if err := sleepWithContext(context.Background(), time.Millisecond); err != nil {
		t.Fatalf("short delay: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sleepWithContext(ctx, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 2, 11, 9, 0, 0, 0, time.UTC)
	cases := []struct {
		header   string
		expected time.Duration
	}{
		{"3", 3 * time.Second},
		{"0", 0},
		{"-2", 0},
		{"", 0},
		{"soon", 0},
		{now.Add(4 * time.Second).Format(http.TimeFormat), 4 * time.Second},
		{now.Add(-time.Minute).Format(http.TimeFormat), 0},
	}
	for _, testCase := range cases {
		if actual := parseRetryAfter(testCase.header, now); actual != testCase.expected {
			t.Errorf("parseRetryAfter(%q) = %s, want %s", testCase.header, actual, testCase.expected)
		}
	}
}

func TestHTTPStatusErrorRetryable(t *testing.T) {
	cases := map[int]bool{
		http.StatusTooManyRequests:     true,
		http.StatusRequestTimeout:      true,
		http.StatusInternalServerError: true,
		http.StatusBadGateway:          true,
		http.StatusServiceUnavailable:  true,
		http.StatusBadRequest:          false,
		http.StatusUnauthorized:        false,
		http.StatusNotFound:            false,
	}
	for statusCode, expected := range cases {
		statusErr := &HTTPStatusError{StatusCode: statusCode, Status: http.StatusText(statusCode)}
		if actual := statusErr.Retryable(); actual != expected {
			t.Errorf("status %d retryable = %v, want %v", statusCode, actual, expected)
		}
	}
}

func TestNewHTTPStatusErrorReadsRetryAfter(t *testing.T) {
	response := &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Status:     "429 Too Many Requests",
		Header:     http.Header{"Retry-After": []string{"5"}},
		Body:       io.NopCloser(http.NoBody),
	}
	statusErr := newHTTPStatusError(response, time.Now())
	if statusErr.RetryAfter != 5*time.Second {
		t.Fatalf("unexpected retry after %s", statusErr.RetryAfter)
	}
	if statusErr.Error() != "HTTP 429 Too Many Requests" {
		t.Fatalf("unexpected error string %q", statusErr.Error())
	}
}
