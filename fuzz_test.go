package ratehdr

import (
	"net/http"
	"testing"
)

func FuzzParse(f *testing.F) {
	seeds := [][2]string{
		{"Retry-After", "120"},
		{"Retry-After", "Wed, 21 Oct 2015 07:28:00 GMT"},
		{"retry-after-ms", "2000"},
		{"x-ratelimit-reset-tokens", "6m0s"},
		{"x-ratelimit-reset-requests", "2m59.56s"},
		{"x-ratelimit-reset", "1797905760000"},
		{"anthropic-ratelimit-tokens-reset", "2026-12-22T02:15:30Z"},
		{"RateLimit", `default;a=50;w=30, "daily";a=0;w=3600;c=1`},
		{"RateLimit-Policy", `burst;q=100;w=60,"daily";q=1000;w=86400;pk=:YWJj:`},
		{"RateLimit-Limit", "100, 100;w=60"},
		{"RateLimit-Policy", "100;w=60, 1000;w=3600;comment=\"x\""},
		{"Retry-After", "9223372036.854776"},
		{"retry-after-ms", "9223372036854.776"},
		{"x-ratelimit-reset", "1797906600000000"},
		{"X-RateLimit-Requests-Reset", "1797908100000"},
		{"x-rate-limit-reset", "1797906600"},
		{"x-user-limit-24hour-remaining", "0"},
		{"X-HubSpot-RateLimit-Interval-Milliseconds", "10000"},
		{"X-Shopify-Shop-Api-Call-Limit", "32/40"},
	}
	for _, s := range seeds {
		f.Add(s[0], s[1])
	}
	f.Fuzz(func(t *testing.T, name, value string) {
		h := http.Header{}
		h[name] = []string{value}
		h["X-Ratelimit-Remaining-Requests"] = []string{"0"}
		info := Parse(h, now)
		for _, l := range info.Limits {
			if l.Max < -1 || l.Remaining < -1 || l.Used < -1 || l.Window < 0 {
				t.Fatalf("bad limit %+v", l)
			}
			if l.Name == "" {
				t.Fatalf("empty name %+v", l)
			}
		}
		if info.HasRetryAfter && info.RetryAfter < 0 {
			t.Fatalf("negative RetryAfter %v", info.RetryAfter)
		}
		if d, ok := info.WaitFor(); ok && d < 0 {
			t.Fatalf("negative wait %v", d)
		}
		if d, ok := info.WaitForRetry(); ok && d < 0 {
			t.Fatalf("negative retry wait %v", d)
		}
		_ = info.Source.String()
	})
}
