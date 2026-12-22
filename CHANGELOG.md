# Changelog

## v0.1.0

First release.

- `Parse` reads `Retry-After`, `retry-after-ms`, IETF `RateLimit`/`RateLimit-Policy` (draft 12,
  plus the `r`/`t` form from drafts 08 to 11), the draft 06 `RateLimit-*` trio, OpenAI-style
  `x-ratelimit-*-{name}`, Anthropic `anthropic-ratelimit-*`, and GitHub/OpenRouter `x-ratelimit-*`.
- `Info.WaitFor` and `Info.WaitForRetry` say how long to wait before retrying.
- `Transport` retries 429 and 503 with header-based waits or capped, jittered backoff.
