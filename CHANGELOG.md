# Changelog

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
