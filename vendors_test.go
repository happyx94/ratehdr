package ratehdr

import (
	"math"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func unixS(d time.Duration) string  { return strconv.FormatInt(after(d).Unix(), 10) }
func unixMs(d time.Duration) string { return strconv.FormatInt(after(d).UnixMilli(), 10) }

func checkLimits(t *testing.T, h http.Header, source Scheme, want []Limit) Info {
	t.Helper()
	got := Parse(h, now)
	if got.Source != source {
		t.Errorf("Source = %v, want %v", got.Source, source)
	}
	if len(got.Limits) != len(want) {
		t.Fatalf("got %d limits, want %d:\n%+v", len(got.Limits), len(want), got.Limits)
	}
	for i := range want {
		g, w := got.Limits[i], want[i]
		if !g.Reset.Equal(w.Reset) {
			t.Errorf("limit %d Reset = %v, want %v", i, g.Reset, w.Reset)
		}
		g.Reset, w.Reset = time.Time{}, time.Time{}
		if !reflect.DeepEqual(g, w) {
			t.Errorf("limit %d =\n %+v\nwant\n %+v", i, g, w)
		}
	}
	return got
}

func TestLinear(t *testing.T) {
	// Header names from https://linear.app/developers/rate-limiting; resets
	// are Unix milliseconds.
	h := hdr(
		"X-RateLimit-Requests-Limit", "2500",
		"X-RateLimit-Requests-Remaining", "2499",
		"X-RateLimit-Requests-Reset", unixMs(time.Hour),
		"X-Complexity", "66",
		"X-RateLimit-Complexity-Limit", "3000000",
		"X-RateLimit-Complexity-Remaining", "2999934",
		"X-RateLimit-Complexity-Reset", unixMs(time.Hour),
	)
	checkLimits(t, h, XRateLimitNamed, []Limit{
		lim("complexity", Kind("complexity"), XRateLimitNamed, 3000000, 2999934, after(time.Hour), 0),
		lim("requests", Requests, XRateLimitNamed, 2500, 2499, after(time.Hour), 0),
	})
}

func TestLinearEndpointLimit(t *testing.T) {
	h := hdr(
		"Retry-After", "30",
		"X-RateLimit-Requests-Limit", "2500",
		"X-RateLimit-Requests-Remaining", "2400",
		"X-RateLimit-Requests-Reset", unixMs(time.Hour),
		"X-RateLimit-Complexity-Remaining", "2999934",
		"X-RateLimit-Endpoint-Requests-Limit", "10",
		"X-RateLimit-Endpoint-Requests-Remaining", "0",
		"X-RateLimit-Endpoint-Requests-Reset", unixMs(30*time.Second),
		"X-RateLimit-Endpoint-Name", "issueCreate",
	)
	info := checkLimits(t, h, RetryAfter|XRateLimitNamed, []Limit{
		lim("complexity", Kind("complexity"), XRateLimitNamed, -1, 2999934, time.Time{}, 0),
		lim("issueCreate", Requests, XRateLimitNamed, 10, 0, after(30*time.Second), 0),
		lim("requests", Requests, XRateLimitNamed, 2500, 2400, after(time.Hour), 0),
	})
	if d, ok := info.WaitFor(); !ok || d != 30*time.Second {
		t.Errorf("WaitFor = %v, %v", d, ok)
	}
}

func TestLinearEndpointNameFallback(t *testing.T) {
	h := hdr("X-RateLimit-Endpoint-Requests-Remaining", "3")
	want := []Limit{lim("endpoint-requests", Requests, XRateLimitNamed, -1, 3, time.Time{}, 0)}
	checkLimits(t, h, XRateLimitNamed, want)
	for _, name := range []string{"", "has space", "issue/create", strings.Repeat("a", 65)} {
		h.Set("X-RateLimit-Endpoint-Name", name)
		checkLimits(t, h, XRateLimitNamed, want)
	}
	checkLimits(t, hdr("X-RateLimit-Endpoint-Name", "issueCreate"), 0, nil)
}

func TestLinearEndpointNameClash(t *testing.T) {
	// A name equal to another bucket keeps the default so Name stays unique.
	for _, name := range []string{"requests", "Requests"} {
		h := hdr(
			"X-RateLimit-Requests-Remaining", "5",
			"X-RateLimit-Endpoint-Requests-Remaining", "3",
			"X-RateLimit-Endpoint-Name", name,
		)
		checkLimits(t, h, XRateLimitNamed, []Limit{
			lim("endpoint-requests", Requests, XRateLimitNamed, -1, 3, time.Time{}, 0),
			lim("requests", Requests, XRateLimitNamed, -1, 5, time.Time{}, 0),
		})
	}
}

func TestLinearEndpointNameJoined(t *testing.T) {
	// The endpoint name must not change the kind or imply a window.
	h := http.Header{
		"x-ratelimit-endpoint-name":               {" , Tokens-minute, issueCreate"},
		"X-RATELIMIT-ENDPOINT-REQUESTS-REMAINING": {"3, 2"},
	}
	checkLimits(t, h, XRateLimitNamed, []Limit{
		lim("Tokens-minute", Requests, XRateLimitNamed, -1, 3, time.Time{}, 0),
	})
}

func TestNamedLeavesOtherFormsAlone(t *testing.T) {
	// OpenAI, Mistral, Cerebras, GitHub, Discord and Fireworks keys all start
	// with x-ratelimit- and none of them may show up as a name-first bucket.
	base := []string{
		"x-ratelimit-limit-requests", "60",
		"x-ratelimit-remaining-requests", "59",
		"x-ratelimit-reset-requests", "1s",
		"x-ratelimit-reset-requests-day", "1h",
		"x-ratelimit-limit-ocr-pages-minute", "100",
		"x-ratelimit-remaining-ocr-pages-minute", "90",
		"x-ratelimit-limit", "5000",
		"x-ratelimit-remaining", "4999",
		"x-ratelimit-used", "1",
		"x-ratelimit-reset-after", "12",
		"x-ratelimit-resource", "core",
	}
	extra := []string{
		"x-ratelimit-bucket", "abc",
		"x-ratelimit-global", "true",
		"x-ratelimit-scope", "user",
		"x-ratelimit-over-limit", "1",
		"x-ratelimit-", "1",
		"x-ratelimit--limit", "1",
	}
	want := Parse(hdr(base...), now)
	got := Parse(hdr(append(append([]string{}, base...), extra...)...), now)
	if got.Source.Has(XRateLimitNamed) || got.Source != OpenAI|XRateLimit {
		t.Fatalf("Source = %v, limits %+v", got.Source, got.Limits)
	}
	if !reflect.DeepEqual(got.Limits, want.Limits) {
		t.Errorf("limits changed:\n %+v\nwant\n %+v", got.Limits, want.Limits)
	}
	var names []string
	for _, l := range got.Limits {
		names = append(names, l.Scheme.String()+":"+l.Name)
	}
	wantNames := []string{"openai:ocr-pages-minute", "openai:requests", "openai:requests-day", "x-ratelimit:core"}
	if !reflect.DeepEqual(names, wantNames) {
		t.Errorf("names = %v, want %v", names, wantNames)
	}
	for _, v := range []string{"yes", "1"} {
		if l := Parse(hdr("X-Ratelimit-Over-Limit", v), now).Limits; len(l) != 0 {
			t.Errorf("over-limit %q: %+v", v, l)
		}
	}
}

func TestX(t *testing.T) {
	// X API: per-endpoint window plus the 24-hour app and user limits on posting
	// endpoints. Resets are Unix seconds.
	h := hdr(
		"x-rate-limit-limit", "100",
		"x-rate-limit-remaining", "99",
		"x-rate-limit-reset", unixS(15*time.Minute),
		"x-app-limit-24hour-limit", "10000",
		"x-app-limit-24hour-remaining", "9998",
		"x-app-limit-24hour-reset", unixS(20*time.Hour),
		"x-user-limit-24hour-limit", "100",
		"x-user-limit-24hour-remaining", "0",
		"x-user-limit-24hour-reset", unixS(5*time.Hour),
	)
	info := checkLimits(t, h, XRateLimitDashed, []Limit{
		lim("app-24hour", Requests, XRateLimitDashed, 10000, 9998, after(20*time.Hour), 24*time.Hour),
		lim("default", Requests, XRateLimitDashed, 100, 99, after(15*time.Minute), 0),
		lim("user-24hour", Requests, XRateLimitDashed, 100, 0, after(5*time.Hour), 24*time.Hour),
	})
	// The endpoint window has room, but the daily user cap is spent.
	if d, ok := info.WaitFor(); !ok || d != 5*time.Hour {
		t.Errorf("WaitFor = %v, %v", d, ok)
	}
}

func TestXOnlyResetOrGarbage(t *testing.T) {
	checkLimits(t, hdr("X-Rate-Limit-Reset", unixS(time.Minute)), XRateLimitDashed, []Limit{
		lim("default", Requests, XRateLimitDashed, -1, -1, after(time.Minute), 0),
	})
	checkLimits(t, hdr("X-Rate-Limit-Limit", "lots", "x-app-limit-24hour-reset", "soon"), 0, nil)
}

func TestHubSpot(t *testing.T) {
	// Header names from
	// https://developers.hubspot.com/docs/developer-tooling/platform/usage-guidelines
	// The -Secondly pair is deprecated and skipped.
	h := hdr(
		"X-HubSpot-RateLimit-Daily", "1000000",
		"X-HubSpot-RateLimit-Daily-Remaining", "999999",
		"X-HubSpot-RateLimit-Interval-Milliseconds", "10000",
		"X-HubSpot-RateLimit-Max", "190",
		"X-HubSpot-RateLimit-Remaining", "189",
		"X-HubSpot-RateLimit-Secondly", "19",
		"X-HubSpot-RateLimit-Secondly-Remaining", "18",
	)
	info := checkLimits(t, h, HubSpot, []Limit{
		lim("daily", Requests, HubSpot, 1000000, 999999, time.Time{}, 24*time.Hour),
		lim("interval", Requests, HubSpot, 190, 189, time.Time{}, 10*time.Second),
	})
	if _, ok := info.WaitFor(); ok {
		t.Error("WaitFor should have no answer without reset times")
	}
}

func TestHubSpotOAuthAndBadInterval(t *testing.T) {
	// OAuth responses carry no daily pair.
	checkLimits(t, hdr(
		"X-HubSpot-RateLimit-Max", "110",
		"X-HubSpot-RateLimit-Remaining", "0",
		"X-HubSpot-RateLimit-Interval-Milliseconds", "-5",
	), HubSpot, []Limit{
		lim("interval", Requests, HubSpot, 110, 0, time.Time{}, 0),
	})
	checkLimits(t, hdr("X-HubSpot-RateLimit-Max", "x", "X-HubSpot-RateLimit-Daily", ""), 0, nil)
}

func TestShopify(t *testing.T) {
	// https://shopify.dev/docs/api/admin-rest/usage/rate-limits
	want := lim("default", Requests, Shopify, 40, 8, time.Time{}, 0)
	want.Used = 32
	checkLimits(t, hdr("X-Shopify-Shop-Api-Call-Limit", "32/40"), Shopify, []Limit{want})

	full := lim("default", Requests, Shopify, 40, 0, time.Time{}, 0)
	full.Used = 40
	info := checkLimits(t, hdr("X-Shopify-Shop-Api-Call-Limit", " 40 / 40 ", "Retry-After", "2.0"), RetryAfter|Shopify, []Limit{full})
	if d, ok := info.WaitFor(); !ok || d != 2*time.Second {
		t.Errorf("WaitFor = %v, %v", d, ok)
	}

	over := lim("default", Requests, Shopify, 40, 0, time.Time{}, 0)
	over.Used = 41
	checkLimits(t, hdr("X-Shopify-Shop-Api-Call-Limit", "41/40"), Shopify, []Limit{over})

	for _, v := range []string{"40", "a/40", "32/", "/40", "-1/40", "32/40/2", "40/0"} {
		if got := Parse(hdr("X-Shopify-Shop-Api-Call-Limit", v), now); len(got.Limits) != 0 {
			t.Errorf("%q: got %+v", v, got.Limits)
		}
	}
}

func TestNewSchemeStrings(t *testing.T) {
	s := XRateLimit | XRateLimitNamed | XRateLimitDashed | HubSpot | Shopify | Zendesk
	if got := s.String(); got != "x-ratelimit|x-ratelimit-named|x-rate-limit|hubspot|shopify|zendesk" {
		t.Errorf("got %q", got)
	}
}

func TestMixedSortOrder(t *testing.T) {
	// One response with several families: limits come out by scheme, then name.
	h := hdr(
		"X-Shopify-Shop-Api-Call-Limit", "1/40",
		"x-rate-limit-remaining", "5",
		"X-RateLimit-Requests-Remaining", "7",
		"x-ratelimit-remaining", "9",
		"X-HubSpot-RateLimit-Remaining", "3",
	)
	got := Parse(h, now)
	var order []Scheme
	for _, l := range got.Limits {
		order = append(order, l.Scheme)
	}
	want := []Scheme{XRateLimit, XRateLimitNamed, XRateLimitDashed, HubSpot, Shopify}
	if !reflect.DeepEqual(order, want) {
		t.Errorf("order = %v, want %v", order, want)
	}
}

func gitlab(name string, limit, remaining, used int64, reset time.Time) Limit {
	return Limit{Name: name, Kind: Requests, Scheme: IETFLegacy, Max: limit, Remaining: remaining, Used: used, Reset: reset}
}

func TestGitLab(t *testing.T) {
	// Header set from https://docs.gitlab.com/administration/settings/user_and_ip_rate_limits/
	// and lib/gitlab/rack_attack/request_throttle_data.rb.
	h := hdr(
		"RateLimit-Name", "throttle_authenticated_api",
		"RateLimit-Limit", "2000",
		"RateLimit-Observed", "67",
		"RateLimit-Remaining", "1933",
		"RateLimit-Reset", unixS(30*time.Second),
	)
	checkLimits(t, h, IETFLegacy, []Limit{
		gitlab("throttle_authenticated_api", 2000, 1933, 67, after(30*time.Second)),
	})
}

func TestGitLabRoundedLimit(t *testing.T) {
	// Self-managed defaults: 7200 requests per 3600s. GitLab rounds
	// RateLimit-Limit to a per-minute figure (120) but counts Remaining
	// against the real limit, so Max comes from Remaining + Observed.
	h := hdr(
		"RateLimit-Name", "throttle_authenticated_api",
		"RateLimit-Limit", "120",
		"RateLimit-Observed", "50",
		"RateLimit-Remaining", "7150",
		"RateLimit-Reset", unixS(20*time.Minute),
	)
	checkLimits(t, h, IETFLegacy, []Limit{
		gitlab("throttle_authenticated_api", 7200, 7150, 50, after(20*time.Minute)),
	})

	// A period shorter than a minute rounds the other way: 10 per 30s is
	// sent as 20.
	h = hdr(
		"RateLimit-Limit", "20",
		"RateLimit-Observed", "4",
		"RateLimit-Remaining", "6",
	)
	checkLimits(t, h, IETFLegacy, []Limit{gitlab("default", 10, 6, 4, time.Time{})})
}

func TestGitLabThrottled(t *testing.T) {
	// Over the limit: Remaining is 0, so the real limit can't be recovered
	// and the sent figure stays.
	reset := now.Add(30 * time.Second).UTC().Truncate(time.Second)
	h := hdr(
		"Retry-After", "30",
		"RateLimit-Name", "throttle_unauthenticated_api",
		"RateLimit-Limit", "60",
		"RateLimit-Observed", "67",
		"RateLimit-Remaining", "0",
		"RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10),
		"RateLimit-ResetTime", reset.Format(http.TimeFormat),
	)
	info := checkLimits(t, h, IETFLegacy|RetryAfter, []Limit{
		gitlab("throttle_unauthenticated_api", 60, 0, 67, reset),
	})
	if wait, ok := info.WaitFor(); !ok || wait != 30*time.Second {
		t.Errorf("WaitFor = %v, %v; want 30s, true", wait, ok)
	}
}

func TestGitLabResetTimeFallback(t *testing.T) {
	reset := now.Add(time.Minute).UTC().Truncate(time.Second)
	h := hdr(
		"RateLimit-Limit", "60",
		"RateLimit-Remaining", "0",
		"RateLimit-ResetTime", reset.Format(http.TimeFormat),
	)
	checkLimits(t, h, IETFLegacy, []Limit{gitlab("default", 60, 0, -1, reset)})

	// A joined HTTP-date is split back without cutting the date in half.
	at := reset.Format(http.TimeFormat)
	h = hdr("RateLimit-Limit", "60", "RateLimit-Remaining", "0", "RateLimit-ResetTime", at+", "+at)
	checkLimits(t, h, IETFLegacy, []Limit{gitlab("default", 60, 0, -1, reset)})
}

func TestJoinedValuesInNewFamilies(t *testing.T) {
	info := Parse(hdr(
		"X-Shopify-Shop-Api-Call-Limit", "32/40, 32/40",
		"x-rate-limit-remaining", "5, 5",
		"x-user-limit-24hour-remaining", "0, 0",
		"X-HubSpot-RateLimit-Remaining", "3, 3",
		"X-RateLimit-Requests-Remaining", "7, 7",
		"Zendesk-RateLimit-Tickets-Index", "total=100; remaining=99; resets=10, total=100; remaining=99; resets=10",
	), now)
	var got []int64
	for _, l := range info.Limits {
		got = append(got, l.Remaining)
	}
	if want := []int64{7, 5, 0, 3, 8, 99}; !reflect.DeepEqual(got, want) {
		t.Errorf("remaining = %v, want %v", got, want)
	}
}

func TestLegacyNameValidated(t *testing.T) {
	for _, n := range []string{"has space", "semi;colon", strings.Repeat("a", 65), "caf\u00e9"} {
		h := hdr("RateLimit-Name", n, "RateLimit-Limit", "10", "RateLimit-Remaining", "5")
		checkLimits(t, h, IETFLegacy, []Limit{lim("default", Requests, IETFLegacy, 10, 5, time.Time{}, 0)})
	}
	// Name alone, with no limit headers, is not a limit.
	if got := Parse(hdr("RateLimit-Name", "x"), now); len(got.Limits) != 0 {
		t.Errorf("got %+v, want no limits", got.Limits)
	}
}

func TestLegacyWithoutObservedUnchanged(t *testing.T) {
	// Servers that don't send RateLimit-Observed parse as before, even when
	// Remaining exceeds Limit.
	h := hdr("RateLimit-Limit", "100, 100;w=60", "RateLimit-Remaining", "150")
	checkLimits(t, h, IETFLegacy, []Limit{lim("default", Requests, IETFLegacy, 100, 150, time.Time{}, time.Minute)})
}

func TestGitLabEdgeCases(t *testing.T) {
	// The w parameter described the rounded figure, so it goes when Max changes.
	h := hdr("RateLimit-Limit", "120, 120;w=60", "RateLimit-Observed", "50", "RateLimit-Remaining", "7150")
	checkLimits(t, h, IETFLegacy, []Limit{gitlab("default", 7200, 7150, 50, time.Time{})})

	// When the sum matches the sent limit, the window stays.
	h = hdr("RateLimit-Limit", "100, 100;w=60", "RateLimit-Observed", "40", "RateLimit-Remaining", "60")
	want := gitlab("default", 100, 60, 40, time.Time{})
	want.Window = time.Minute
	checkLimits(t, h, IETFLegacy, []Limit{want})

	// A sum that would overflow keeps the sent limit.
	h = hdr("RateLimit-Limit", "120", "RateLimit-Observed", "1", "RateLimit-Remaining", "9223372036854775807")
	checkLimits(t, h, IETFLegacy, []Limit{gitlab("default", 120, math.MaxInt64, 1, time.Time{})})

	// A bad Observed is ignored.
	h = hdr("RateLimit-Limit", "120", "RateLimit-Observed", "lots", "RateLimit-Remaining", "7150")
	checkLimits(t, h, IETFLegacy, []Limit{gitlab("default", 120, 7150, -1, time.Time{})})

	// Observed without Remaining is reported but can't fix Max.
	h = hdr("RateLimit-Limit", "120", "RateLimit-Observed", "50")
	checkLimits(t, h, IETFLegacy, []Limit{gitlab("default", 120, -1, 50, time.Time{})})

	// A name joined by a proxy uses the first value.
	h = hdr("RateLimit-Name", "throttle_authenticated_api, throttle_authenticated_api", "RateLimit-Limit", "10", "RateLimit-Remaining", "5")
	checkLimits(t, h, IETFLegacy, []Limit{gitlab("throttle_authenticated_api", 10, 5, -1, time.Time{})})
}

func TestDiscord(t *testing.T) {
	// https://docs.discord.com/developers/topics/rate-limits
	// X-RateLimit-Reset-After wins over the absolute reset, and the bucket id
	// names the limit.
	h := hdr(
		"X-RateLimit-Limit", "5",
		"X-RateLimit-Remaining", "0",
		"X-RateLimit-Reset", unixS(time.Hour), // a skewed clock would show this
		"X-RateLimit-Reset-After", "1.250",
		"X-RateLimit-Bucket", "abcd1234",
	)
	info := checkLimits(t, h, XRateLimit, []Limit{
		lim("abcd1234", Requests, XRateLimit, 5, 0, after(1250*time.Millisecond), 0),
	})
	if d, ok := info.WaitFor(); !ok || d != 1250*time.Millisecond {
		t.Errorf("WaitFor = %v, %v", d, ok)
	}

	if info.Global || info.Scope != "" {
		t.Errorf("no 429 headers, got Global %v Scope %q", info.Global, info.Scope)
	}

	// A global 429 carries Retry-After, Global and Scope. They add no limit.
	g := Parse(hdr("Retry-After", "65", "X-RateLimit-Global", "true", "X-RateLimit-Scope", "global"), now)
	if g.Source != RetryAfter || len(g.Limits) != 0 || g.RetryAfter != 65*time.Second || !g.Global || g.Scope != "global" {
		t.Errorf("global 429: %+v", g)
	}

	// Per-route and shared 429s keep the route headers and are not global.
	u := Parse(hdr("Retry-After", "2", "X-RateLimit-Limit", "10", "X-RateLimit-Remaining", "0",
		"X-RateLimit-Bucket", "abcd", "X-RateLimit-Scope", "User"), now)
	if u.Global || u.Scope != "user" || len(u.Limits) != 1 || u.Limits[0].Name != "abcd" {
		t.Errorf("user 429: %+v", u)
	}
	if s := Parse(hdr("X-RateLimit-Scope", "shared, shared"), now); s.Global || s.Scope != "shared" || s.Source != 0 {
		t.Errorf("shared 429: %+v", s)
	}
	// Global alone, Scope global alone, and values that don't count.
	for _, c := range []struct {
		h      http.Header
		global bool
		scope  string
	}{
		{hdr("X-RateLimit-Global", "True"), true, ""},
		{hdr("X-RateLimit-Scope", "global"), true, "global"},
		{hdr("X-RateLimit-Global", "false", "X-RateLimit-Scope", "user"), false, "user"},
		{hdr("X-RateLimit-Global", "1"), false, ""},
		{hdr("X-RateLimit-Scope", "a b"), false, ""},
		{hdr("X-RateLimit-Scope", "\u212Aey"), false, ""},
	} {
		if got := Parse(c.h, now); got.Global != c.global || got.Scope != c.scope {
			t.Errorf("%v: Global %v Scope %q, want %v %q", c.h, got.Global, got.Scope, c.global, c.scope)
		}
	}

	// GitHub's resource still wins, and an odd bucket value is not used.
	checkLimits(t, hdr("X-RateLimit-Remaining", "1", "X-RateLimit-Resource", "core", "X-RateLimit-Bucket", "abcd"), XRateLimit, []Limit{
		lim("core", Requests, XRateLimit, -1, 1, time.Time{}, 0),
	})
	checkLimits(t, hdr("X-RateLimit-Remaining", "1", "X-RateLimit-Bucket", "a b"), XRateLimit, []Limit{
		lim("default", Requests, XRateLimit, -1, 1, time.Time{}, 0),
	})
}

func TestReddit(t *testing.T) {
	// https://support.reddithelp.com/hc/en-us/articles/16160319875092-Reddit-Data-API-Wiki
	// No limit header: Max is used + remaining. Reset is seconds to the end
	// of the period.
	want := lim("default", Requests, XRateLimit, 100, 98, after(388*time.Second), 0)
	want.Used = 2
	checkLimits(t, hdr("X-Ratelimit-Used", "2", "X-Ratelimit-Remaining", "98.0", "X-Ratelimit-Reset", "388"), XRateLimit, []Limit{want})

	// A sent limit is never replaced.
	gh := lim("default", Requests, XRateLimit, 60, 10, time.Time{}, 0)
	gh.Used = 49
	checkLimits(t, hdr("X-RateLimit-Limit", "60", "X-RateLimit-Remaining", "10", "X-RateLimit-Used", "49"), XRateLimit, []Limit{gh})

	// Only one of the two: nothing to add up.
	one := lim("default", Requests, XRateLimit, -1, -1, time.Time{}, 0)
	one.Used = 3
	checkLimits(t, hdr("X-RateLimit-Used", "3"), XRateLimit, []Limit{one})

	// Overflow is left alone.
	big := lim("default", Requests, XRateLimit, -1, math.MaxInt64, time.Time{}, 0)
	big.Used = 1
	checkLimits(t, hdr("X-RateLimit-Used", "1", "X-RateLimit-Remaining", strconv.FormatInt(math.MaxInt64, 10)), XRateLimit, []Limit{big})
}

func TestZendesk(t *testing.T) {
	// https://developer.zendesk.com/documentation/api-basics/best-practices/best-practices-for-avoiding-rate-limiting
	h := hdr(
		"X-Rate-Limit", "700",
		"Ratelimit-Limit", "700",
		"X-Rate-Limit-Remaining", "699",
		"Ratelimit-Remaining", "699",
		"Ratelimit-Reset", "41",
		"Zendesk-Ratelimit-Tickets-Index", "total=100; remaining=99; resets=41",
	)
	checkLimits(t, h, IETFLegacy|XRateLimitDashed|Zendesk, []Limit{
		lim("default", Requests, IETFLegacy, 700, 699, after(41*time.Second), 0),
		lim("default", Requests, XRateLimitDashed, 700, 699, time.Time{}, 0),
		lim("tickets-index", Requests, Zendesk, 100, 99, after(41*time.Second), 0),
	})

	// Several endpoints, odd spacing and case, a joined value, and a bad one.
	h = hdr(
		"zendesk-ratelimit-tickets-update", " Total = 100 ;REMAINING=0;resets=7 ",
		"zendesk-ratelimit-tickets-index-deep-pagination", "total=30; remaining=29; resets=60, total=30; remaining=28; resets=60",
		"zendesk-ratelimit-search-index", "garbage",
		"zendesk-ratelimit-", "total=1",
	)
	info := checkLimits(t, h, Zendesk, []Limit{
		lim("tickets-index-deep-pagination", Requests, Zendesk, 30, 29, after(time.Minute), 0),
		lim("tickets-update", Requests, Zendesk, 100, 0, after(7*time.Second), 0),
	})
	if d, ok := info.WaitFor(); !ok || d != 7*time.Second {
		t.Errorf("WaitFor = %v, %v", d, ok)
	}

	// x-rate-limit-limit, when sent, wins over the bare header.
	checkLimits(t, hdr("X-Rate-Limit", "700", "X-Rate-Limit-Limit", "900"), XRateLimitDashed, []Limit{
		lim("default", Requests, XRateLimitDashed, 900, -1, time.Time{}, 0),
	})
}

func TestMapbox(t *testing.T) {
	// https://docs.mapbox.com/api/
	h := hdr(
		"X-Rate-Limit-Interval", "60",
		"X-Rate-Limit-Limit", "100000",
		"X-Rate-Limit-Reset", unixS(30*time.Second),
	)
	checkLimits(t, h, XRateLimitDashed, []Limit{
		lim("default", Requests, XRateLimitDashed, 100000, -1, after(30*time.Second), time.Minute),
	})
	// The interval alone is not a limit, and a bad one is ignored.
	if got := Parse(hdr("X-Rate-Limit-Interval", "60"), now); len(got.Limits) != 0 {
		t.Errorf("interval only: %+v", got.Limits)
	}
	checkLimits(t, hdr("X-Rate-Limit-Interval", "-5", "X-Rate-Limit-Limit", "10"), XRateLimitDashed, []Limit{
		lim("default", Requests, XRateLimitDashed, 10, -1, time.Time{}, 0),
	})
}

func TestV040Edges(t *testing.T) {
	name := func(h http.Header) string {
		ls := Parse(h, now).Limits
		if len(ls) == 0 {
			return ""
		}
		return ls[0].Name
	}
	if got := name(hdr("X-RateLimit-Remaining", "1", "X-RateLimit-Bucket", "abcd, abcd")); got != "abcd" {
		t.Errorf("joined bucket: %q", got)
	}
	if got := name(hdr("X-RateLimit-Remaining", "1", "X-RateLimit-Bucket", "abcd", "X-RateLimit-Bucket", "abcd")); got != "abcd" {
		t.Errorf("repeated bucket: %q", got)
	}
	if got := name(hdr("X-RateLimit-Remaining", "1", "X-RateLimit-Bucket", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")); got != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Errorf("64-char bucket: %q", got)
	}
	if got := name(hdr("X-RateLimit-Remaining", "1", "X-RateLimit-Bucket", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")); got != "default" {
		t.Errorf("65-char bucket: %q", got)
	}
	if got := Parse(hdr("X-RateLimit-Limit", "abc", "X-RateLimit-Used", "1", "X-RateLimit-Remaining", "9"), now).Limits; len(got) != 1 || got[0].Max != 10 {
		t.Errorf("unreadable limit: %+v", got)
	}
	if got := Parse(hdr("X-RateLimit-Used", "-1", "X-RateLimit-Remaining", "9"), now).Limits; len(got) != 1 || got[0].Max != -1 {
		t.Errorf("negative used: %+v", got)
	}
	if got := Parse(hdr("X-Rate-Limit", "700"), now).Limits; !reflect.DeepEqual(got, []Limit{lim("default", Requests, XRateLimitDashed, 700, -1, time.Time{}, 0)}) {
		t.Errorf("bare x-rate-limit: %+v", got)
	}
	if got := Parse(hdr("X-Rate-Limit-Interval", "9223372037", "X-Rate-Limit-Limit", "10"), now).Limits; len(got) != 1 || got[0].Window != 0 {
		t.Errorf("huge interval: %+v", got)
	}
	got := Parse(hdr("X-Rate-Limit-Interval", "60", "x-app-limit-24hour-limit", "10"), now).Limits
	if len(got) != 1 || got[0].Name != "app-24hour" || got[0].Window != 24*time.Hour {
		t.Errorf("interval must not touch 24h family: %+v", got)
	}
	z := Parse(hdr("zendesk-ratelimit-deleted-tickets-destroy_many", "remaining=-1; resets=soon; total=", "zendesk-ratelimit-tickets-update", "resets=7", "zendesk-ratelimit-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "total=1"), now).Limits
	if !reflect.DeepEqual(z, []Limit{lim("tickets-update", Requests, Zendesk, -1, -1, after(7*time.Second), 0)}) {
		t.Errorf("zendesk edges: %+v", z)
	}
}
