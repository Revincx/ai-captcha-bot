# AI Captcha Bot

[简体中文](README.md) | **English**

A Telegram join-verification bot built with Go, [Telego](https://telego.pixelbox.dev/) v1 and multi-model Decisions APIs (Gemini / OpenAI / TypeSafe Jev). One multimodal call scores a new member's name, bio, linked channel and avatar, then approves, rejects, or falls back to a web captcha.

## Features

- **Three provider protocols**: `gemini`, `openai`, `jev`, with multiple instances and a custom `base_url` (e.g. OpenRouter). Provider and model names are never shown in Telegram.
- **Mutually exclusive modes**: `off` / `join_request` (approve join requests) / `post_join` (mute on join, then evaluate).
- **Multi-dimension scoring**: spam, crawling bot, language match, profile authenticity, avatar risk, plus per-group custom rules.
- **Two-level cache**: in-memory + SQLite (pure Go, no CGO), with `singleflight` for concurrent requests.
- **Rate limiting and temporary bans**: caps attempts and AI evaluations per `(chat_id, user_id)`, then bans temporarily.
- **Web Captcha fallback**: when the AI is unsure, errors, or times out, users get a Mini App + Cloudflare Turnstile challenge. AI can also be disabled to run Web Captcha only.
- **Audit log push**: bind a log group or channel per chat; every event carries a UUIDv7 ID.
- **Admin panel**: slash commands + Inline Keyboard; every action checks admin permissions.
- **UI i18n**: Simplified Chinese / Traditional Chinese / English, auto-selected from the user's `language_code`.

## Quick Start

**Prerequisites**: Go 1.26+; a bot token from [@BotFather](https://t.me/BotFather); at least one AI provider key or Turnstile credentials (at least one of `ai.enabled` and `web_captcha.enabled` must be on).

```bash
cp config.example.yaml config.yaml
cp .env.example .env       # fill in TELEGRAM_BOT_TOKEN and your model API key
make build
./bin/ai-captcha-bot -config config.yaml
```

Self-hosted Bot API server: set `telegram.api_url` (`BOT_TELEGRAM_API_URL`); empty means the official endpoint.

### Docker Compose

[docker-compose.example.yaml](docker-compose.example.yaml) starts only the bot by default. `--profile local-api` also starts a co-located `aiogram/telegram-bot-api` (`--local` mode) and reads avatar files through a shared volume.

```bash
# Official Bot API
docker compose -f docker-compose.example.yaml up -d --build

# Co-located local Bot API; set in .env first:
#   BOT_TELEGRAM_API_URL=http://telegram-bot-api:8081
#   BOT_TELEGRAM_LOCAL_FILE_DIR=/var/lib/telegram-bot-api
#   TELEGRAM_API_ID / TELEGRAM_API_HASH (https://my.telegram.org)
# If the bot previously used the official API, call logOut once before switching.
docker compose -f docker-compose.example.yaml --profile local-api up -d --build
```

Outside Docker, or with a different mount path, set `telegram.local_file_dir` (`BOT_TELEGRAM_LOCAL_FILE_DIR`) to the host directory.

## Provider Configuration

Define named instances under `ai.providers` and pick one with `ai.default_provider`. Required: `type`, `model`, `api_key`. `base_url` is optional and overrides the full POST endpoint.

| `type` | Default endpoint | Auth header |
| :--- | :--- | :--- |
| `gemini` | `https://generativelanguage.googleapis.com/v1beta/decisions` | `x-goog-api-key` |
| `openai` | `https://api.openai.com/v1/decisions` | `Authorization: Bearer` |
| `jev` | `https://api.typesafe.ai/v1/systemone` | `Authorization: Bearer` |

- **OpenRouter**: `type: jev`, `base_url: https://openrouter.ai/api/v1/decisions`, and an OpenRouter model name.
- **Avatar analysis** with `jev` needs Jev 1.16+; the version is not validated.
- **Animated GIF avatars** are converted to compressed JPEG (first frame, longest side `640px`).
- API keys live only in config / environment variables, never in the database, logs, or Telegram menus.

## Bot Permissions

| Mode | Required | Recommended |
| :--- | :--- | :--- |
| `join_request` | Invite Users (plus Restrict Members when the fail action is "ban") | Delete Messages, Restrict Members (rate-limit temp bans) |
| `post_join` | Restrict Members | Delete Messages |

The bot self-checks permissions when you switch modes and reports anything missing.

## Admin Commands

| Command | Description |
| :--- | :--- |
| `/start` | Welcome message; deep link `cfg_<chat_id>` opens a group's config in private chat |
| `/help` | Commands and permission help |
| `/settings` / `/config` | Open the config panel |
| `/mode [off\|join_request\|post_join]` | Show / switch verification mode |
| `/forcecaptcha [on\|off]` | Force Web Captcha for everyone (requires `web_captcha`) |
| `/setttl [duration\|default]` | Set verification timeout, `30s`–`24h` (requires `web_captcha`) |
| `/status` | Group config, cache, pending count and 24h stats |
| `/check [user_id]` | Dry-run scoring for a replied-to or specified user |
| `/cache [stats\|clear [user_id]]` | Show / clear cache |
| `/setlang [auto\|zh-hans\|zh-hant\|en]` | Set the bot UI language |
| `/setrules <text\|clear>` | Set / clear custom moderation rules |
| `/setlogchannel [chat_id\|@username\|clear]` | Set / clear the audit log target |

The panel covers: mode, threshold presets and tuning, scoring dimensions, actions, allowed user languages, cache, verification timeout, rate-limit toggle, UI language.

## Web Captcha

With `web_captcha.enabled`, the bot also listens on `web_captcha.listen_addr` (default `:8081`). It can terminate TLS itself or sit behind a reverse proxy (set `trust_proxy_headers: true`).

- **Triggers**: with `ai.enabled: false`, every join. Otherwise only when the AI result is `borderline` / `api_error` / `timeout` and the group policy is `pending`. Without `web_captcha`, these users stay pending (`pending_verifications`).
- **`join_request`**: a WebApp button is sent by private message only when verification is needed; with `guard_bot_mode: true` the Mini App pops up via `sendChatJoinRequestWebApp` instead. Users the AI approves or rejects directly are not prompted.
- **`post_join`**: the user is muted on join and a verify button (`startapp` deep link; configure the Mini App URL in @BotFather) appears in the group. Without Web Captcha, admin-only "Approve / Reject" buttons are shown instead. Except on success, every ending path cleans up leftover join / leave service messages and prompts (needs Delete Messages).
- **Timeout and retries**: timeout comes from `web_captcha.challenge_ttl`, adjustable per group via `/setttl`; up to `max_attempts: 5` tries (accumulated across re-applications); `on_timeout: reject` declines the request or kicks the user, never a permanent ban.
- **Security**: `initData` signature and age checks, `user.id` binding, server-side Turnstile verification, atomic state transitions against replay, strict CSP.

See [docs/architecture.md](docs/architecture.md).

## Rate Limiting

Configured under `rate_limit` (on by default) and toggled per group in `/settings` (default for new groups: `defaults.rate_limit_enabled`). Applies to both modes.

- **Defaults**: at most `max_attempts: 5` within `window: 10m` (the 6th triggers a temp ban); `cooldown: 20s`; `reject_cooldown: 5m` after a rejection or timeout; at most `max_ai_evaluations: 2` cache-missing AI evaluations per window.
- **Cache first**: with the `user_group` cache key, a cache hit skips profile and avatar collection; `post_join` cache approvals pass silently.
- **Temp ban**: on overflow the bot calls `banChatMember` for `ban_duration` (default `1h`), which must be `0s` (local block only) or `1m`–`365d`. Basic groups (`chat_type=group`) never use `until_date`; in `join_request` without Restrict Members it degrades to reject + local block.

## Prompts

The system prompt, questions and scoring criteria live in [prompts/decisions_prompt.json](prompts/decisions_prompt.json), embedded via `//go:embed`. Edit and rebuild; the prompt fingerprint is part of the cache key, so stale entries expire automatically.

Group custom rules (`/setrules`) are submitted as a separate question, `custom_rules_decision`; the AI answers `approve` / `reject` / `no_match`. `approve` / `reject` override built-in rules (`reject` wins on conflict); `no_match` falls back to them. No extra tokens are used when no rules are set.

## Logging and Audit

- **Runtime logs**: `log.level` (`debug` / `info` / `warn` / `error`) and `log.format` (`text` / `json`). `debug` adds full request / response JSON and score details; secrets, tokens, headers and image bytes are always redacted.
- **Audit push**: `/setlogchannel <chat_id|@username>` binds a target chat per group or channel (nothing is pushed if unset; the operator must be an admin of the target and the bot must be able to post). Entries cover member verification results, rejection reasons, captcha outcomes, rate-limit blocks and manual admin actions. AI scores are collapsed and each entry has an `event_id` (UUIDv7); providers, models and database IDs are never shown.

## Offline Evaluation

[scripts/eval_benchmark.py](scripts/eval_benchmark.py) reuses the Go prompts, request construction and policy logic to evaluate a single account or a labeled dataset, reporting per-dimension scores, verdicts, and accuracy / precision / recall / F1 / confusion matrices. It needs only the Python 3 standard library (`Pillow` on demand for GIF avatars).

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

- **Credentials**: `--model` or `AI_MODEL`; `AI_API_KEY` or `GEMINI_API_KEY` / `OPENAI_API_KEY` / `JEV_API_KEY` / `TYPESAFE_API_KEY`; optional `AI_BASE_URL`. Without `--provider`, it is inferred from whichever key is set.
- **Avatars (optional)**: in `profile`, use `avatar_path`, `avatar_base64` (Data URIs allowed) or `avatar`; max `2MB`; Base64 is redacted in reports.

## Development

```bash
go vet ./...
go test -v -race ./...
CGO_ENABLED=0 go build -o bin/ai-captcha-bot ./cmd/bot
pytest -v scripts/test_eval_benchmark.py   # evaluation script
```

Contributors and AI coding agents: see [AGENTS.md](AGENTS.md).
