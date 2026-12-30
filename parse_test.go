package ratehdr

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 22, 2, 15, 0, 0, time.UTC)

func hdr(kv ...string) http.Header {
	h := http.Header{}
	for i := 0; i < len(kv); i += 2 {
		h.Add(kv[i], kv[i+1])
	}
	return h
}

func lim(name string, kind Kind, s Scheme, limit, remaining int64, reset time.Time, window time.Duration) Limit {
	return Limit{Name: name, Kind: kind, Scheme: s, Max: limit, Remaining: remaining, Used: -1, Reset: reset, Window: window}
}

func after(d time.Duration) time.Time { return now.Add(d) }

func TestParseProviders(t *testing.T) {
	tests := []struct {
		name   string
		h      http.Header
		source Scheme
		limits []Limit
		ra     time.Duration
		hasRA  bool
	}{
		{
			// Sample values from https://developers.openai.com/api/docs/guides/rate-limits
			name: "openai",
			h: hdr(
				"Retry-After", "56",
				"x-ratelimit-limit-requests", "60",
				"x-ratelimit-limit-tokens", "150000",
				"x-ratelimit-remaining-requests", "59",
				"x-ratelimit-remaining-tokens", "149984",
				"x-ratelimit-reset-requests", "1s",
				"x-ratelimit-reset-tokens", "6m0s",
				"x-ratelimit-limit-project-tokens", "60000",
				"x-ratelimit-remaining-project-tokens", "57000",
				"x-ratelimit-reset-project-tokens", "3s",
				"x-request-id", "req_123",
			),
			source: RetryAfter | OpenAI,
			limits: []Limit{
				lim("project-tokens", Tokens, OpenAI, 60000, 57000, after(3*time.Second), 0),
				lim("requests", Requests, OpenAI, 60, 59, after(time.Second), 0),
				lim("tokens", Tokens, OpenAI, 150000, 149984, after(6*time.Minute), 0),
			},
			ra: 56 * time.Second, hasRA: true,
		},
		{
			// https://learn.microsoft.com/en-us/azure/ai-foundry/openai/how-to/quota
			name: "azure openai",
			h: hdr(
				"x-ratelimit-limit-requests", "60",
				"x-ratelimit-limit-tokens", "150000",
				"x-ratelimit-remaining-requests", "59",
				"x-ratelimit-remaining-tokens", "149984",
				"x-ratelimit-reset-requests", "10",
				"x-ratelimit-reset-tokens", "300",
				"retry-after-ms", "2000",
			),
			source: RetryAfter | OpenAI,
			limits: []Limit{
				lim("requests", Requests, OpenAI, 60, 59, after(10*time.Second), 0),
				lim("tokens", Tokens, OpenAI, 150000, 149984, after(300*time.Second), 0),
			},
			ra: 2 * time.Second, hasRA: true,
		},
		{
			// https://console.groq.com/docs/rate-limits
			name: "groq",
			h: hdr(
				"retry-after", "2",
				"x-ratelimit-limit-requests", "14400",
				"x-ratelimit-limit-tokens", "18000",
				"x-ratelimit-remaining-requests", "14370",
				"x-ratelimit-remaining-tokens", "17997",
				"x-ratelimit-reset-requests", "2m59.56s",
				"x-ratelimit-reset-tokens", "7.66s",
			),
			source: RetryAfter | OpenAI,
			limits: []Limit{
				lim("requests", Requests, OpenAI, 14400, 14370, after(2*time.Minute+59560*time.Millisecond), 0),
				lim("tokens", Tokens, OpenAI, 18000, 17997, after(7660*time.Millisecond), 0),
			},
			ra: 2 * time.Second, hasRA: true,
		},
		{
			// Mistral names carry the window and send no reset.
			// https://docs.mistral.ai/resources/known-limitations
			name: "mistral",
			h: hdr(
				"x-ratelimit-limit-tokens-minute", "625000",
				"x-ratelimit-remaining-tokens-minute", "624988",
				"x-ratelimit-tokens-query-cost", "12",
				"x-ratelimit-limit-req-minute", "125",
				"x-ratelimit-limit-ocr-pages-minute", "1000",
				"x-ratelimit-remaining-ocr-pages-minute", "998",
			),
			source: OpenAI,
			limits: []Limit{
				lim("ocr-pages-minute", Kind("ocr_pages"), OpenAI, 1000, 998, time.Time{}, time.Minute),
				lim("req-minute", Requests, OpenAI, 125, -1, time.Time{}, time.Minute),
				lim("tokens-minute", Tokens, OpenAI, 625000, 624988, time.Time{}, time.Minute),
			},
		},
		{
			// https://platform.claude.com/docs/en/api/rate-limits
			name: "anthropic",
			h: hdr(
				"retry-after", "30",
				"anthropic-ratelimit-requests-limit", "50",
				"anthropic-ratelimit-requests-remaining", "0",
				"anthropic-ratelimit-requests-reset", "2026-12-22T02:15:30Z",
				"anthropic-ratelimit-tokens-limit", "120000",
				"anthropic-ratelimit-tokens-remaining", "90000",
				"anthropic-ratelimit-tokens-reset", "2026-12-22T02:15:12Z",
				"anthropic-ratelimit-input-tokens-limit", "100000",
				"anthropic-ratelimit-input-tokens-remaining", "80000",
				"anthropic-ratelimit-input-tokens-reset", "2026-12-22T02:15:12Z",
				"anthropic-ratelimit-output-tokens-limit", "20000",
				"anthropic-ratelimit-output-tokens-remaining", "10000",
				"anthropic-ratelimit-output-tokens-reset", "2026-12-22T02:15:06.5Z",
				"anthropic-priority-input-tokens-limit", "5000",
				"anthropic-priority-input-tokens-remaining", "5000",
				"anthropic-priority-input-tokens-reset", "2026-12-22T02:16:00Z",
				"anthropic-ratelimit-unified-reset", "1790000000",
				"anthropic-organization-id", "org-1",
				"request-id", "req_1",
			),
			source: RetryAfter | Anthropic,
			limits: []Limit{
				lim("input-tokens", InputTokens, Anthropic, 100000, 80000, after(12*time.Second), 0),
				lim("output-tokens", OutputTokens, Anthropic, 20000, 10000, after(6500*time.Millisecond), 0),
				lim("priority-input-tokens", InputTokens, Anthropic, 5000, 5000, after(time.Minute), 0),
				lim("requests", Requests, Anthropic, 50, 0, after(30*time.Second), 0),
				lim("tokens", Tokens, Anthropic, 120000, 90000, after(12*time.Second), 0),
			},
			ra: 30 * time.Second, hasRA: true,
		},
		{
			// https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api
			name: "github",
			h: hdr(
				"X-RateLimit-Limit", "5000",
				"X-RateLimit-Remaining", "0",
				"X-RateLimit-Used", "5000",
				"X-RateLimit-Reset", "1797906600", // 2026-12-22T02:30:00Z
				"X-RateLimit-Resource", "core",
			),
			source: XRateLimit,
			limits: []Limit{{
				Name: "core", Kind: Requests, Scheme: XRateLimit,
				Max: 5000, Remaining: 0, Used: 5000, Reset: after(15 * time.Minute),
			}},
		},
		{
			// Reset in Unix milliseconds.
			// https://openrouter.ai/docs/api-reference/limits
			name: "openrouter",
			h: hdr(
				"X-RateLimit-Limit", "20",
				"X-RateLimit-Remaining", "0",
				"X-RateLimit-Reset", "1797905760000", // 2026-12-22T02:16:00Z
			),
			source: XRateLimit,
			limits: []Limit{lim("default", Requests, XRateLimit, 20, 0, after(time.Minute), 0)},
		},
		{
			// Drafts 08-11 parameters, as sent by Cloudflare.
			// https://developers.cloudflare.com/fundamentals/api/reference/limits/
			name: "cloudflare",
			h: hdr(
				"Ratelimit", `"default";r=50;t=30`,
				"Ratelimit-Policy", `"default";q=100;w=60`,
			),
			source: IETF,
			limits: []Limit{lim("default", Requests, IETF, 100, 50, after(30*time.Second), time.Minute)},
		},
		{
			// draft-ietf-httpapi-ratelimit-headers-12 examples.
			name: "ietf draft 12",
			h: hdr(
				"RateLimit-Policy", `burst;q=100;w=60,"daily";q=1000;w=86400`,
				"RateLimit", `default;a=50;w=30, DAILY;a=0;w=3600;c=1`,
			),
			source: IETF,
			limits: []Limit{
				lim("burst", Requests, IETF, 100, -1, time.Time{}, time.Minute),
				lim("daily", Requests, IETF, 1000, 0, after(time.Hour), 24*time.Hour),
				lim("default", Requests, IETF, -1, 50, after(30*time.Second), 0),
			},
		},
		{
			name: "ietf quota unit and partition key",
			h: hdr(
				"RateLimit-Policy", `"bytes";q=1048576;qu="content-bytes";w=60;pk=:dXNlcjE=:`,
				"RateLimit", `"bytes";a=1024;pk=:dXNlcjE=:`,
			),
			source: IETF,
			limits: []Limit{lim("bytes", Kind("content_bytes"), IETF, 1048576, 1024, time.Time{}, time.Minute)},
		},
		{
			// draft-ietf-httpapi-ratelimit-headers-06 example.
			name: "ietf legacy trio",
			h: hdr(
				"RateLimit-Limit", "10",
				"RateLimit-Remaining", "1",
				"RateLimit-Reset", "7",
			),
			source: IETFLegacy,
			limits: []Limit{lim("default", Requests, IETFLegacy, 10, 1, after(7*time.Second), 0)},
		},
		{
			name: "ietf legacy with policy in limit",
			h: hdr(
				"RateLimit-Limit", "100, 100;w=60, 1000;w=3600",
				"RateLimit-Remaining", "0",
				"RateLimit-Reset", "42",
			),
			source: IETFLegacy,
			limits: []Limit{lim("default", Requests, IETFLegacy, 100, 0, after(42*time.Second), time.Minute)},
		},
		{
			name:   "nothing",
			h:      hdr("Content-Type", "application/json"),
			source: 0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Parse(tt.h, now)
			if got.Source != tt.source {
				t.Errorf("Source = %v, want %v", got.Source, tt.source)
			}
			if got.HasRetryAfter != tt.hasRA || got.RetryAfter != tt.ra {
				t.Errorf("RetryAfter = %v,%v want %v,%v", got.RetryAfter, got.HasRetryAfter, tt.ra, tt.hasRA)
			}
			if len(got.Limits) != len(tt.limits) {
				t.Fatalf("got %d limits, want %d:\n%+v", len(got.Limits), len(tt.limits), got.Limits)
			}
			for i := range tt.limits {
				g, w := got.Limits[i], tt.limits[i]
				if !g.Reset.Equal(w.Reset) {
					t.Errorf("limit %d Reset = %v, want %v", i, g.Reset, w.Reset)
				}
				g.Reset, w.Reset = time.Time{}, time.Time{}
				if !reflect.DeepEqual(g, w) {
					t.Errorf("limit %d =\n %+v\nwant\n %+v", i, g, w)
				}
			}
		})
	}
}

