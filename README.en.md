# AI Captcha Bot

[简体中文](README.md) | **English**

A Telegram join-verification bot built with Go, [Telego](https://telego.pixelbox.dev/) v1 and multi-model Decisions APIs (Gemini / OpenAI / TypeSafe Jev). In a single multimodal call it scores a new member's name, username, bio, linked channel, business info and avatar, then approves, rejects, or falls back to a web captcha.

## Features

- **Three provider protocols**: `gemini`, `openai`, `jev`, with multiple named instances and a custom `base_url` (e.g. OpenRouter). Provider and model names are never shown in Telegram.
- **Mutually exclusive modes**: `off` / `join_request` (approve or decline join requests) / `post_join` (mute on join, then unmute or `kick` / `ban` / `mute` after evaluation).
- **Multi-dimension scoring**: spam, crawling bot, language match, profile authenticity, avatar risk, plus optional per-group custom rules, combined into an overall risk level.
- **Two-level cache**: in-memory + SQLite (pure Go, no CGO), with `singleflight` to deduplicate concurrent requests; in `user_group` mode cache lookups run before profile and avatar API calls.
- **Rate limiting & temporary ban**: per-`(chat_id, user_id)` protection across both `join_request` and `post_join` modes with cooldowns, post-rejection backoff, uncached AI evaluation caps, concurrency deduplication locks, and automatic temporary bans via Telegram `banChatMember(until_date)`.
- **Web Captcha fallback**: when the AI is unsure, errors, or times out, users get a Telegram Mini App + Cloudflare Turnstile challenge. AI can also be disabled to run Web Captcha only.
- **Admin panel**: slash commands + Inline Keyboard menus; every action checks admin permissions.
- **Audit log push**: optionally bind a dedicated group or channel via `/setlogchannel` to receive concise verification, rate limit, and manual admin action logs (no global default, no button panel), with AI scores folded in a collapsible blockquote and each event identified by a unique UUIDv7.
- **UI i18n**: Simplified Chinese / Traditional Chinese / English, auto-selected from the user's `language_code`.

## Quick Start

**Prerequisites**: Go 1.26+; a Telegram bot token from [@BotFather](https://t.me/BotFather); at least one AI provider key or Cloudflare Turnstile credentials (at least one of `ai.enabled` and `web_captcha.enabled` must be on).

```bash
cp config.example.yaml config.yaml
cp .env.example .env       # fill in TELEGRAM_BOT_TOKEN and your model API key
make build
./bin/ai-captcha-bot -config config.yaml
```

Set `telegram.api_url` (`BOT_TELEGRAM_API_URL`) to use a self-hosted Bot API server; leave it empty for the official endpoint.

### Docker Compose

[docker-compose.example.yaml](docker-compose.example.yaml) starts only the bot by default. Add `--profile local-api` to also run a co-located `aiogram/telegram-bot-api` (`--local` mode) and read avatar files through a shared volume.

```bash
# Official Bot API
docker compose -f docker-compose.example.yaml up -d --build

# Co-located local Bot API; set these in .env first:
#   BOT_TELEGRAM_API_URL=http://telegram-bot-api:8081
#   BOT_TELEGRAM_LOCAL_FILE_DIR=/var/lib/telegram-bot-api
#   TELEGRAM_API_ID / TELEGRAM_API_HASH (from https://my.telegram.org)
# If the bot previously ran on the official API, call logOut once before switching.
docker compose -f docker-compose.example.yaml --profile local-api up -d --build
```

Outside Docker, or with a different mount path, set `telegram.local_file_dir` (`BOT_TELEGRAM_LOCAL_FILE_DIR`) to the host directory; paths are remapped automatically and path escapes are blocked.

## Provider Configuration

Define named instances under `ai.providers` and pick one with `ai.default_provider`. Each needs `type`, `model` (no built-in default) and `api_key`; `base_url` is optional and overrides the full POST endpoint.

| `type` | Default endpoint | Auth header |
| :--- | :--- | :--- |
| `gemini` | `https://generativelanguage.googleapis.com/v1beta/decisions` | `x-goog-api-key` |
| `openai` | `https://api.openai.com/v1/decisions` | `Authorization: Bearer` |
| `jev` | `https://api.typesafe.ai/v1/systemone` | `Authorization: Bearer` (adds `TypeSafe-Danger-Zone-Images: true` when images are sent) |

- **OpenRouter**: use `type: jev`, `base_url: https://openrouter.ai/api/v1/decisions`, and an OpenRouter model name.
- **Jev image input** requires Jev 1.16+; the version is not validated.
- **Animated GIF avatars** are converted to compressed JPEG (first frame, white background, longest side capped at `640px`).
- API keys live only in config / environment variables, never in SQLite, logs, or Telegram menus.

## Bot Permissions

| Mode | Required | Recommended |
| :--- | :--- | :--- |
| `join_request` | Invite Users | Delete Messages, Restrict Members (optional, for automatic temp-bans on rate limit) |
| `post_join` | Restrict Members | Delete Messages |

The bot self-checks permissions when you switch modes and reports anything missing.

## Admin Commands

| Command | Description |
| :--- | :--- |
| `/start` | Welcome message; deep link `cfg_<chat_id>` opens a group's config panel in private chat |
| `/help` | Commands and permission help |
| `/settings` / `/config` | Open the interactive config panel |
| `/mode [off\|join_request\|post_join]` | Show / switch verification mode |
| `/forcecaptcha [on\|off]` | Force Web Captcha for everyone (requires `web_captcha`) |
| `/setttl [duration\|default]` | Set verification timeout, `30s`–`24h` (requires `web_captcha`) |
| `/status` | Group config, cache stats, pending count and 24h stats |
| `/check [user_id]` | Dry-run scoring for a replied-to or specified user |
| `/cache [stats\|clear [user_id]]` | Show / clear cache |
| `/setlang [auto\|zh-hans\|zh-hant\|en]` | Set the bot UI language |
| `/setrules <text\|clear>` | Set / clear custom moderation rules |
| `/setlogchannel [chat_id\|@username\|clear]` | Set / clear audit log target group or channel (no button panel, no global default) |

The panel covers: mode, threshold presets (lenient / standard / strict) and fine-tuning, scoring dimension toggles, actions (reject action, pending policy, error policy), allowed user languages, cache, verification timeout, rate limit toggle, and UI language.

## Web Captcha

With `web_captcha.enabled`, the bot also listens on `web_captcha.listen_addr` (default `:8081`). It can terminate TLS itself or sit behind a reverse proxy (set `trust_proxy_headers: true`).

- **Triggers**: with `ai.enabled: false`, every join uses Web Captcha. Otherwise it triggers only when the AI result is `borderline` / `api_error` / `timeout` and the group policy is `pending`. Without `web_captcha`, those users stay pending in `pending_verifications`.
- **`join_request`**: opens verification only when a human check is needed — in non-Guard mode, a DM WebApp button is sent only when verification is required; with `guard_bot_mode: true`, the Mini App pops up via `sendChatJoinRequestWebApp` only when verification is required. Direct AI approvals and rejections neither pop up a Mini App nor send a DM.
- **`post_join`**: new members are muted with an in-group prompt; when Web Captcha is enabled and awaiting user verification, only the user's `startapp` deep link button is shown (configure the Mini App URL in @BotFather); when Web Captcha is disabled (or falls back to manual review), side-by-side admin-only Approve / Reject buttons are displayed. Unless verification is approved, any rejection, timeout, manual ban, or early departure automatically deletes residual join/leave service messages and prompts (requires Delete Messages permission).
- **Timeout and retries**: timeout comes from `web_captcha.challenge_ttl` and can be changed per group via `/setttl` or the panel; up to `max_attempts: 5` tries (failed attempts persist across regenerated tokens for the same pending entry); `on_timeout: reject` declines the request or kicks the user (never a permanent ban).
- **Security**: `initData` signature and age checks, `user.id` binding, server-side Turnstile verification, atomic state transitions against replay, and strict CSP.

See [docs/architecture.md](docs/architecture.md).

## Rate Limiting & Anti-Flood

Global parameters are configured under `rate_limit` in `config.yaml` (enabled by default), and each group/channel can toggle protection on or off in `/settings` (button immediately to the right of Verification Timeout; enabled by default, adjustable for new chats via `defaults.rate_limit_enabled`), covering both `join_request` and `post_join` modes:

- **Defaults**: at most `max_attempts: 5` attempts within `window: 10m` (the 6th attempt triggers a temporary ban); `cooldown: 20s` between consecutive attempts; `reject_cooldown: 5m` after rejection or captcha timeout; and `max_ai_evaluations: 2` uncached AI evaluations per window (preventing `profile_aware` profile-churn token draining).
- **Cache pre-check & locks**: in `user_group` mode, cache hits skip Telegram profile and avatar collection APIs completely (in `post_join`, cached approvals pass silently without restrict/unrestrict noise). Concurrent duplicate updates are deduplicated per `(chat_id, user_id)` with a non-blocking gate, and pending state transitions use reference-counted keyed mutexes to prevent races and memory leaks.
- **Temporary ban safety boundaries**: exceeding `max_attempts` calls `banChatMember` with `until_date` for `ban_duration: 1h`. Because Telegram treats `until_date <= 30s` or `> 366d` as a permanent ban, validation restricts it to `0s` (local block window only) or `1m`–`365d`. Basic groups (`chat_type=group`) never call `banChatMember` with `until_date`, and missing Restrict Members permission in `join_request` mode degrades gracefully to fast-decline plus a local block window.

## Prompts

The system prompt, questions and scoring criteria live in [prompts/decisions_prompt.json](prompts/decisions_prompt.json) and are embedded via `//go:embed`. Edit and rebuild to change them; the prompt fingerprint is part of the cache key, so stale cache entries expire automatically. Group custom rules (`/setrules`) are injected solely into the `custom_rules_decision` question (not the shared state) as a 3-way choice (`approve` / `reject` / `no_match`): matched `approve` or `reject` overrides built-in verdicts (conflicts prioritize `reject`), while `no_match` falls back to built-in rules; unset rules cost no extra tokens.

## Logging

Configure with `log.level` (`debug` / `info` / `warn` / `error`) and `log.format` (`text` / `json`). `info` logs events, AI latency and tokens, verdicts and admin changes; `debug` adds full request / response JSON, user profiles, score details and cache hits. Secrets, tokens, headers and image bytes are always redacted.

Each group or channel may also bind a dedicated audit log target chat via `/setlogchannel <chat_id|@username>` (unset by default with no pushing; `/setlogchannel clear` removes it; the caller must be an admin of the target chat and the bot must be allowed to send/post messages there). Pushed messages stay concise and never expose provider names, models, tokens, latency, or numeric database primary keys; AI scores are folded inside a Telegram `<blockquote expandable>` block, and each message includes the event's UUIDv7 (`audit_logs.event_id`). Covered events include member verification outcomes, Web Captcha resolutions/timeouts, rate limit triggers (temp-bans and uncached AI eval caps), and manual admin member actions (`post_join` approve/reject buttons, native approvals/bans/unrestricts, and admin-invite bypasses).

## Offline Evaluation

[scripts/eval_benchmark.py](scripts/eval_benchmark.py) reuses the Go prompts, request construction and policy logic to evaluate a single account or a labeled dataset, reporting per-dimension scores, verdicts, and accuracy / precision / recall / F1 / confusion matrices. It needs only the Python 3 standard library (`Pillow` is used on demand for GIF avatars).

```bash
# Dry run without credentials
python3 scripts/eval_benchmark.py --input scripts/datasets/sample_dataset.json --dry-run

# Evaluate a dataset and export a report
export GEMINI_API_KEY=your-key
python3 scripts/eval_benchmark.py --provider gemini --model gemini-decision-2 \
  --input scripts/datasets/sample_dataset.json --output reports/bench.json

# Single inline JSON profile
python3 scripts/eval_benchmark.py --provider jev --model jev-1.16.0 \
  --json '{"user_id":1,"first_name":"Alice","is_spam":false}' --allowed-languages zh,en
```

- **Credentials**: `--model` or `AI_MODEL`; `AI_API_KEY` or `GEMINI_API_KEY` / `OPENAI_API_KEY` / `JEV_API_KEY` / `TYPESAFE_API_KEY`; optional `AI_BASE_URL` (or provider-specific variables). Without `--provider`, the provider is inferred from whichever key is set.
- **Avatars (optional)**: use `avatar_path` (relative paths resolve against the data file's directory), `avatar_base64` (Data URIs allowed) or the shorthand `avatar` in `profile`; max `2MB`; Base64 is redacted in reports.
- **Script tests**: `pytest -v scripts/test_eval_benchmark.py`

## Development

```bash
go vet ./...
go test -v -race ./...
CGO_ENABLED=0 go build -o bin/ai-captcha-bot ./cmd/bot
```

Contributors and AI coding agents: see [AGENTS.md](AGENTS.md).
