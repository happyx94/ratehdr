package ratehdr

import (
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Epoch thresholds for the reset heuristic. 1e9 seconds is 2001-09-09 and
// 1e12 milliseconds is the same instant, so any real delta is far below the
// first and any epoch-seconds value is far below the second.
//
// epochMillisMax (1e14 ms, about year 5138) is the upper bound. Larger values
// are most likely microseconds or nanoseconds and are rejected rather than
// guessed at.
const (
	epochSecondsMin = 1e9
	epochMillisMin  = 1e12
	epochMillisMax  = 1e14
)

// maxDuration is used when a server sends a wait too large for time.Duration.
const maxDuration = time.Duration(math.MaxInt64)

// Parse reads rate limit headers from h. now is the time the response was
// received; relative values (delta-seconds, durations) are resolved against
// it. Header names are matched case-insensitively, so h does not need to be
// canonicalized.
func Parse(h http.Header, now time.Time) Info {
	info := Info{At: now}

	// Lower-cased name -> first non-empty value, plus joined values for the
	// structured fields, which may span several lines. If h holds the same
	// name under several spellings (only possible when it was built by hand),
	// the canonical spelling wins, then the others in sorted order.
	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		ci := keys[i] == http.CanonicalHeaderKey(keys[i])
		cj := keys[j] == http.CanonicalHeaderKey(keys[j])
		if ci != cj {
			return ci
		}
		return keys[i] < keys[j]
	})
	vals := make(map[string]string, len(h))
	var rl, rlp []string
	for _, k := range keys {
		vs := h[k]
		lk := strings.ToLower(k)
		switch lk {
		case "ratelimit":
			rl = append(rl, vs...)
			continue
		case "ratelimit-policy":
			rlp = append(rlp, vs...)
			continue
		}
		if _, dup := vals[lk]; dup {
			continue
		}
	lines:
		for _, v := range vs {
			// A client or proxy may have joined repeated lines with ", ".
			pieces := []string{v}
			if strings.Contains(v, ",") {
				pieces = splitJoined(lk, v)
			}
			for _, p := range pieces {
				if p = strings.TrimSpace(p); p != "" {
					vals[lk] = p
					break lines
				}
			}
		}
	}

	parseRetryAfter(&info, vals, now)
	parseScope(&info, vals)

	var limits []Limit
	policy := strings.Join(rlp, ", ")
	limits = append(limits, parseIETF(rl, policy, now)...)
	limits = append(limits, parseIETFLegacy(vals, policy, now)...)
	limits = append(limits, parseSuffixed(vals, now)...)
	limits = append(limits, parseAnthropic(vals, now)...)
	limits = append(limits, parseXRateLimit(vals, now)...)
	limits = append(limits, parseNamed(vals, now)...)
	limits = append(limits, parseDashed(vals, now)...)
	limits = append(limits, parseHubSpot(vals)...)
	limits = append(limits, parseShopify(vals)...)
	limits = append(limits, parseZendesk(vals, now)...)
	for _, l := range limits {
		info.Source |= l.Scheme
	}
	sortLimits(limits)
	info.Limits = limits
	return info
}

// parseRetryAfter handles Retry-After (RFC 9110 section 10.2.3) and
// retry-after-ms. retry-after-ms is preferred when both are present because
// it is more precise; the OpenAI SDKs do the same.
//
// https://www.rfc-editor.org/rfc/rfc9110#section-10.2.3
// https://learn.microsoft.com/en-us/azure/ai-foundry/openai/how-to/quota
func parseRetryAfter(info *Info, vals map[string]string, now time.Time) {
	if v, ok := vals["retry-after-ms"]; ok {
		if f, ok := parsePlainFloat(v); ok {
			info.RetryAfter = clampDuration(f * float64(time.Millisecond))
			info.HasRetryAfter = true
			info.Source |= RetryAfter
			return
		}
	}
	v, ok := vals["retry-after"]
	if !ok {
		return
	}
	if d, ok := parseSeconds(v); ok {
		info.RetryAfter = d
		info.HasRetryAfter = true
		info.Source |= RetryAfter
		return
	}
	if t, ok := parseHTTPDate(v, now); ok {
		d := t.Sub(now)
		if d < 0 {
			d = 0
		}
		info.RetryAfter = d
		info.HasRetryAfter = true
		info.Source |= RetryAfter
	}
}