func TestResetHeuristic(t *testing.T) {
	tests := []struct {
		in   string
		want time.Time
		ok   bool
	}{
		{"0", now, true},
		{"30", after(30 * time.Second), true},
		{"59.70", after(59700 * time.Millisecond), true},
		{"999999999", after(999999999 * time.Second), true}, // just under the epoch threshold
		{"1797906600", time.Unix(1797906600, 0), true},
		{"1797906600.5", time.Unix(1797906600, 5e8), true},
		{"1797906600000", time.UnixMilli(1797906600000), true},
		{"20ms", after(20 * time.Millisecond), true},
		{"1h2m3.5s", after(time.Hour + 2*time.Minute + 3500*time.Millisecond), true},
		{"2026-12-22T02:15:30Z", after(30 * time.Second), true},
		{"2026-12-21T18:15:30-08:00", after(30 * time.Second), true},
		{"Tue, 22 Dec 2026 02:16:00 GMT", after(time.Minute), true},
		{"-5", time.Time{}, false},
		{"-5s", time.Time{}, false},
		{"1e9", time.Time{}, false},
		{"soon", time.Time{}, false},
		{"", time.Time{}, false},
		{"99999999999999999999", time.Time{}, false},
		{"100000000000000", time.UnixMilli(1e14), true}, // upper cap, year 5138
		{"100000000000001", time.Time{}, false},
		{"1797906600000000", time.Time{}, false},    // microseconds
		{"1797906600000000000", time.Time{}, false}, // nanoseconds
	}
	for _, tt := range tests {
		got, ok := parseReset(tt.in, now)
		if ok != tt.ok || !got.Equal(tt.want) {
			t.Errorf("parseReset(%q) = %v,%v want %v,%v", tt.in, got, ok, tt.want, tt.ok)
		}
	}
}

