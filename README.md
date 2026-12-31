# ratehdr

[![Go Reference](https://pkg.go.dev/badge/github.com/happyx94/ratehdr.svg)](https://pkg.go.dev/github.com/happyx94/ratehdr)
[![CI](https://github.com/happyx94/ratehdr/actions/workflows/ci.yml/badge.svg)](https://github.com/happyx94/ratehdr/actions/workflows/ci.yml)

Parse rate limit headers (Retry-After, IETF RateLimit, OpenAI, Anthropic, GitHub, GitLab, X, Linear,
HubSpot, Shopify, Discord, Reddit, Zendesk, Mapbox) and retry politely in Go.

Every API spells its limits differently: OpenAI sends `6m0s`, Anthropic sends an RFC 3339 time,
GitHub sends Unix seconds, OpenRouter sends Unix milliseconds, Cloudflare sends an IETF structured field.
This package reads all of them into one struct, and ships an `http.RoundTripper` that waits the right
amount of time on 429 and 503. No dependencies outside the standard library.

```
go get github.com/happyx94/ratehdr
```

Requires Go 1.22 or later.

## Parse

```go
resp, err := http.DefaultClient.Do(req)
if err != nil {
	return err
}
defer resp.Body.Close()

info := ratehdr.Parse(resp.Header, time.Now())
for _, l := range info.Limits {
	fmt.Printf("%s %s: %d of %d left, resets %v\n", l.Scheme, l.Name, l.Remaining, l.Max, l.Reset)
}
if tok, ok := info.Find(ratehdr.Tokens); ok && tok.Remaining >= 0 && tok.Remaining < 1000 {
	// slow down before the server makes you
}
if wait, ok := info.WaitFor(); ok {
	fmt.Println("safe to retry in", wait)
}
```

`Limit` has `Name`, `Kind` (`requests`, `tokens`, `input_tokens`, `output_tokens`,
`concurrent_requests`, or the raw unit), `Scheme`, `Max`, `Remaining`, `Used`, `Reset` (absolute time) and
`Window`. Numbers the server did not send are -1.

`WaitFor` uses `Retry-After` when present, otherwise the latest reset among limits with nothing
remaining. It returns false when the headers do not say, so you can fall back to your own backoff.
`WaitForRetry` is for a response that was already a 429 or 503: if `WaitFor` has no answer it uses
the earliest future reset of any limit, since OpenAI often rejects without showing an empty bucket.

## Retry

```go
client := &http.Client{
	Transport: &ratehdr.Transport{
		MaxRetries: 3,                // default 2; negative disables
		MaxWait:    30 * time.Second, // longer server waits are returned to you, not slept
		OnWait: func(req *http.Request, resp *http.Response, retry int, wait time.Duration) {
			log.Printf("%s %d: retry %d in %v", req.URL.Host, resp.StatusCode, retry, wait)
		},
	},
}
```

- Retries 429 and 503 by default. Set `RetryOn` to change that (for example GitHub's 403 with
  `x-ratelimit-remaining: 0`).
- Waits what the headers say (`WaitForRetry`), plus up to 10% jitter (at most 1s). If
  `Retry-After` or an empty bucket asks for more than `MaxWait`, the response is returned. A wait
  guessed from the earliest reset is capped at `MaxWait` instead.
- With no usable header, or a wait of zero, it backs off exponentially from 500ms, capped at 30s and
  at `MaxWait`, with jitter.
- Retries any request whose body can be replayed, POST included: no body, or `GetBody` set.
  `http.NewRequest` sets `GetBody` for `*bytes.Reader`, `*bytes.Buffer` and `*strings.Reader`. If a
  duplicate POST would be a problem, send an idempotency key, narrow `RetryOn`, or set
  `MaxRetries: -1`.
- Stops waiting when the request context is canceled, and does not start a wait that would run past
  the context deadline (you get the 429 back instead).
- Network errors are passed through untouched.

## Supported headers

| Scheme | Headers | Reset format | Docs |
| --- | --- | --- | --- |
| `RetryAfter` | `Retry-After`, `retry-after-ms` | seconds, HTTP-date, ms | [RFC 9110](https://www.rfc-editor.org/rfc/rfc9110#section-10.2.3), [Azure OpenAI](https://learn.microsoft.com/en-us/azure/ai-foundry/openai/how-to/quota) |
| `IETF` | `RateLimit`, `RateLimit-Policy` | seconds | [draft 12](https://www.ietf.org/archive/id/draft-ietf-httpapi-ratelimit-headers-12.html), [Cloudflare](https://developers.cloudflare.com/fundamentals/api/reference/limits/) |
| `IETFLegacy` | `RateLimit-Limit`, `-Remaining`, `-Reset`, plus GitLab's `-Name`, `-Observed`, `-ResetTime` | seconds, Unix s (GitLab) | [draft 06](https://datatracker.ietf.org/doc/html/draft-ietf-httpapi-ratelimit-headers-06), [GitLab](https://docs.gitlab.com/administration/settings/user_and_ip_rate_limits/) |
| `OpenAI` | `x-ratelimit-{limit,remaining,reset}-{name}` | `1s`, `6m0s`, `20ms`, or seconds | [OpenAI](https://developers.openai.com/api/docs/guides/rate-limits), [Azure OpenAI](https://learn.microsoft.com/en-us/azure/ai-foundry/openai/how-to/quota), [Groq](https://console.groq.com/docs/rate-limits), [Mistral](https://docs.mistral.ai/resources/known-limitations) |
| `Anthropic` | `anthropic-ratelimit-{name}-{limit,remaining,reset}`, `anthropic-priority-*`, `anthropic-fast-*` | RFC 3339 | [Anthropic](https://platform.claude.com/docs/en/api/rate-limits) |
| `XRateLimit` | `x-ratelimit-{limit,remaining,used,reset,resource}`, plus Discord's `-reset-after` and `-bucket` (and `-global` and `-scope` on a 429, read into `Global` and `Scope`) | Unix s or ms, seconds (`-reset-after`) | [GitHub](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api), [OpenRouter](https://openrouter.ai/docs/api-reference/limits), [Discord](https://docs.discord.com/developers/topics/rate-limits), [Reddit](https://support.reddithelp.com/hc/en-us/articles/16160319875092-Reddit-Data-API-Wiki) |
| `XRateLimitNamed` | `x-ratelimit-{name}-{limit,remaining,reset}`, plus Linear's `X-RateLimit-Endpoint-Name` | Unix ms (Linear), or by size | [Linear](https://linear.app/developers/rate-limiting#query--and-mutation--specific-request-limits) |
| `XRateLimitDashed` | `x-rate-limit-{limit,remaining,reset}`, `x-app-limit-24hour-*`, `x-user-limit-24hour-*`, plus Mapbox's `-interval` and Zendesk's bare `x-rate-limit` | Unix s | [X](https://docs.x.com/x-api/fundamentals/rate-limits), [Mapbox](https://docs.mapbox.com/api/), [Zendesk](https://developer.zendesk.com/documentation/api-basics/best-practices/best-practices-for-avoiding-rate-limiting) |
| `HubSpot` | `X-HubSpot-RateLimit-{Max,Remaining,Interval-Milliseconds}`, `-Daily`, `-Daily-Remaining` | none | [HubSpot](https://developers.hubspot.com/docs/developer-tooling/platform/usage-guidelines) |
| `Shopify` | `X-Shopify-Shop-Api-Call-Limit` (`32/40`) | none | [Shopify](https://shopify.dev/docs/api/admin-rest/usage/rate-limits) |
| `Zendesk` | `Zendesk-RateLimit-{endpoint}` (`total=100; remaining=99; resets=41`) | seconds | [Zendesk](https://developer.zendesk.com/api-reference/ticketing/tickets/tickets/) |

`Info.Source` is a bit set, since one response often carries several schemes (`Retry-After` plus
`x-ratelimit-*`).

### Notes

- **Reset values without a unit.** A bare number is read by size: 1e12 and up is Unix milliseconds,
  1e9 and up is Unix seconds, anything smaller is seconds from now. 1e9 seconds is September 2001 and
  1e9 seconds from now is the year 2058, so real values do not overlap. Values above 1e14 (Unix ms
  for the year 5138) are dropped, since they are likely microseconds or nanoseconds. Duration
  strings, RFC 3339 and HTTP-dates are accepted in any reset header.
- **Two-digit years.** The old RFC 850 date form (`Sunday, 06-Nov-94 08:49:37 GMT`) reads its year
  the way RFC 9110 asks: the nearest matching year no more than 50 years after `now`. So in 2026,
  `70` is 2070, not 1970 as `http.ParseTime` would say.
- **Huge waits.** A `Retry-After` too large for `time.Duration` is clamped to the maximum, so
  `Transport` returns the response instead of retrying.
- **IETF draft versions.** Draft 12 renamed the `RateLimit` parameters `r`/`t` to `a`/`w`. Both are
  read, because Cloudflare still sends `r`/`t`. Per the draft, a field that is not a valid structured
  field is ignored as a whole. For draft 06, `RateLimit-Limit` supplies the window when it includes
  one. Otherwise, the parser uses a positive integer `w` from the matching quota in an integer
  `RateLimit-Policy` list. For example, a limit of `1000` with policy `100;w=60, 1000;w=3600` has
  a one-hour window. Matching quotas that disagree on the window leave it unknown.
- **Mistral** OCR puts the window in the header name (`x-ratelimit-limit-ocr-pages-minute`) and
  sends no reset. `Window` is set; `Reset` stays zero.
- **Groq** `-requests` headers count per day and `-tokens` per minute, but the headers do not say so.
- **Anthropic** rounds token `remaining` to the nearest thousand, so 0 does not always mean empty.
  The undocumented `anthropic-ratelimit-unified-*` headers are skipped.
- **Linear** sends `requests` and `complexity` buckets. When an endpoint has its own request limit,
  `X-RateLimit-Endpoint-Name` supplies its `Name` (for example, `issueCreate`). If the header is
  missing, invalid or the name of another bucket, the name stays `endpoint-requests`. Valid names
  contain 1 to 64 ASCII letters, digits, underscores, hyphens or dots. `X-Complexity` is ignored. Other APIs that put the bucket
  name first are read the same way.
- **X** gives the per-endpoint window (15 minutes on most endpoints) the name `default` and the posting caps `app-24hour` and
  `user-24hour`. When the daily user cap is spent, `WaitFor` returns the time until it resets, which
  can be hours; `Transport` hands that response back instead of sleeping past `MaxWait`.
- **HubSpot** sends no reset time. The rolling window is `interval` (its `Window` comes from
  `-Interval-Milliseconds`) and the daily cap is `daily`, which resets at midnight in the account's
  time zone. Search endpoints send none of these headers. On a 429 without `Retry-After`, `Transport` falls back to backoff. The deprecated
  `-Secondly` pair is skipped.
- **GitLab** sends the draft 06 trio with a Unix-seconds reset, plus `RateLimit-Name` (used as the
  limit's `Name`, for example `throttle_authenticated_api`) and `RateLimit-Observed` (`Used`). It
  rounds `RateLimit-Limit` to a per-minute figure but counts `Remaining` against the real limit, so on
  a self-managed instance with a one-hour window the headers can say 120 max and 7150 remaining.
  When `Observed` is sent and something remains, `Max` is `Remaining + Used` instead. When
  `Remaining` is 0 the real limit can't be recovered, so `Max` stays the per-minute figure and `Used`
  may be larger than it. Only the most restrictive throttle is reported, and per-action limits such
  as issue creation are not in these headers at all.
- **Shopify** REST reports a leaky bucket as `used/size`. `Used` and `Max` come from it and
  `Remaining` is the difference. There is no reset time; the bucket drains at a rate set by the plan.
- **Discord** names each limit by `X-RateLimit-Bucket`. The bucket leaves out the route's top-level
  resource (channel, guild or webhook id), and routes with different ids can have separate limits, so
  key a queue on the bucket plus that id. `X-RateLimit-Reset-After` is read before the absolute
  `X-RateLimit-Reset`, so a wrong local clock doesn't change the wait. On a 429 Discord also sends
  `X-RateLimit-Scope` (`user`, `global` or `shared`), which fills `Scope`, and on a global one
  `X-RateLimit-Global: true`. Either one sets `Global`: pause every queue, not just this route's. A
  `shared` 429 comes from a per-resource limit and doesn't count toward Discord's invalid request limit.
  The JSON body's `retry_after` is more precise than `Retry-After` if you need sub-second waits.
- **Reddit** sends `X-Ratelimit-Used` and `-Remaining` but no limit, so `Max` is their sum. Reddit
  calls all three values approximate. Whenever `x-ratelimit-limit` is missing or unreadable and both
  of the others are present, `Max` is filled the same way.
- **Zendesk** sends the account limit twice: the `RateLimit-*` trio (`IETFLegacy`) and `X-Rate-Limit`
  with `-Remaining` (`XRateLimitDashed`, `Max` from the bare header when `X-Rate-Limit-Limit` is
  absent). Some endpoints also send their own limit in `Zendesk-RateLimit-{endpoint}`, which becomes a
  `Zendesk` limit named after the endpoint (`tickets-index`, `tickets-update`, `search-index`).
- **Mapbox** sends `X-Rate-Limit-Interval` (always 60), which becomes `Window`, and no remaining
  count.
- **Clock skew.** Absolute resets (Anthropic, GitHub, GitLab, OpenRouter, Linear, X, Mapbox) are compared with
  your clock. If your clock is off, so is the wait.
- **Repeated headers.** The first non-empty value of an unstructured header wins and every `RateLimit`
  line is read. Some proxies join repeated lines with `", "`, so `Retry-After: 5` sent twice arrives
  as `5, 5`. Those values are split back at the commas (HTTP dates stay whole) and the first
  non-empty piece is used. `RateLimit`, `RateLimit-Policy` and `RateLimit-Limit` are lists and are
  read whole.
- Header names are matched case-insensitively, so a hand-built `http.Header` with lower-case keys
  works too.

## License

Apache 2.0. Copyright 2026 happyx94.
