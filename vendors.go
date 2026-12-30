package ratehdr

import (
	"math"
	"strings"
	"time"
)

// parseNamed handles x-ratelimit-{name}-{limit,remaining,reset}, where the
// bucket name comes before the field. Linear sends requests, complexity and
// endpoint-requests buckets this way, with resets in Unix milliseconds. The
// endpoint-requests bucket takes its name from X-RateLimit-Endpoint-Name when
// that is a valid name and does not clash with another bucket.
//
// Keys whose first part is limit, remaining, reset or used belong to the
// OpenAI form (x-ratelimit-limit-requests) or the unsuffixed family, so they
// are left to those parsers. That also keeps Mistral's
// x-ratelimit-limit-ocr-pages-minute out of here. Other APIs that put the
// bucket name first are read the same way; resets go through the usual size
// heuristic in parseReset.
//
// https://linear.app/developers/rate-limiting
func parseNamed(vals map[string]string, now time.Time) []Limit {
	groups := map[string]*triple{}
	for k, v := range vals {
		rest, ok := strings.CutPrefix(k, "x-ratelimit-")
		if !ok {
			continue
		}
		i := strings.LastIndexByte(rest, '-')
		if i <= 0 {
			continue
		}
		name, field := rest[:i], rest[i+1:]
		if field != "limit" && field != "remaining" && field != "reset" {
			continue
		}
		switch first, _, _ := strings.Cut(name, "-"); first {
		case "limit", "remaining", "reset", "used":
			continue
		}
		if name == "over" {
			continue // x-ratelimit-over-limit: yes (Fireworks), a flag, not a bucket
		}
		g := groups[name]
		if g == nil {
			g = &triple{}
			groups[name] = g
		}
		g.set(field, v)
	}
	limits := buildLimits(groups, XRateLimitNamed, now)
	// Kind and Window come from the bucket, so rename only after buildLimits.
	// A name that matches another bucket would make Name ambiguous; keep the
	// default then. Groups are keyed by name, so there is one match at most.
	if name := vals["x-ratelimit-endpoint-name"]; isLimitName(name) && groups[strings.ToLower(name)] == nil {
		for i := range limits {
			if limits[i].Name == "endpoint-requests" {
				limits[i].Name = name
				break
			}
		}
	}
	return limits
}

// parseDashed handles x-rate-limit-{limit,remaining,reset} and the X API's
// 24-hour families x-app-limit-24hour-* and x-user-limit-24hour-*. X sends
// resets as Unix seconds; the size heuristic in parseReset is applied as for
// the other families.
//
// Two neighbors share the default family. Zendesk sends the account limit
// as a bare x-rate-limit next to x-rate-limit-remaining; it is used as Max
// when x-rate-limit-limit is absent. Mapbox adds x-rate-limit-interval, the
// window in seconds.
//
// https://docs.x.com/x-api/fundamentals/rate-limits
// https://developer.zendesk.com/documentation/api-basics/best-practices/best-practices-for-avoiding-rate-limiting
// https://docs.mapbox.com/api/
func parseDashed(vals map[string]string, now time.Time) []Limit {
	families := []struct {
		prefix, name string
		window       time.Duration
	}{
		{"x-rate-limit-", "default", 0},
		{"x-app-limit-24hour-", "app-24hour", 24 * time.Hour},
		{"x-user-limit-24hour-", "user-24hour", 24 * time.Hour},
	}
	var out []Limit
	for _, f := range families {
		lim, hasLim := vals[f.prefix+"limit"]
		if !hasLim && f.name == "default" {
			lim, hasLim = vals["x-rate-limit"]
		}
		rem, hasRem := vals[f.prefix+"remaining"]
		rst, hasRst := vals[f.prefix+"reset"]
		if !hasLim && !hasRem && !hasRst {
			continue
		}
		l := newLimit(f.name, Requests, XRateLimitDashed)
		l.Window = f.window
		if f.name == "default" {
			if s := parseCount(vals["x-rate-limit-interval"]); s > 0 && s < math.MaxInt64/int64(time.Second) {
				l.Window = time.Duration(s) * time.Second
			}
		}
		if hasLim {
			l.Max = parseCount(lim)
		}
		if hasRem {
			l.Remaining = parseCount(rem)
		}
		if hasRst {
			if t, ok := parseReset(rst, now); ok {
				l.Reset = t
			}
		}
		if l.Max < 0 && l.Remaining < 0 && l.Reset.IsZero() {
			continue
		}
		out = append(out, l)
	}
	return out
}

