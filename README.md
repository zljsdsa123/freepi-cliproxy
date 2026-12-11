# freepi-cliproxy

CPA native dynamic plugin for **FreePI (freepi.ai)**. It publishes the free
tier's OpenAI-compatible chat endpoint as a CLIProxyAPI provider, with GitHub
sign-in, the ad-gate warm-up, session-slot recovery, quota reporting and the
conversation-ownership guard.

```
OpenAI SDK / Claude Code / Codex
        │  (CPA host: /v1/chat/completions)
        ▼
  freepi plugin (this repo)
        │  ① auth: GitHub device code, or a pasted JWT
        │  ② ad impression pair (free tier requires it)
        │  ③ chat upstream: api.freepi.ai/v1/chat/completions
        │  ④ gate recovery: re-warm, session reset, one-request wait
        ▼
  api.freepi.ai
```

## Status

Early implementation, **not yet validated against a live FreePI account**. The
protocol constants and error codes come from the two public freepi projects
(`pingmike2/freepi-magpie-plugin` and `xmsssssss/FREEPI2API`) and their
documented observations; the plugin has only been exercised against a fake
upstream so far.

## Install

```sh
# build + drop into the host's plugin dir, then enable plugins.configs.freepi
./install.sh

# or by hand
CGO_ENABLED=1 go build -buildmode=c-shared -o "$HOME/.cli-proxy-api/plugins/freepi.dylib" .
```

`config.yaml`:

```yaml
plugins:
  enabled: true
  configs:
    freepi:
      enabled: true
      priority: 100
```

## Sign in

1. Management panel → Auth files → add provider **freepi**. By default, the
   plugin uses the browser-assisted FreePi connect flow (`/auth/connect/start`).
   Set `login_mode: device` to use GitHub device code instead.
2. Or paste a JWT from the free-pi CLI (`FREEPI_TOKEN=…`, quotes and a `Bearer `
   prefix are stripped). The token is validated against `/me` before it is
   stored; a bad paste is rejected at import instead of failing every request.
3. To use GitHub device code instead of the default connect flow, set
   `login_mode: device` (`/auth/github/device`).

Tokens are 90-day JWTs with no refresh token. The plugin sets
`NextRefreshAfter` to one hour before expiry; re-run the sign-in when the host
reports the credential expired.

## What the plugin handles

| Upstream gate | What it is | The plugin's answer |
|---|---|---|
| `ads_required` 403 (or a fake 200 with no content) | the account must serve an ad impression before its first chat | `GET /ads/next` → optional gravity pixel → `POST /ads/impression`, cached per creditor for `ads_ttl_seconds` (900s), re-run on the gate |
| `concurrent_session` 409/429 | all four CLI session slots are held | `POST /session/reset`, rotate the session id, retry up to `session_reset_retries` |
| `concurrent` 429 | one request at a time per account | wait out the reported cooldown inside `account_wait_seconds`, then retry |
| `hourly_ceiling` / `daily_cap` / `credits_exhausted` | allowance caps | return 429 with `retry_after_seconds` and `credential_scoped`, so the host cools the credential and rotates |
| `account_review` 403 | the account is under review | return 403 and let the host drop the credential (checked before the ads gate) |
| "This conversation belongs to another free-pi account" | the upstream pins a conversation to its first account and says so in a 200 body | detected before any chunk is forwarded; returned as `409 conversation_owner_conflict` |

Streaming is preferred upstream: the plugin always asks for SSE and folds the
stream back into one `chat.completion` for non-streaming clients. For streaming
clients the first content-bearing chunks are held until the ownership
placeholder has been ruled out, then forwarded.

## Models

The list comes live from `GET /client-version` (10-minute cache, static
fallback when unreachable) and is filtered by `model_policy`:

- `free_only` (default): free-tier models only. The 21 `premium_only` models
  are hidden because they need premium credits.
- `all`: everything the catalog serves.

On top of the policy, this build only publishes three models: `particle`,
`glm-5.3-flash` and `deepseek-v4.1-flash`. Everything else in the catalog is
hidden regardless of `model_policy`.

Unknown model ids are rejected with a 400 rather than forwarded: the upstream
silently falls back to `particle`, so passing one through would show the client
a model it did not ask for. Set `allow_unknown_models: true` to opt out.

## Quota card

`quota.describe` / `quota.fetch` read `GET /me` and render remaining / daily
credits, the tier and the UTC refill time. `quota.reset` reports unsupported.
A cached exhausted allowance is rejected with a credential-scoped 429 before
the request reaches the upstream; probe failures fail open.

## Configuration

| Key | Default | Meaning |
|---|---|---|
| `base_url` | `https://api.freepi.ai` | upstream origin |
| `login_mode` | `connect` | `connect` or `device` |
| `client_version` | `0.6.32` | `x-client-version` sent upstream |
| `ads_ttl_seconds` | `900` | re-run the impression pair after this many seconds |
| `ads_warmup` | `true` | disable only for debugging |
| `model_policy` | `free_only` | `free_only` or `all` |
| `allow_unknown_models` | `false` | pass through ids missing from the catalog |
| `capture_stream_usage` | `true` | ask for `stream_options.include_usage` |
| `session_reset_retries` | `3` | `concurrent_session` reset attempts per request |
| `account_wait_seconds` | `25` | how long one request may wait out the one-request cap |
| `timezone` / `locale` | `Asia/Shanghai` / `zh-CN` | fingerprint headers |
| `consent_version` | `4` | consent form version |

## Differences from the standalone proxies

The host owns account rotation, cooldowns and the queue, so this plugin does
**not** implement a pool: one credential per request, the host's scheduler
picks it. Conversation affinity is likewise the host's job (its scheduler and
affinity lookup see session state that a plugin executor does not); the plugin
only detects the ownership placeholder when it slips through.

It also does not fingerprint the client: `os` / `arch` come from the actual
runtime instead of being randomized per account. A single-host, multi-account
setup is visible to the upstream either way, and faking a different machine per
credential is a deliberate choice this plugin leaves to the user's deployment
(per-credential `proxy_url` is supported).

## Compliance

The upstream protocol was reverse-engineered from the free-pi CLI. Wrapping a
CLI session into an API may violate freepi's terms of service, and the upstream
may change the protocol or remove the free tier at any time. Use it with your
own account, at your own risk. This project is not affiliated with freepi.

## Tests

```sh
go test ./...
```

The suite runs against fake upstreams: catalog, ads, device/connect login,
`/me`, chat streaming, the ownership placeholder, the ad-gated fake 200,
session reset, quota gate, and the registration envelope.

## License

MIT