func TestRetryAfter(t *testing.T) {
	tests := []struct {
		name string
		h    http.Header
		want time.Duration
		ok   bool
	}{
		{"seconds", hdr("Retry-After", "120"), 2 * time.Minute, true},
		{"zero", hdr("Retry-After", "0"), 0, true},
		{"fraction", hdr("Retry-After", "1.5"), 1500 * time.Millisecond, true},
		{"http date", hdr("Retry-After", "Tue, 22 Dec 2026 02:15:15 GMT"), 15 * time.Second, true},
		{"date in past", hdr("Retry-After", "Wed, 21 Oct 2015 07:28:00 GMT"), 0, true},
		{"ms wins", hdr("Retry-After", "1", "retry-after-ms", "750"), 750 * time.Millisecond, true},
		{"bad ms falls back", hdr("Retry-After", "3", "retry-after-ms", "x"), 3 * time.Second, true},
		{"lowercase", http.Header{"retry-after": {"4"}}, 4 * time.Second, true},
		{"negative", hdr("Retry-After", "-1"), 0, false},
		{"garbage", hdr("Retry-After", "later"), 0, false},
		{"empty", hdr("Retry-After", ""), 0, false},
		{"overflow", hdr("Retry-After", "9223372036.854776"), maxDuration, true},
		{"just under max", hdr("Retry-After", "9223372030"), 9223372030 * time.Second, true},
		{"huge", hdr("Retry-After", strings.Repeat("9", 400)), maxDuration, true},
		{"huge ms", hdr("retry-after-ms", "9223372036854.776"), maxDuration, true},
		{"ms exponent rejected", hdr("retry-after-ms", "1e3"), 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info := Parse(tt.h, now)
			if info.HasRetryAfter != tt.ok || info.RetryAfter != tt.want {
				t.Errorf("got %v,%v want %v,%v", info.RetryAfter, info.HasRetryAfter, tt.want, tt.ok)
			}
			if tt.ok != info.Source.Has(RetryAfter) {
				t.Errorf("Source = %v", info.Source)
			}
		})
	}
}

