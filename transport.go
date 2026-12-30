package ratehdr

import (
	"context"
	"io"
	"math/rand/v2"
	"net/http"
	"time"
)

// Defaults used by Transport when the matching field is zero.
const (
	DefaultMaxRetries = 2
	DefaultMaxWait    = time.Minute
	defaultBaseDelay  = 500 * time.Millisecond
	defaultMaxDelay   = 30 * time.Second
)

// Transport is an http.RoundTripper that retries responses with status 429 or
// 503, waiting as long as the response headers ask (see Info.WaitForRetry).
// When the headers give no wait, or say zero, it uses capped exponential
// backoff with jitter.
//
// Any request whose body can be sent again is retried, POST included: it has
// no body or GetBody is set (http.NewRequest sets GetBody for *bytes.Buffer,
// *bytes.Reader and *strings.Reader bodies). A 429 or 503 normally means the
// server did not act on the request, but if a duplicate would hurt, send an
// idempotency key, narrow RetryOn, or set MaxRetries to -1. Network errors
// are returned as is; this type only deals with servers that answered.
//
// The zero value is ready to use and wraps http.DefaultTransport.
type Transport struct {
	// Base performs the requests. nil means http.DefaultTransport.
	Base http.RoundTripper

	// MaxRetries is the number of retries after the first attempt.
	// 0 means DefaultMaxRetries; a negative value disables retries.
	MaxRetries int

	// MaxWait caps a single wait. If the server asks for longer, the
	// response is returned to the caller instead. 0 or negative means
	// DefaultMaxWait.
	MaxWait time.Duration

	// RetryOn decides whether a response should be retried. nil means
	// status 429 or 503.
	RetryOn func(resp *http.Response) bool

	// OnWait, if set, is called before each wait with the request, the
	// response being retried (its body is still unread), the retry number
	// starting at 1, and the wait.
	OnWait func(req *http.Request, resp *http.Response, retry int, wait time.Duration)

	// now and sleep are swapped in tests.
	now   func() time.Time
	sleep func(ctx context.Context, d time.Duration) error
}

// RoundTrip implements http.RoundTripper.
func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.Base
	if base == nil {
		base = http.DefaultTransport
	}
	maxRetries := t.MaxRetries
	if maxRetries == 0 {
		maxRetries = DefaultMaxRetries
	}
	maxWait := t.MaxWait
	if maxWait <= 0 {
		maxWait = DefaultMaxWait
	}
	now := t.now
	if now == nil {
		now = time.Now
	}
	sleep := t.sleep
	if sleep == nil {
		sleep = sleepCtx
	}
	ctx := req.Context()

	r := req
	for attempt := 0; ; attempt++ {
		resp, err := base.RoundTrip(r)
		if err != nil || attempt >= maxRetries || !t.shouldRetry(resp) || !replayable(req) {
			return resp, err
		}

		info := Parse(resp.Header, now())
		wait, stated, ok := info.waitForRetry()
		switch {
		case ok && stated && wait > maxWait:
			// The server asked for longer than we are willing to wait.
			return resp, nil
		case ok && wait > 0:
			// Cap before adding jitter: a guessed wait from a reset
			// centuries out saturates time.Duration, and adding jitter
			// to it would overflow into a negative wait. A wait at or
			// over maxWait ends up capped to maxWait either way.
			if wait >= maxWait {
				wait = maxWait
			} else {
				wait += smallJitter(wait)
			}
		default:
			// No usable header, or a wait of zero (Retry-After: 0, a date
			// or reset already passed). Back off anyway so retries do not
			// fire back to back.
			wait = backoff(attempt)
		}
		if wait > maxWait {
			wait = maxWait
		}
		if dl, ok := ctx.Deadline(); ok && now().Add(wait).After(dl) {
			// Waiting would outlive the caller; hand back what we have.
			return resp, nil
		}

		if t.OnWait != nil {
			t.OnWait(req, resp, attempt+1, wait)
		}
		drain(resp.Body)

		if err := sleep(ctx, wait); err != nil {
			return nil, err
		}

		next := req.Clone(ctx)
		if req.GetBody != nil {
			body, err := req.GetBody()
			if err != nil {
				return nil, err
			}
			next.Body = body
		}
		r = next
	}
}

func (t *Transport) shouldRetry(resp *http.Response) bool {
	if t.RetryOn != nil {
		return t.RetryOn(resp)
	}
	return resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable
}

func replayable(req *http.Request) bool {
	return req.Body == nil || req.Body == http.NoBody || req.GetBody != nil
}

// backoff returns the delay before retry n+1 when the server gave none:
// base*2^n capped at defaultMaxDelay, with the upper half jittered.
func backoff(n int) time.Duration {
	d := defaultMaxDelay
	if n < 16 {
		if e := defaultBaseDelay << n; e < d {
			d = e
		}
	}
	half := d / 2
	return half + time.Duration(rand.Int64N(int64(half)+1))
}

// smallJitter spreads out clients told to wait the same amount: up to 10% of
// d, at most one second.
func smallJitter(d time.Duration) time.Duration {
	j := d / 10
	if j > time.Second {
		j = time.Second
	}
	if j <= 0 {
		return 0
	}
	return time.Duration(rand.Int64N(int64(j) + 1))
}

// drain reads a bounded amount of the body so the connection can be reused,
// then closes it.
func drain(b io.ReadCloser) {
	if b == nil {
		return
	}
	_, _ = io.CopyN(io.Discard, b, 64<<10)
	_ = b.Close()
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	tm := time.NewTimer(d)
	defer tm.Stop()
	select {
	case <-tm.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