// parseScope reads Discord's X-RateLimit-Global and X-RateLimit-Scope, which
// are only sent on a 429. They add no limit and no Source bit.
//
// https://docs.discord.com/developers/topics/rate-limits
func parseScope(info *Info, vals map[string]string) {
	if s := vals["x-ratelimit-scope"]; isLimitName(s) {
		info.Scope = strings.ToLower(s)
	}
	info.Global = strings.EqualFold(vals["x-ratelimit-global"], "true") || info.Scope == "global"
}

// parseSeconds parses a non-negative decimal number of seconds. The spec only
// allows integers, but fractional values show up in the wild. Values too
// large for time.Duration are clamped to the maximum, so a caller still sees
// that the server asked for a (very) long wait.
func parseSeconds(v string) (time.Duration, bool) {
	f, ok := parsePlainFloat(v)
	if !ok {
		return 0, false
	}
	return clampDuration(f * float64(time.Second)), true
}

// parsePlainFloat parses digits with an optional dot. Values too large for
// float64 come back as +Inf rather than an error.
func parsePlainFloat(v string) (float64, bool) {
	if !isPlainNumber(v) {
		return 0, false
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil && !math.IsInf(f, 1) {
		return 0, false
	}
	return f, true
}

// clampDuration converts ns to a Duration, clamping to [0, maxDuration].
// float64(math.MaxInt64) rounds up to 2^63, so >= is the right test.
func clampDuration(ns float64) time.Duration {
	switch {
	case math.IsNaN(ns) || ns <= 0:
		return 0
	case ns >= float64(math.MaxInt64):
		return maxDuration
	}
	return time.Duration(ns)
}

func parseCount(v string) int64 {
	v = strings.TrimSpace(v)
	if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
		return n
	}
	// Some servers send "100.0".
	if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 && f < math.MaxInt64 && f == math.Trunc(f) {
		return int64(f)
	}
	return -1
}

// parseReset turns a reset value into an absolute time. It accepts:
//
//   - RFC 3339 timestamps (Anthropic),
//   - HTTP-dates,
//   - Go-style duration strings such as "1s", "6m0s", "20ms" (OpenAI, Groq),
//   - bare numbers, resolved by size: >= 1e12 is Unix milliseconds
//     (OpenRouter), >= 1e9 is Unix seconds (GitHub), anything smaller is
//     seconds from now (IETF, Azure OpenAI). Values above 1e14 (Unix ms
//     for about year 5138) are rejected; they are most likely microseconds
//     or nanoseconds.
func parseReset(v string, now time.Time) (time.Time, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}, false
	}
	if f, err := strconv.ParseFloat(v, 64); err == nil && isPlainNumber(v) {
		switch {
		case f < 0 || math.IsNaN(f) || math.IsInf(f, 0):
			return time.Time{}, false
		case f >= epochMillisMin:
			if f > epochMillisMax {
				return time.Time{}, false
			}
			return time.UnixMilli(int64(f)), true
		case f >= epochSecondsMin:
			sec, frac := math.Modf(f)
			return time.Unix(int64(sec), int64(frac*1e9)), true
		default:
			return now.Add(time.Duration(f * float64(time.Second))), true
		}
	}
	if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
		return t, true
	}
	if t, ok := parseHTTPDate(v, now); ok {
		return t, true
	}
	if d, err := time.ParseDuration(v); err == nil && d >= 0 {
		return now.Add(d), true
	}
	return time.Time{}, false
}

func isPlainNumber(v string) bool {
	if v == "" {
		return false
	}
	dot := false
	for _, c := range v {
		switch {
		case c >= '0' && c <= '9':
		case c == '.' && !dot:
			dot = true
		default:
			return false
		}
	}
	return true
}

func newLimit(name string, kind Kind, s Scheme) Limit {
	return Limit{Name: name, Kind: kind, Scheme: s, Max: -1, Remaining: -1, Used: -1}
}

// kindOf maps a bucket name to a Kind.
func kindOf(name string) Kind {
	n := strings.ToLower(strings.ReplaceAll(name, "_", "-"))
	n = trimWindowSuffix(n)
	switch {
	case strings.HasSuffix(n, "input-tokens"):
		return InputTokens
	case strings.HasSuffix(n, "output-tokens"):
		return OutputTokens
	case strings.Contains(n, "tokens"):
		return Tokens
	case n == "concurrent-requests":
		return ConcurrentRequests
	case n == "requests" || n == "req" || strings.HasSuffix(n, "-requests") || strings.HasSuffix(n, "-req"):
		return Requests
	}
	return Kind(strings.ReplaceAll(n, "-", "_"))
}

