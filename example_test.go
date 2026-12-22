package ratehdr_test

import (
	"fmt"
	"net/http"
	"time"

	"github.com/happyx94/ratehdr"
)

func ExampleParse() {
	h := http.Header{}
	h.Set("x-ratelimit-limit-requests", "60")
	h.Set("x-ratelimit-remaining-requests", "0")
	h.Set("x-ratelimit-reset-requests", "1s")
	h.Set("x-ratelimit-limit-tokens", "150000")
	h.Set("x-ratelimit-remaining-tokens", "149984")
	h.Set("x-ratelimit-reset-tokens", "6m0s")

	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	info := ratehdr.Parse(h, now)
	fmt.Println("source:", info.Source)
	for _, l := range info.Limits {
		fmt.Printf("%s: %d/%d, resets in %v\n", l.Name, l.Remaining, l.Max, l.Reset.Sub(now))
	}
	wait, ok := info.WaitFor()
	fmt.Println("wait:", wait, ok)
	// Output:
	// source: openai
	// requests: 0/60, resets in 1s
	// tokens: 149984/150000, resets in 6m0s
	// wait: 1s true
}

func ExampleParse_anthropic() {
	h := http.Header{}
	h.Set("retry-after", "12")
	h.Set("anthropic-ratelimit-input-tokens-limit", "100000")
	h.Set("anthropic-ratelimit-input-tokens-remaining", "0")
	h.Set("anthropic-ratelimit-input-tokens-reset", "2026-01-01T00:00:12Z")

	info := ratehdr.Parse(h, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	l, _ := info.Find(ratehdr.InputTokens)
	fmt.Println(l.Name, l.Remaining, l.Exhausted())
	fmt.Println(info.WaitFor())
	// Output:
	// input-tokens 0 true
	// 12s true
}

func ExampleInfo_WaitForRetry() {
	// A 429 where no bucket shows zero left.
	h := http.Header{}
	h.Set("x-ratelimit-remaining-requests", "59")
	h.Set("x-ratelimit-reset-requests", "1s")
	h.Set("x-ratelimit-remaining-tokens", "120")
	h.Set("x-ratelimit-reset-tokens", "6m0s")

	info := ratehdr.Parse(h, time.Now())
	fmt.Println(info.WaitFor())
	fmt.Println(info.WaitForRetry())
	// Output:
	// 0s false
	// 1s true
}

func ExampleTransport() {
	client := &http.Client{
		Transport: &ratehdr.Transport{
			MaxRetries: 3,
			MaxWait:    30 * time.Second,
			OnWait: func(req *http.Request, resp *http.Response, retry int, wait time.Duration) {
				fmt.Printf("%s: %d, retry %d in %v\n", req.URL.Host, resp.StatusCode, retry, wait)
			},
		},
	}
	_ = client // use client.Do as usual
}