// parseHubSpot handles HubSpot's headers. The rolling window
// (x-hubspot-ratelimit-max, -remaining, -interval-milliseconds) becomes the
// "interval" limit; x-hubspot-ratelimit-daily and -daily-remaining become
// "daily". HubSpot sends no reset time for either, so Reset stays zero and
// WaitFor ignores them. The deprecated -secondly pair is skipped.
//
// https://developers.hubspot.com/docs/developer-tooling/platform/usage-guidelines
func parseHubSpot(vals map[string]string) []Limit {
	const p = "x-hubspot-ratelimit-"
	var out []Limit
	maxV, hasMax := vals[p+"max"]
	rem, hasRem := vals[p+"remaining"]
	if hasMax || hasRem {
		l := newLimit("interval", Requests, HubSpot)
		if hasMax {
			l.Max = parseCount(maxV)
		}
		if hasRem {
			l.Remaining = parseCount(rem)
		}
		if ms := parseCount(vals[p+"interval-milliseconds"]); ms > 0 && ms < int64(maxDuration/time.Millisecond) {
			l.Window = time.Duration(ms) * time.Millisecond
		}
		if l.Max >= 0 || l.Remaining >= 0 {
			out = append(out, l)
		}
	}
	day, hasDay := vals[p+"daily"]
	dayRem, hasDayRem := vals[p+"daily-remaining"]
	if hasDay || hasDayRem {
		l := newLimit("daily", Requests, HubSpot)
		l.Window = 24 * time.Hour
		if hasDay {
			l.Max = parseCount(day)
		}
		if hasDayRem {
			l.Remaining = parseCount(dayRem)
		}
		if l.Max >= 0 || l.Remaining >= 0 {
			out = append(out, l)
		}
	}
	return out
}

// parseShopify handles x-shopify-shop-api-call-limit from Shopify's REST
// Admin API. The value is "used/size" for a leaky bucket, such as "32/40".
// Used and Max come straight from it and Remaining is the difference. Shopify
// sends no reset time; the bucket drains at a rate that depends on the plan.
//
// https://shopify.dev/docs/api/admin-rest/usage/rate-limits
func parseShopify(vals map[string]string) []Limit {
	v, ok := vals["x-shopify-shop-api-call-limit"]
	if !ok {
		return nil
	}
	usedS, maxS, ok := strings.Cut(v, "/")
	if !ok {
		return nil
	}
	used, size := parseCount(usedS), parseCount(maxS)
	if used < 0 || size <= 0 {
		return nil
	}
	l := newLimit("default", Requests, Shopify)
	l.Used, l.Max = used, size
	l.Remaining = size - used
	if l.Remaining < 0 {
		l.Remaining = 0
	}
	return []Limit{l}
}

// parseZendesk handles Zendesk's per-endpoint headers,
// zendesk-ratelimit-{name}: total=100; remaining=99; resets=41. total is the
// allocation, remaining what is left and resets the seconds until it
// refills. The name is the endpoint ("tickets-index", "tickets-update",
// "search-index"). Zendesk's account-wide limit arrives in
// x-rate-limit and the RateLimit-* trio, read by the other parsers.
//
// https://developer.zendesk.com/documentation/api-basics/best-practices/best-practices-for-avoiding-rate-limiting
// https://developer.zendesk.com/api-reference/ticketing/tickets/tickets/
func parseZendesk(vals map[string]string, now time.Time) []Limit {
	const p = "zendesk-ratelimit-"
	var out []Limit
	for k, v := range vals {
		name, ok := strings.CutPrefix(k, p)
		if !ok || !isLimitName(name) {
			continue
		}
		l := newLimit(name, Requests, Zendesk)
		for _, part := range strings.Split(v, ";") {
			key, val, ok := strings.Cut(part, "=")
			if !ok {
				continue
			}
			val = strings.TrimSpace(val)
			switch strings.ToLower(strings.TrimSpace(key)) {
			case "total":
				l.Max = parseCount(val)
			case "remaining":
				l.Remaining = parseCount(val)
			case "resets":
				if d, ok := parseSeconds(val); ok {
					l.Reset = now.Add(d)
				}
			}
		}
		if l.Max < 0 && l.Remaining < 0 && l.Reset.IsZero() {
			continue
		}
		out = append(out, l)
	}
	return out
}