var windowSuffixes = []struct {
	suffix string
	d      time.Duration
}{
	{"-second", time.Second},
	{"-minute", time.Minute},
	{"-hour", time.Hour},
	{"-day", 24 * time.Hour},
}

func trimWindowSuffix(n string) string {
	for _, w := range windowSuffixes {
		if strings.HasSuffix(n, w.suffix) {
			return strings.TrimSuffix(n, w.suffix)
		}
	}
	return n
}

// windowOf infers the window from names such as "tokens-minute" (Mistral).
func windowOf(name string) time.Duration {
	for _, w := range windowSuffixes {
		if strings.HasSuffix(name, w.suffix) {
			return w.d
		}
	}
	return 0
}

// triple collects limit/remaining/reset values for one named bucket.
type triple struct {
	limit, remaining, reset string
}

func (t *triple) set(field, v string) {
	switch field {
	case "limit":
		t.limit = v
	case "remaining":
		t.remaining = v
	case "reset":
		t.reset = v
	}
}

func buildLimits(groups map[string]*triple, s Scheme, now time.Time) []Limit {
	var out []Limit
	for name, g := range groups {
		l := newLimit(name, kindOf(name), s)
		l.Window = windowOf(name)
		if g.limit != "" {
			l.Max = parseCount(g.limit)
		}
		if g.remaining != "" {
			l.Remaining = parseCount(g.remaining)
		}
		if g.reset != "" {
			if t, ok := parseReset(g.reset, now); ok {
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

// parseSuffixed handles x-ratelimit-{limit,remaining,reset}-{name}.
//
// OpenAI:  https://developers.openai.com/api/docs/guides/rate-limits
// Azure:   https://learn.microsoft.com/en-us/azure/ai-foundry/openai/how-to/quota
// Groq:    https://console.groq.com/docs/rate-limits
// Mistral: https://docs.mistral.ai/resources/known-limitations
func parseSuffixed(vals map[string]string, now time.Time) []Limit {
	groups := map[string]*triple{}
	for k, v := range vals {
		rest, ok := strings.CutPrefix(k, "x-ratelimit-")
		if !ok {
			continue
		}
		field, name, ok := strings.Cut(rest, "-")
		if !ok || name == "" {
			continue
		}
		if field != "limit" && field != "remaining" && field != "reset" {
			continue
		}
		if field == "reset" && name == "after" {
			continue // x-ratelimit-reset-after, handled by parseXRateLimit
		}
		g := groups[name]
		if g == nil {
			g = &triple{}
			groups[name] = g
		}
		g.set(field, v)
	}
	return buildLimits(groups, OpenAI, now)
}

// parseAnthropic handles anthropic-ratelimit-{name}-{limit,remaining,reset}
// and the anthropic-priority-* / anthropic-fast-* families. Reset values are
// RFC 3339. The anthropic-ratelimit-unified-* headers are skipped: they are
// not part of the documented API.
//
// https://platform.claude.com/docs/en/api/rate-limits
func parseAnthropic(vals map[string]string, now time.Time) []Limit {
	groups := map[string]*triple{}
	for k, v := range vals {
		rest, ok := strings.CutPrefix(k, "anthropic-")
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
		name = strings.TrimPrefix(name, "ratelimit-")
		if name == "" || name == "ratelimit" || strings.HasPrefix(name, "unified") {
			continue
		}
		g := groups[name]
		if g == nil {
			g = &triple{}
			groups[name] = g
		}
		g.set(field, v)
	}
	return buildLimits(groups, Anthropic, now)
}

// parseXRateLimit handles the unsuffixed x-ratelimit-* family.
//
// GitHub:     https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api
// OpenRouter: https://openrouter.ai/docs/api-reference/limits
//
// Discord:    https://docs.discord.com/developers/topics/rate-limits
// Reddit:     https://support.reddithelp.com/hc/en-us/articles/16160319875092-Reddit-Data-API-Wiki
//
// GitHub sends reset as Unix seconds, OpenRouter as Unix milliseconds; the
// size heuristic in parseReset tells them apart. x-ratelimit-reset-after, if
// sent, is seconds from now and takes precedence over x-ratelimit-reset.
//
// The name is x-ratelimit-resource (GitHub), else x-ratelimit-bucket
// (Discord's id for routes that count against the same limit,
// minus the channel, guild or webhook id), else "default". When no
// limit is sent but used and remaining are (Reddit), Max is their sum.
func parseXRateLimit(vals map[string]string, now time.Time) []Limit {
	lim, hasLim := vals["x-ratelimit-limit"]
	rem, hasRem := vals["x-ratelimit-remaining"]
	rst, hasRst := vals["x-ratelimit-reset"]
	after, hasAfter := vals["x-ratelimit-reset-after"]
	used, hasUsed := vals["x-ratelimit-used"]
	if !hasLim && !hasRem && !hasRst && !hasAfter && !hasUsed {
		return nil
	}
	name := "default"
	if r := vals["x-ratelimit-resource"]; r != "" {
		name = r
	} else if b := vals["x-ratelimit-bucket"]; isLimitName(b) {
		name = b
	}
	l := newLimit(name, Requests, XRateLimit)
	if hasLim {
		l.Max = parseCount(lim)
	}
	if hasRem {
		l.Remaining = parseCount(rem)
	}
	if hasUsed {
		l.Used = parseCount(used)
	}
	if l.Max < 0 && l.Used >= 0 && l.Remaining >= 0 && l.Remaining <= math.MaxInt64-l.Used {
		l.Max = l.Used + l.Remaining
	}
	if hasAfter {
		if d, ok := parseSeconds(after); ok {
			l.Reset = now.Add(d)
		}
	}
	if l.Reset.IsZero() && hasRst {
		if t, ok := parseReset(rst, now); ok {
			l.Reset = t
		}
	}
	if l.Max < 0 && l.Remaining < 0 && l.Used < 0 && l.Reset.IsZero() {
		return nil
	}
	return []Limit{l}
}

// parseIETFLegacy handles RateLimit-Limit, RateLimit-Remaining and
// RateLimit-Reset from drafts 00 to 06. Reset is delta-seconds by spec, but
// the size heuristic is applied because some servers send a timestamp.
// RateLimit-Limit may carry quota policies ("100, 100;w=60"); the first
// value is the limit and a matching w parameter gives the window. If that
// window is absent, a matching quota in RateLimit-Policy can supply it.
//
// GitLab adds RateLimit-Name (the throttle), RateLimit-Observed (requests
// counted in the window) and, on a 429, RateLimit-ResetTime (an HTTP-date).
// It also rounds RateLimit-Limit to a per-minute figure while Remaining is
// counted against the real limit, so with a one-hour window the trio can say
// 120 max and 7150 remaining. When Observed is sent and something remains,
// Max is taken from Remaining + Observed, which is the real limit.
//
// https://datatracker.ietf.org/doc/html/draft-ietf-httpapi-ratelimit-headers-06
// https://docs.gitlab.com/administration/settings/user_and_ip_rate_limits/
func parseIETFLegacy(vals map[string]string, policy string, now time.Time) []Limit {
	lim, hasLim := vals["ratelimit-limit"]
	rem, hasRem := vals["ratelimit-remaining"]
	rst, hasRst := vals["ratelimit-reset"]
	if !hasLim && !hasRem && !hasRst {
		return nil
	}
	name := "default"
	if n := vals["ratelimit-name"]; isLimitName(n) {
		name = n
	}
	l := newLimit(name, Requests, IETFLegacy)
	if hasLim {
		l.Max, l.Window = parseLegacyLimit(lim)
		if l.Max >= 0 && l.Window == 0 && policy != "" {
			l.Window = legacyPolicyWindow(policy, l.Max)
		}
	}
	if hasRem {
		l.Remaining = parseCount(firstToken(rem))
	}
	if obs, ok := vals["ratelimit-observed"]; ok {
		l.Used = parseCount(firstToken(obs))
	}
	if l.Remaining > 0 && l.Used >= 0 && l.Remaining <= math.MaxInt64-l.Used {
		if total := l.Remaining + l.Used; total != l.Max {
			l.Max = total
			l.Window = 0 // the w parameter, if any, described the rounded figure
		}
	}
	if hasRst {
		if t, ok := parseReset(firstToken(rst), now); ok {
			l.Reset = t
		}
	}
	// RateLimit-ResetTime is only a fallback: GitLab always sends
	// RateLimit-Reset next to it.
	if l.Reset.IsZero() {
		if v, ok := vals["ratelimit-resettime"]; ok {
			if t, ok := parseHTTPDate(v, now); ok {
				l.Reset = t
			}
		}
	}
	if l.Max < 0 && l.Remaining < 0 && l.Used < 0 && l.Reset.IsZero() {
		return nil
	}
	return []Limit{l}
}

// isLimitName accepts a short header token (letters, digits, "_", "-",
// ".") as a limit name, so odd values never end up in logs or metrics labels.
func isLimitName(v string) bool {
	if v == "" || len(v) > 64 {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

func firstToken(v string) string {
	if i := strings.IndexAny(v, ",;"); i >= 0 {
		v = v[:i]
	}
	return strings.TrimSpace(v)
}

// splitPrefixes are the lower-cased header names whose values are split back
// at the commas by splitJoined.
var splitPrefixes = []string{
	"retry-after", "x-ratelimit-", "ratelimit-", "anthropic-", "x-rate-limit", "x-app-limit-", "x-user-limit-",
	"x-hubspot-ratelimit-", "x-shopify-shop-api-call-limit", "zendesk-ratelimit-",
}

// splitJoined splits a value that was joined from repeated header lines with
// ", ", in order. A piece that is only a day name is kept together with the
// next one, so "Wed, 21 Oct 2015 07:28:00 GMT" (and the RFC 850 form) stays
// whole. name must be lower case. Only rate limit headers are split, and not
// the lists (ratelimit, ratelimit-policy, ratelimit-limit).
func splitJoined(name, value string) []string {
	if !strings.Contains(value, ",") || name == "ratelimit-limit" || name == "ratelimit-policy" || !hasSplitPrefix(name) {
		return []string{value}
	}
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	for i := 0; i < len(parts); i++ {
		if isDayName(strings.TrimSpace(parts[i])) && i+1 < len(parts) {
			out = append(out, parts[i]+","+parts[i+1])
			i++
			continue
		}
		out = append(out, parts[i])
	}
	return out
}

func hasSplitPrefix(name string) bool {
	for _, p := range splitPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

var dayNames = []string{
	"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun",
	"Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday",
}

// isDayName ignores case, like the HTTP-date parser.
func isDayName(s string) bool {
	for _, d := range dayNames {
		if strings.EqualFold(s, d) {
			return true
		}
	}
	return false
}

func parseLegacyLimit(v string) (int64, time.Duration) {
	n := parseCount(firstToken(v))
	if n < 0 {
		return -1, 0
	}
	for _, item := range strings.Split(v, ",") {
		parts := strings.Split(item, ";")
		if parseCount(parts[0]) != n {
			continue
		}
		for _, p := range parts[1:] {
			k, val, ok := strings.Cut(strings.TrimSpace(p), "=")
			if ok && strings.TrimSpace(k) == "w" {
				if s := parseCount(val); s > 0 && s < math.MaxInt64/int64(time.Second) {
					return n, time.Duration(s) * time.Second
				}
			}
		}
	}
	return n, 0
}

// legacyPolicyWindow reads a draft 06 list of integer quotas and returns the
// window of the quota equal to limit. Quotas with the same limit but different
// windows leave the window unknown.
func legacyPolicyWindow(policy string, quota int64) time.Duration {
	items, err := parseSFList(policy, true)
	if err != nil {
		return 0
	}
	var win time.Duration
	for _, it := range items {
		if it.quota != quota {
			continue
		}
		w, ok := it.intParam("w")
		if !ok || w <= 0 || w >= math.MaxInt64/int64(time.Second) {
			continue
		}
		d := time.Duration(w) * time.Second
		if win != 0 && win != d {
			return 0
		}
		win = d
	}
	return win
}

// parseIETF handles the structured RateLimit and RateLimit-Policy fields.
//
// Draft 12 uses a (available) and w (effective window) on RateLimit. Drafts 08
// to 11 used r and t for the same things, and Cloudflare's API still sends
// those, so both are read. Policies and limits are joined by case-insensitive
// identifier. Per the draft, a field that fails structured field parsing is
// ignored as a whole.
//
// https://datatracker.ietf.org/doc/draft-ietf-httpapi-ratelimit-headers/
// https://www.ietf.org/archive/id/draft-ietf-httpapi-ratelimit-headers-12.html
// https://developers.cloudflare.com/fundamentals/api/reference/limits/
func parseIETF(rl []string, policy string, now time.Time) []Limit {
	if len(rl) == 0 && policy == "" {
		return nil
	}
	byName := map[string]*Limit{}
	var order []string
	get := func(id string) *Limit {
		key := strings.ToLower(id)
		if l, ok := byName[key]; ok {
			return l
		}
		l := newLimit(id, Requests, IETF)
		byName[key] = &l
		order = append(order, key)
		return &l
	}

	if items, err := parseSFList(policy, false); err == nil {
		for _, it := range items {
			q, ok := it.intParam("q")
			if !ok || it.value == "" {
				continue // q is required
			}
			l := get(it.value)
			l.Max = q
			// qu is a String in draft 12, but a Token is accepted too on
			// purpose: some servers send qu=requests unquoted.
			if qu, ok := it.strParam("qu"); ok && qu != "" {
				l.Kind = kindOf(qu)
			}
			if w, ok := it.intParam("w"); ok && w > 0 && w < math.MaxInt64/int64(time.Second) {
				l.Window = time.Duration(w) * time.Second
			}
		}
	}
	if items, err := parseSFList(strings.Join(rl, ", "), false); err == nil {
		for _, it := range items {
			a, ok := it.intParam("a")
			if !ok {
				a, ok = it.intParam("r")
			}
			if !ok || it.value == "" {
				continue
			}
			l := get(it.value)
			l.Remaining = a
			w, ok := it.intParam("w")
			if !ok {
				w, ok = it.intParam("t")
			}
			if ok && w >= 0 && w < math.MaxInt64/int64(time.Second) {
				l.Reset = now.Add(time.Duration(w) * time.Second)
			}
		}
	}
	out := make([]Limit, 0, len(order))
	for _, k := range order {
		out = append(out, *byName[k])
	}
	return out
}

// parseHTTPDate parses the three HTTP-date forms of RFC 9110 section 5.6.7,
// like http.ParseTime, except for the two-digit year of the RFC 850 form.
// http.ParseTime reads 69-99 as 19xx and 00-68 as 20xx. RFC 9110 says to
// use the nearest matching year that is not more than 50 years after now,
// so on 2026-12-22, 22-Dec-76 is 2076 but 01-Jan-77 is 1977.
//
// https://www.rfc-editor.org/rfc/rfc9110#section-5.6.7
func parseHTTPDate(v string, now time.Time) (time.Time, bool) {
	if t, err := time.Parse(http.TimeFormat, v); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC850, v); err == nil {
		return rfc850Year(t, now)
	}
	if t, err := time.Parse(time.ANSIC, v); err == nil {
		return t, true
	}
	return time.Time{}, false
}

// rfc850Year moves t, parsed with Go's fixed pivot, to the one year with
// the same last two digits in (now-50y, now+50y]. It reports false when that
// year has no such date (29 Feb) or when now is too far out to do the math.
func rfc850Year(t, now time.Time) (time.Time, bool) {
	// Work in UTC: time.Parse may put t in time.Local, where rebuilding the
	// wall clock in another year can shift it by a DST hour. The result is
	// handed back in t's original location.
	loc := t.Location()
	t, now = t.UTC(), now.UTC()
	ny := now.Year()
	if ny < -maxYear+100 || ny > maxYear-100 {
		return time.Time{}, false
	}
	low, high := addYears(now, -50), addYears(now, 50)
	yy := t.Year() % 100 // t.Year() is 1969-2068
	base := ny - ((ny%100)+100)%100 + yy
	for _, y := range [...]int{base, base - 100, base + 100} {
		c := time.Date(y, t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
		if c.Day() != t.Day() {
			continue // 29 Feb in a non-leap year
		}
		if c.After(low) && !c.After(high) {
			return c.In(loc), true
		}
	}
	return time.Time{}, false
}

// maxYear keeps rfc850Year well inside the range time.Time can represent.
// It is conservative: a now within 100 years of it already skips the date.
const maxYear = 1_000_000_000

// addYears adds n years to t, moving 29 Feb to 28 Feb in a non-leap year
// (AddDate would move it to 1 Mar).
func addYears(t time.Time, n int) time.Time {
	y, m, d := t.Date()
	y += n
	if m == time.February && d == 29 && !isLeap(y) {
		d = 28
	}
	return time.Date(y, m, d, t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), t.Location())
}

func isLeap(y int) bool {
	return y%4 == 0 && (y%100 != 0 || y%400 == 0)
}
