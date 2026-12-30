# Changelog

## Unreleased

- Linear: the per-endpoint request limit now takes its `Name` from `X-RateLimit-Endpoint-Name`
  (`issueCreate`, say). A missing or invalid name, or one that matches another bucket, keeps
  `endpoint-requests`. Code that matched `Name == "endpoint-requests"` should match on `Kind` and
  `Scheme` instead. By @SuNeK9 in #5, fixes #2.
- Draft 06: a `RateLimit-Limit` without a window now takes it from the matching integer quota in
  `RateLimit-Policy` (`1000` with `100;w=60, 1000;w=3600` gets one hour). Before, `Window` stayed
  zero. By @Phoenix0531-sudo in #4, fixes #3.

## v0.5.1

- Transport: a guessed wait from a reset far in the future (year 9999, say) saturated
  `time.Duration`, and adding jitter wrapped it to a negative wait, so the retry fired at once
  instead of waiting `MaxWait`. Jitter is now added only while it fits under `MaxWait`; the same
  fix covers a huge `Retry-After` with `MaxWait` set near the maximum. Found and fixed by
  @xmacg198620 in #1.

## v0.5.0

- Discord: on a 429, `X-RateLimit-Global` and `X-RateLimit-Scope` are read into the new `Info`
  fields `Global` and `Scope`. `Global` is true when either header says the limit is global; then pause
  every queue. They add no limit and no scheme.
- A value joined from repeated header lines with `", "` (some proxies do this) is split back at the
  commas and the first non-empty piece is used, as the Swift port already did. HTTP dates stay
  whole, and `RateLimit`, `RateLimit-Policy` and `RateLimit-Limit` are still read whole as lists.
  Before, a value like `5, 5` was not a number, so the header was skipped.

## v0.4.0

Breaking:

- Discord limits are named by `X-RateLimit-Bucket` instead of `default`.
- New `Scheme` value `Zendesk`. A `switch` over `Scheme` that expects a fixed set of values sees a new one.
- `Max` is now filled for responses with `x-ratelimit-used` and `-remaining` but no readable
  `-limit`, where it was missing.
- A response with only a bare `X-Rate-Limit` header now yields a `XRateLimitDashed` limit.

Changes:

- Discord: `X-RateLimit-Bucket` becomes the limit's `Name`. Pair it with the route's channel,
  guild or webhook id to key a queue. `X-RateLimit-Reset-After` was already preferred over
  `X-RateLimit-Reset`.
- Reddit, and any API that sends `x-ratelimit-used` and `-remaining` without `-limit`: `Max` is
  `Used + Remaining`.
- Zendesk: the per-endpoint `Zendesk-RateLimit-{endpoint}` headers (`total=100; remaining=99;
  resets=41`) are read. New scheme `Zendesk`, with the endpoint as the name. The bare `X-Rate-Limit`
  account limit fills `Max` of the `XRateLimitDashed` limit when `X-Rate-Limit-Limit` is absent.
- Mapbox: `X-Rate-Limit-Interval` fills `Window`.

## v0.3.0

- GitLab: `RateLimit-Name` becomes the limit's `Name` (it was always `default`), `RateLimit-Observed`
  fills `Used`, and `RateLimit-ResetTime` is used when `RateLimit-Reset` is missing or
  unparsable.
- GitLab rounds `RateLimit-Limit` to a per-minute figure while `RateLimit-Remaining` counts against
  the real limit. With a window other than one minute, `Max` was wrong (120 max, 7150 remaining on
  self-managed defaults). When `RateLimit-Observed` is sent and something remains, `Max` is now
  `Remaining + Used`.
- Servers that send only `RateLimit-Limit`, `-Remaining` and `-Reset` parse exactly as before. Code
  that matched a GitLab limit by the name `default` needs the throttle name now.

## v0.2.0

New header families. Additions only: limits that parsed before still parse the same way.

- Linear: `x-ratelimit-{name}-{limit,remaining,reset}` with the bucket name first (`requests`,
  `complexity`, `endpoint-requests`), resets in Unix milliseconds. New scheme `XRateLimitNamed`.
  Other APIs that put the bucket name first are read the same way.
- X API: `x-rate-limit-{limit,remaining,reset}` plus the 24-hour `x-app-limit-24hour-*` and
  `x-user-limit-24hour-*` caps on posting endpoints. New scheme `XRateLimitDashed`.
- HubSpot: `X-HubSpot-RateLimit-Max`, `-Remaining` and `-Interval-Milliseconds` as the `interval`
  limit, `-Daily` and `-Daily-Remaining` as `daily`. New scheme `HubSpot`.
- Shopify REST: `X-Shopify-Shop-Api-Call-Limit` (`32/40`) with `Used`, `Max` and `Remaining`. New
  scheme `Shopify`.
- Before this release all four were dropped, so `WaitFor` on a successful response could miss an
  empty X daily cap or Linear endpoint limit.

## v0.1.1

- RFC 850 dates (`Sunday, 06-Nov-94 08:49:37 GMT`) in `Retry-After` and reset headers now read the
  two-digit year the way RFC 9110 asks: the nearest matching year no more than 50 years after the
  `now` passed to `Parse`. Before, `http.ParseTime`'s fixed 1969 pivot was used, so in 2026 a year
  like `70` was read as 1970 instead of 2070. The other two date forms are unchanged.

## v0.1.0

First release.

- `Parse` reads `Retry-After`, `retry-after-ms`, IETF `RateLimit`/`RateLimit-Policy` (draft 12,
  plus the `r`/`t` form from drafts 08 to 11), the draft 06 `RateLimit-*` trio, OpenAI-style
  `x-ratelimit-*-{name}`, Anthropic `anthropic-ratelimit-*`, and GitHub/OpenRouter `x-ratelimit-*`.
- `Info.WaitFor` and `Info.WaitForRetry` say how long to wait before retrying.
- `Transport` retries 429 and 503 with header-based waits or capped, jittered backoff.