func TestWaitFor(t *testing.T) {
	tests := []struct {
		name string
		h    http.Header
		want time.Duration
		ok   bool
	}{
		{"retry-after wins", hdr("Retry-After", "5", "x-ratelimit-remaining-requests", "0", "x-ratelimit-reset-requests", "1m"), 5 * time.Second, true},
		{"latest exhausted reset", hdr(
			"x-ratelimit-remaining-requests", "0", "x-ratelimit-reset-requests", "10s",
			"x-ratelimit-remaining-tokens", "0", "x-ratelimit-reset-tokens", "20s",
		), 20 * time.Second, true},
		{"only exhausted counts", hdr(
			"x-ratelimit-remaining-requests", "0", "x-ratelimit-reset-requests", "10s",
			"x-ratelimit-remaining-tokens", "500", "x-ratelimit-reset-tokens", "5m",
		), 10 * time.Second, true},
		{"reset in past", hdr("X-RateLimit-Remaining", "0", "X-RateLimit-Reset", "1797900000"), 0, true},
		{"not exhausted", hdr("x-ratelimit-remaining-requests", "3", "x-ratelimit-reset-requests", "10s"), 0, false},
		{"exhausted, no reset", hdr("x-ratelimit-remaining-tokens-minute", "0"), 0, false},
		{"reset-after", hdr("X-RateLimit-Remaining", "0", "X-RateLimit-Reset", "1797906600", "X-RateLimit-Reset-After", "2.5"), 2500 * time.Millisecond, true},
		{"ietf", hdr("RateLimit", `"x";a=0;w=9`), 9 * time.Second, true},
		{"none", hdr(), 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := Parse(tt.h, now).WaitFor()
			if got != tt.want || ok != tt.ok {
				t.Errorf("WaitFor = %v,%v want %v,%v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestIETFLegacyPolicy(t *testing.T) {
	// https://datatracker.ietf.org/doc/html/draft-ietf-httpapi-ratelimit-headers-06
	const policy = "100;w=60, 1000;w=3600"
	for _, tt := range []struct {
		name, limit, policy string
		max                 int64
		window              time.Duration
	}{
		{"first quota matches", "100", policy, 100, time.Minute},
		{"second quota matches", "1000", policy, 1000, time.Hour},
		{"no quota matches", "200", policy, 200, 0},
		{"window in limit wins", "100, 100;w=30", policy, 100, 30 * time.Second},
		{"zero window", "100", "100;w=0", 100, 0},
		{"negative window", "100", "100;w=-1", 100, 0},
		{"decimal window", "100", "100;w=60.5", 100, 0},
		{"decimal quota", "100", "100.0;w=60", 100, 0},
		{"malformed policy", "100", "100;w=60, 1000;w=", 100, 0},
		{"mixed policy", "100", `100;w=60, "daily";q=1000;w=86400`, 100, 0},
		{"string params", "100", `100;w=60;comment="fixed window"`, 100, time.Minute},
		{"extra params", "12", `12;w=1;burst=1000;policy="leaky bucket"`, 12, time.Second},
		{"zero quota", "0", "0;w=60", 0, time.Minute},
		{"same quota same window", "100", "100;w=60, 100;w=60", 100, time.Minute},
		{"same quota other window", "100", "100;w=1, 100;w=3600", 100, 0},
		{"huge window", "100", "100;w=999999999999999", 100, 0},
		{"uppercase key", "100", "100;W=60", 100, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			checkLimits(t, hdr(
				"RateLimit-Limit", tt.limit,
				"RateLimit-Remaining", "1",
				"RateLimit-Reset", "7",
				"RateLimit-Policy", tt.policy,
			), IETFLegacy, []Limit{lim("default", Requests, IETFLegacy, tt.max, 1, after(7*time.Second), tt.window)})
		})
	}
}

func TestIETFLegacyPolicyMultipleFieldLines(t *testing.T) {
	checkLimits(t, hdr(
		"RateLimit-Limit", "1000",
		"RateLimit-Policy", "100;w=60",
		"RateLimit-Policy", "1000;w=3600",
	), IETFLegacy, []Limit{lim("default", Requests, IETFLegacy, 1000, -1, time.Time{}, time.Hour)})
}

func TestIETFNamedPolicyWithLegacyTrio(t *testing.T) {
	checkLimits(t, hdr(
		"RateLimit-Policy", `"burst";q=100;w=60`,
		"RateLimit-Limit", "100",
		"RateLimit-Remaining", "1",
		"RateLimit-Reset", "7",
	), IETF|IETFLegacy, []Limit{
		lim("burst", Requests, IETF, 100, -1, time.Time{}, time.Minute),
		lim("default", Requests, IETFLegacy, 100, 1, after(7*time.Second), 0),
	})
}

func TestIETFMalformedIgnored(t *testing.T) {
	for _, v := range []string{
		`"a";r=1,`,
		`"a";r=1 "b";r=2`,
		`10;w=1`, // draft-06 style policy item, not a token or string
		`"unterminated;r=1`,
		`(inner list);r=1`,
		`"a";R=1`,
	} {
		info := Parse(hdr("RateLimit", v), now)
		if len(info.Limits) != 0 {
			t.Errorf("RateLimit %q: got %+v, want nothing", v, info.Limits)
		}
	}
	// Empty identifiers are skipped.
	if info := Parse(hdr("RateLimit-Policy", `"";q=0`, "RateLimit", `"";a=1`), now); len(info.Limits) != 0 {
		t.Errorf("empty id: got %+v", info.Limits)
	}
	// Missing required parameter skips only that item.
	info := Parse(hdr("RateLimit", `"a";w=1, "b";a=2`), now)
	if len(info.Limits) != 1 || info.Limits[0].Name != "b" {
		t.Errorf("got %+v", info.Limits)
	}
}

func TestIETFMultipleFieldLines(t *testing.T) {
	h := hdr("RateLimit", `"a";a=1`, "RateLimit", `"b";a=2`)
	info := Parse(h, now)
	if len(info.Limits) != 2 {
		t.Fatalf("got %+v", info.Limits)
	}
}

func TestCountParsing(t *testing.T) {
	for in, want := range map[string]int64{"5": 5, " 7 ": 7, "100.0": 100, "1.5": -1, "-3": -1, "abc": -1} {
		if got := parseCount(in); got != want {
			t.Errorf("parseCount(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestKindOf(t *testing.T) {
	for in, want := range map[string]Kind{
		"requests":               Requests,
		"req-minute":             Requests,
		"tokens":                 Tokens,
		"tokens_usage_based":     Tokens,
		"project-tokens":         Tokens,
		"input-tokens":           InputTokens,
		"priority-output-tokens": OutputTokens,
		"fast-input-tokens":      InputTokens,
		"content-bytes":          Kind("content_bytes"),
		"images":                 Kind("images"),
		"concurrent-requests":    ConcurrentRequests,
	} {
		if got := kindOf(in); got != want {
			t.Errorf("kindOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSchemeString(t *testing.T) {
	if s := (RetryAfter | Anthropic).String(); s != "retry-after|anthropic" {
		t.Errorf("got %q", s)
	}
	if s := Scheme(0).String(); s != "none" {
		t.Errorf("got %q", s)
	}
	if Scheme(0).Has(0) {
		t.Error("Has(0) should be false")
	}
}

func TestFind(t *testing.T) {
	info := Parse(hdr("x-ratelimit-remaining-tokens", "9", "x-ratelimit-remaining-requests", "1"), now)
	l, ok := info.Find(Tokens)
	if !ok || l.Remaining != 9 {
		t.Errorf("Find(Tokens) = %+v,%v", l, ok)
	}
	if _, ok := info.Find(InputTokens); ok {
		t.Error("Find(InputTokens) should miss")
	}
}

func TestEmptyValuesSkipped(t *testing.T) {
	h := hdr("x-ratelimit-remaining-requests", "", "x-ratelimit-remaining-requests", "4")
	info := Parse(h, now)
	if len(info.Limits) != 1 || info.Limits[0].Remaining != 4 {
		t.Errorf("got %+v", info.Limits)
	}
	if info := Parse(hdr("x-ratelimit-remaining-requests", "n/a"), now); len(info.Limits) != 0 {
		t.Errorf("got %+v", info.Limits)
	}
}

func TestIETFConcurrentRequests(t *testing.T) {
	info := Parse(hdr("RateLimit-Policy", `"conc";q=10;qu="concurrent-requests"`, "RateLimit", `"conc";a=0`), now)
	if len(info.Limits) != 1 || info.Limits[0].Kind != ConcurrentRequests || info.Limits[0].Max != 10 {
		t.Fatalf("got %+v", info.Limits)
	}
	if _, ok := info.Find(Requests); ok {
		t.Error("concurrent-requests should not count as Requests")
	}
}

func TestWaitForRetry(t *testing.T) {
	tests := []struct {
		name string
		h    http.Header
		want time.Duration
		ok   bool
	}{
		{"retry-after wins", hdr("Retry-After", "7", "x-ratelimit-reset-tokens", "2s"), 7 * time.Second, true},
		{"exhausted wins", hdr("x-ratelimit-remaining-tokens", "0", "x-ratelimit-reset-tokens", "9s", "x-ratelimit-remaining-requests", "5", "x-ratelimit-reset-requests", "1s"), 9 * time.Second, true},
		{"earliest reset", hdr("x-ratelimit-remaining-tokens", "100", "x-ratelimit-reset-tokens", "6m0s", "x-ratelimit-remaining-requests", "5", "x-ratelimit-reset-requests", "1s"), time.Second, true},
		{"past resets ignored", hdr("anthropic-ratelimit-requests-remaining", "3", "anthropic-ratelimit-requests-reset", "2026-12-22T02:14:00Z"), 0, false},
		{"nothing", hdr("Content-Type", "text/plain"), 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := Parse(tt.h, now).WaitForRetry()
			if got != tt.want || ok != tt.ok {
				t.Errorf("got %v,%v want %v,%v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestDuplicateKeysDeterministic(t *testing.T) {
	for i := 0; i < 20; i++ {
		info := Parse(http.Header{"retry-after": {"9"}, "Retry-After": {"1"}, "RETRY-AFTER": {"5"}}, now)
		if info.RetryAfter != time.Second {
			t.Fatalf("canonical key should win, got %v", info.RetryAfter)
		}
		info = Parse(http.Header{"retry-after": {"9"}, "RETRY-AFTER": {"5"}}, now)
		if info.RetryAfter != 5*time.Second {
			t.Fatalf("sorted order should win, got %v", info.RetryAfter)
		}
	}
}

func TestJoinedValues(t *testing.T) {
	// Some clients and proxies join repeated lines with ", ".
	ra := func(h http.Header) time.Duration {
		t.Helper()
		info := Parse(h, now)
		if !info.HasRetryAfter {
			t.Fatalf("no Retry-After for %v", h)
		}
		return info.RetryAfter
	}
	date := "Tue, 22 Dec 2026 02:15:30 GMT"
	for _, c := range []struct {
		h    http.Header
		want time.Duration
	}{
		{hdr("Retry-After", "5, 5"), 5 * time.Second},
		{hdr("retry-after", " , 7, 9"), 7 * time.Second},
		{hdr("retry-after-ms", "250, 250"), 250 * time.Millisecond},
		{hdr("Retry-After", date), 30 * time.Second},
		{hdr("Retry-After", date+", "+date), 30 * time.Second},
		{hdr("Retry-After", date+", 5"), 30 * time.Second},
		{hdr("Retry-After", "Tuesday, 22-Dec-26 02:15:40 GMT, Tuesday, 22-Dec-26 02:15:40 GMT"), 40 * time.Second},
		{hdr("Retry-After", "Tue Dec 22 02:15:50 2026, Tue Dec 22 02:15:50 2026"), 50 * time.Second},
		{hdr("Retry-After", "tue, 22 dec 2026 02:15:30 GMT"), 30 * time.Second},
	} {
		if got := ra(c.h); got != c.want {
			t.Errorf("%v: RetryAfter = %v, want %v", c.h, got, c.want)
		}
	}

	checkLimits(t, hdr(
		"X-RateLimit-Limit", "60, 60",
		"X-RateLimit-Remaining", "0, 0",
		"X-RateLimit-Reset", "1797905760, 1797905760",
		"X-RateLimit-Resource", "core, core",
	), XRateLimit, []Limit{lim("core", Requests, XRateLimit, 60, 0, after(time.Minute), 0)})
	at := "Tue, 22 Dec 2026 02:16:00 GMT"
	checkLimits(t, hdr("X-RateLimit-Remaining", "0", "X-RateLimit-Reset", at+", "+at), XRateLimit,
		[]Limit{lim("default", Requests, XRateLimit, -1, 0, after(time.Minute), 0)})
	checkLimits(t, hdr("x-ratelimit-remaining-tokens", "10, 10", "x-ratelimit-reset-tokens", "6m0s, 6m0s"), OpenAI,
		[]Limit{lim("tokens", Tokens, OpenAI, -1, 10, after(6*time.Minute), 0)})
	an := Parse(hdr(
		"anthropic-ratelimit-requests-remaining", "3, 3",
		"anthropic-ratelimit-requests-reset", "2026-12-22T02:16:00Z, 2026-12-22T02:16:00Z",
	), now)
	if len(an.Limits) != 1 || an.Limits[0].Remaining != 3 || !an.Limits[0].Reset.Equal(after(time.Minute)) {
		t.Errorf("anthropic joined: %+v", an.Limits)
	}

	// Lists are read whole.
	ietf := Parse(hdr("RateLimit", `"a";r=1;t=5, "b";r=2`, "RateLimit-Policy", `"a";q=10, "b";q=20`), now)
	if len(ietf.Limits) != 2 || ietf.Limits[0].Name != "a" || ietf.Limits[1].Max != 20 {
		t.Errorf("ietf lists: %+v", ietf.Limits)
	}
	legacy := Parse(hdr("RateLimit-Limit", "100, 100;w=60", "RateLimit-Remaining", "40, 40"), now)
	if len(legacy.Limits) != 1 || legacy.Limits[0].Window != time.Minute || legacy.Limits[0].Remaining != 40 {
		t.Errorf("legacy list: %+v", legacy.Limits)
	}
}

func TestSplitJoined(t *testing.T) {
	for _, c := range []struct {
		name, value string
		want        []string
	}{
		{"retry-after", "5", []string{"5"}},
		{"retry-after", "5, 6", []string{"5", " 6"}},
		{"retry-after", "5, Wed", []string{"5", " Wed"}},
		{"retry-after", "Wed", []string{"Wed"}},
		{"retry-after", "Wed,", []string{"Wed,"}},
		{"ratelimit-limit", "1, 1;w=1", []string{"1, 1;w=1"}},
		{"ratelimit-policy", "a, b", []string{"a, b"}},
		{"link", "<a>, <b>", []string{"<a>, <b>"}},
	} {
		if got := splitJoined(c.name, c.value); !reflect.DeepEqual(got, c.want) {
			t.Errorf("splitJoined(%q, %q) = %q, want %q", c.name, c.value, got, c.want)
		}
	}
}
