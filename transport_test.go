package ratehdr

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeSleep records waits instead of sleeping.
type fakeSleep struct {
	mu    sync.Mutex
	waits []time.Duration
}

func (f *fakeSleep) sleep(ctx context.Context, d time.Duration) error {
	f.mu.Lock()
	f.waits = append(f.waits, d)
	f.mu.Unlock()
	return ctx.Err()
}

// server answers with the given responses in order, then 200.
func server(t *testing.T, steps ...func(w http.ResponseWriter)) (*httptest.Server, *int32, *[]string) {
	t.Helper()
	var n int32
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		i := int(atomic.AddInt32(&n, 1)) - 1
		if i < len(steps) {
			steps[i](w)
			return
		}
		io.WriteString(w, "ok")
	}))
	t.Cleanup(srv.Close)
	return srv, &n, &bodies
}

func status(code int, kv ...string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		for i := 0; i < len(kv); i += 2 {
			w.Header().Set(kv[i], kv[i+1])
		}
		w.WriteHeader(code)
		io.WriteString(w, "slow down")
	}
}

func client(tr *Transport) *http.Client { return &http.Client{Transport: tr} }

func TestTransportRetryAfter(t *testing.T) {
	srv, n, bodies := server(t,
		status(429, "Retry-After", "2"),
		status(503, "retry-after-ms", "1500"),
	)
	fs := &fakeSleep{}
	var events []int
	tr := &Transport{sleep: fs.sleep, OnWait: func(req *http.Request, resp *http.Response, retry int, wait time.Duration) {
		events = append(events, retry)
		if req == nil || resp == nil || resp.StatusCode < 429 {
			t.Errorf("bad OnWait args")
		}
	}}
	resp, err := client(tr).Post(srv.URL, "text/plain", strings.NewReader("hello"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || string(b) != "ok" {
		t.Fatalf("got %d %q", resp.StatusCode, b)
	}
	if *n != 3 {
		t.Errorf("server saw %d requests, want 3", *n)
	}
	for i, body := range *bodies {
		if body != "hello" {
			t.Errorf("request %d body = %q", i, body)
		}
	}
	if len(fs.waits) != 2 {
		t.Fatalf("waits = %v", fs.waits)
	}
	if w := fs.waits[0]; w < 2*time.Second || w > 2200*time.Millisecond {
		t.Errorf("first wait %v, want 2s plus up to 10%%", w)
	}
	if w := fs.waits[1]; w < 1500*time.Millisecond || w > 1650*time.Millisecond {
		t.Errorf("second wait %v", w)
	}
	if len(events) != 2 || events[0] != 1 || events[1] != 2 {
		t.Errorf("OnWait retries = %v", events)
	}
}

func TestTransportExhaustedLimitReset(t *testing.T) {
	srv, _, _ := server(t,
		status(429, "x-ratelimit-remaining-tokens", "0", "x-ratelimit-reset-tokens", "3s", "x-ratelimit-remaining-requests", "10", "x-ratelimit-reset-requests", "40s"),
	)
	fs := &fakeSleep{}
	resp, err := client(&Transport{sleep: fs.sleep}).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(fs.waits) != 1 || fs.waits[0] < 3*time.Second || fs.waits[0] > 3300*time.Millisecond {
		t.Errorf("waits = %v, want ~3s", fs.waits)
	}
}

func TestTransportBackoffWithoutHeaders(t *testing.T) {
	srv, n, _ := server(t, status(503), status(503), status(503))
	fs := &fakeSleep{}
	resp, err := client(&Transport{sleep: fs.sleep, MaxRetries: 3}).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || *n != 4 {
		t.Fatalf("status %d after %d requests", resp.StatusCode, *n)
	}
	bounds := [][2]time.Duration{{250 * time.Millisecond, 500 * time.Millisecond}, {500 * time.Millisecond, time.Second}, {time.Second, 2 * time.Second}}
	for i, w := range fs.waits {
		if w < bounds[i][0] || w > bounds[i][1] {
			t.Errorf("wait %d = %v, want in %v", i, w, bounds[i])
		}
	}
}

func TestTransportGivesUpAfterMaxRetries(t *testing.T) {
	srv, n, _ := server(t, status(429, "Retry-After", "0"), status(429, "Retry-After", "0"), status(429, "Retry-After", "0"), status(429, "Retry-After", "0"))
	fs := &fakeSleep{}
	resp, err := client(&Transport{sleep: fs.sleep}).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 429 || string(b) != "slow down" {
		t.Errorf("got %d %q", resp.StatusCode, b)
	}
	if *n != 1+DefaultMaxRetries {
		t.Errorf("server saw %d requests", *n)
	}
}

func TestTransportRetriesDisabled(t *testing.T) {
	srv, n, _ := server(t, status(429, "Retry-After", "0"))
	resp, err := client(&Transport{MaxRetries: -1}).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 429 || *n != 1 {
		t.Errorf("got %d after %d", resp.StatusCode, *n)
	}
}

func TestTransportWaitTooLong(t *testing.T) {
	srv, n, _ := server(t, status(429, "Retry-After", "3600"))
	fs := &fakeSleep{}
	resp, err := client(&Transport{sleep: fs.sleep, MaxWait: 10 * time.Second}).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 429 || *n != 1 || len(fs.waits) != 0 || string(b) != "slow down" {
		t.Errorf("got %d after %d requests, waits %v, body %q", resp.StatusCode, *n, fs.waits, b)
	}
	if resp.Header.Get("Retry-After") != "3600" {
		t.Error("caller should still see the headers")
	}
}

func TestTransportBackoffCappedByMaxWait(t *testing.T) {
	srv, _, _ := server(t, status(503))
	fs := &fakeSleep{}
	resp, err := client(&Transport{sleep: fs.sleep, MaxWait: 100 * time.Millisecond}).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(fs.waits) != 1 || fs.waits[0] > 100*time.Millisecond {
		t.Errorf("waits = %v", fs.waits)
	}
}

func TestTransportNoRetryForUnreplayableBody(t *testing.T) {
	srv, n, _ := server(t, status(429, "Retry-After", "0"))
	req, _ := http.NewRequest("POST", srv.URL, io.NopCloser(strings.NewReader("x")))
	if req.GetBody != nil {
		t.Fatal("expected no GetBody")
	}
	resp, err := client(&Transport{}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 429 || *n != 1 {
		t.Errorf("got %d after %d", resp.StatusCode, *n)
	}
}

func TestTransportOtherStatusNotRetried(t *testing.T) {
	srv, n, _ := server(t, status(500, "Retry-After", "0"))
	resp, err := client(&Transport{}).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 500 || *n != 1 {
		t.Errorf("got %d after %d", resp.StatusCode, *n)
	}
}

func TestTransportRetryOn(t *testing.T) {
	srv, n, _ := server(t, status(403, "X-RateLimit-Remaining", "0", "X-RateLimit-Reset-After", "1"))
	fs := &fakeSleep{}
	tr := &Transport{sleep: fs.sleep, RetryOn: func(r *http.Response) bool {
		return r.StatusCode == 403 && r.Header.Get("X-RateLimit-Remaining") == "0"
	}}
	resp, err := client(tr).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || *n != 2 {
		t.Errorf("got %d after %d", resp.StatusCode, *n)
	}
}

func TestTransportContextCanceledDuringWait(t *testing.T) {
	srv, n, _ := server(t, status(429, "Retry-After", "5"))
	ctx, cancel := context.WithCancel(context.Background())
	tr := &Transport{OnWait: func(*http.Request, *http.Response, int, time.Duration) { cancel() }}
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL, nil)
	start := time.Now()
	_, err := client(tr).Do(req)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Error("did not stop waiting on cancel")
	}
	if *n != 1 {
		t.Errorf("server saw %d requests", *n)
	}
}

func TestTransportDeadlineTooSoon(t *testing.T) {
	srv, n, _ := server(t, status(429, "Retry-After", "30"))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	fs := &fakeSleep{}
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL, nil)
	resp, err := client(&Transport{sleep: fs.sleep}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 429 || *n != 1 || len(fs.waits) != 0 {
		t.Errorf("got %d after %d, waits %v", resp.StatusCode, *n, fs.waits)
	}
}

func TestTransportRealSleep(t *testing.T) {
	srv, n, _ := server(t, status(429, "retry-after-ms", "50"))
	start := time.Now()
	resp, err := client(&Transport{}).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if el := time.Since(start); el < 50*time.Millisecond {
		t.Errorf("returned after %v, want >= 50ms", el)
	}
	if resp.StatusCode != 200 || *n != 2 {
		t.Errorf("got %d after %d", resp.StatusCode, *n)
	}
}

func TestTransportGetBodyError(t *testing.T) {
	srv, _, _ := server(t, status(429, "Retry-After", "0"))
	req, _ := http.NewRequest("POST", srv.URL, strings.NewReader("x"))
	req.GetBody = func() (io.ReadCloser, error) { return nil, errors.New("gone") }
	fs := &fakeSleep{}
	_, err := (&Transport{sleep: fs.sleep}).RoundTrip(req)
	if err == nil || err.Error() != "gone" {
		t.Errorf("err = %v", err)
	}
}

func TestTransportNetworkErrorNotRetried(t *testing.T) {
	calls := 0
	base := roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return nil, errors.New("dial failed")
	})
	req, _ := http.NewRequest("GET", "http://example.invalid/", nil)
	_, err := (&Transport{Base: base}).RoundTrip(req)
	if err == nil || calls != 1 {
		t.Errorf("err=%v calls=%d", err, calls)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestBackoffBounds(t *testing.T) {
	for n := 0; n < 40; n++ {
		d := backoff(n)
		if d <= 0 || d > defaultMaxDelay {
			t.Fatalf("backoff(%d) = %v", n, d)
		}
	}
	if smallJitter(0) != 0 {
		t.Error("smallJitter(0) != 0")
	}
	for i := 0; i < 100; i++ {
		if j := smallJitter(time.Hour); j > time.Second {
			t.Fatalf("smallJitter(1h) = %v", j)
		}
	}
}

func TestSleepCtx(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sleepCtx(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
	if err := sleepCtx(context.Background(), 0); err != nil {
		t.Errorf("err = %v", err)
	}
	if err := sleepCtx(context.Background(), time.Millisecond); err != nil {
		t.Errorf("err = %v", err)
	}
}

func TestTransportZeroWaitBacksOff(t *testing.T) {
	for _, v := range []string{"0", "Wed, 21 Oct 2015 07:28:00 GMT"} {
		srv, n, _ := server(t, status(429, "Retry-After", v))
		fs := &fakeSleep{}
		resp, err := client(&Transport{sleep: fs.sleep}).Get(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 || *n != 2 {
			t.Fatalf("%q: status %d after %d", v, resp.StatusCode, *n)
		}
		if len(fs.waits) != 1 || fs.waits[0] < 250*time.Millisecond || fs.waits[0] > 500*time.Millisecond {
			t.Errorf("%q: waits = %v, want backoff", v, fs.waits)
		}
	}
}

func TestTransportHugeRetryAfterReturned(t *testing.T) {
	srv, n, _ := server(t, status(429, "Retry-After", "9223372036.854776"))
	fs := &fakeSleep{}
	resp, err := client(&Transport{sleep: fs.sleep}).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 429 || *n != 1 || len(fs.waits) != 0 {
		t.Errorf("got %d after %d, waits %v", resp.StatusCode, *n, fs.waits)
	}
}

func TestTransportEarliestResetWhenNoneExhausted(t *testing.T) {
	// OpenAI can return 429 while every remaining count is above zero.
	srv, _, _ := server(t,
		status(429, "x-ratelimit-remaining-tokens", "120", "x-ratelimit-reset-tokens", "3s", "x-ratelimit-remaining-requests", "10", "x-ratelimit-reset-requests", "40s"),
		status(429, "x-ratelimit-remaining-tokens", "120", "x-ratelimit-reset-tokens", "5m0s"),
	)
	fs := &fakeSleep{}
	resp, err := client(&Transport{sleep: fs.sleep, MaxWait: 10 * time.Second}).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || len(fs.waits) != 2 {
		t.Fatalf("status %d, waits %v", resp.StatusCode, fs.waits)
	}
	if w := fs.waits[0]; w < 3*time.Second || w > 3300*time.Millisecond {
		t.Errorf("first wait %v, want ~3s", w)
	}
	if w := fs.waits[1]; w != 10*time.Second {
		t.Errorf("second wait %v, want MaxWait", w)
	}
}

func TestTransportXDailyCapReturned(t *testing.T) {
	// X's user cap is spent for hours and there is no Retry-After: the
	// response comes back instead of a long sleep.
	reset := strconv.FormatInt(time.Now().Add(5*time.Hour).Unix(), 10)
	srv, n, _ := server(t, status(429,
		"x-rate-limit-limit", "100",
		"x-rate-limit-remaining", "99",
		"x-rate-limit-reset", strconv.FormatInt(time.Now().Add(15*time.Minute).Unix(), 10),
		"x-user-limit-24hour-limit", "100",
		"x-user-limit-24hour-remaining", "0",
		"x-user-limit-24hour-reset", reset,
	))
	fs := &fakeSleep{}
	resp, err := client(&Transport{sleep: fs.sleep, MaxWait: 30 * time.Second}).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 429 || *n != 1 || len(fs.waits) != 0 {
		t.Errorf("got %d after %d requests, waits %v", resp.StatusCode, *n, fs.waits)
	}
}

func TestTransportFarFutureGuessedResetCappedByMaxWait(t *testing.T) {
	// No bucket is exhausted, so the wait is guessed from the earliest
	// reset. A reset centuries out saturates time.Duration; adding jitter
	// must not overflow it into a negative (immediate) retry. The guessed
	// wait is capped at MaxWait instead.
	srv, _, _ := server(t,
		status(429, "x-ratelimit-remaining-tokens", "120", "x-ratelimit-reset-tokens", "9999-01-01T00:00:00Z"),
	)
	fs := &fakeSleep{}
	resp, err := client(&Transport{sleep: fs.sleep, MaxWait: 10 * time.Second}).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || len(fs.waits) != 1 {
		t.Fatalf("status %d, waits %v", resp.StatusCode, fs.waits)
	}
	if fs.waits[0] != 10*time.Second {
		t.Errorf("wait = %v, want MaxWait (10s)", fs.waits[0])
	}
}
