# Architecture

## Overview

```mermaid
flowchart TD
    TG["Telegram Bot API (Telego v1)"] -->|"chat_join_request"| JR["JoinRequest Handler"]
    TG -->|"chat_member"| PJ["PostJoin Handler"]
    TG -->|"message / callback_query"| ADM["Admin Commands & Inline Menu"]

    JR -->|"mode == join_request"| COL["Profile Collector\n(User + Bio + GetChat + Avatar)"]
    PJ -->|"mode == post_join\n(Restrict first)"| COL

    COL --> EV["Evaluator Service"]
    EV --> CACHE["Two-Tier Cache\n(L1 Memory + L2 SQLite + singleflight)"]
    CACHE -->|"Miss"| PROV["Provider Registry"]

    PROV --> P1["gemini\ngenerativelanguage.googleapis.com/v1beta/decisions"]
    PROV --> P2["openai\napi.openai.com/v1/decisions"]
    PROV --> P3["jev\napi.typesafe.ai/v1/systemone\n(or base_url -> openrouter.ai/api/v1/decisions)"]

    EV --> POL["Policy Engine\n(Per-dimension Thresholds + Weighted Risk)"]
    POL -->|"Approve"| OK["Approve / Unrestrict"]
    POL -->|"Reject"| REJ["Decline / Kick / Ban / Mute"]
    POL -->|"Borderline / Error / Timeout"| FB["FallbackHandler\n(Web Captcha Mini App / Keep Pending)"]

    ADM --> STORE["SQLite Store\n(group_configs / decision_cache / pending_verifications / audit_logs)"]
    JR --> STORE
    PJ --> STORE
    CACHE --> STORE
```

## Mutually Exclusive Verification Modes

Every group stores exactly one `VerificationMode` value in `group_configs.mode`:

| Mode | Trigger Update | Other Trigger | Default Uncertain / Error Behavior |
| :--- | :--- | :--- | :--- |
| `off` | Ignored | Ignored | N/A |
| `join_request` | `chat_join_request` | `chat_member` ignored | Prompt Web Captcha Mini App (DM WebApp or Guard Bot) when enabled; otherwise leave join request pending |
| `post_join` | `chat_member` (new join) | `chat_join_request` ignored | Prompt Web Captcha Mini App (`startapp` direct link) while muted when enabled; otherwise keep user restricted/muted |

In `post_join` mode, users approved by an admin manually adding them (`From.ID != user.ID` and `From` is a group admin) are skipped so normal admin invites are never interrupted. Immediately upon detecting a new self-join, the bot calls `RestrictChatMember` before invoking the AI API to prevent spam bursts during evaluation latency.

## Multi-Dimensional Scoring Model

A single forward pass to the configured Decisions API model (`gemini` / `openai` / `jev`) evaluates:

| Question Key | Type | Scale / Values | Risk Conversion |
| :--- | :--- | :--- | :--- |
| `spam_score` | `score` | 5 levels (`0..4`) | `norm = raw / 4` (higher = riskier) |
| `crawling_bot_score` | `score` | 5 levels (`0..4`) | `norm = raw / 4` (higher = riskier) |
| `language_match_score` | `score` | 5 levels (`0..4`) | `langRisk = 1 - raw / 4` (when `AllowedLanguages` is set) |
| `detected_language` | `choice` | `zh/en/ja/ko/ru/es/ar/other/unknown` | Informational + shown in reports |
| `profile_authenticity_score` | `score` | 5 levels (`0..4`) | `authRisk = 1 - raw / 4` |
| `avatar_risk` | `noul` | `[0, 1]` | Included when avatar image is attached; high risk boosts composite score & adds reason |
| `custom_rules_decision` | `choice` | `approve/reject/no_match` | Included only when `custom_rules` is non-empty (rules injected solely into this question, keeping shared state unchanged). `approve`/`reject` override built-in verdicts; `no_match` defers to built-in rules |
| `overall_risk` | `choice` | `safe/suspicious/high_risk` | `suspicious` forces at least `borderline` |

### Deterministic Policy Verdict

1. If upstream safety filters block the input (`ContentBlocked`), reject immediately (`composite_risk = 1.0`).
2. Compute built-in `composite_risk` from enabled dimensions (`spam`, `crawling_bot`, `language_mismatch`, `profile_authenticity`) plus any `avatar_risk` elevation.
3. If `custom_rules` is non-empty and `custom_rules_decision` is returned: `approve` immediately approves and `reject` immediately rejects (overriding built-in verdicts while preserving built-in `composite_risk` for reporting/audit). On `no_match` (or unknown value), fall through to step 4.
4. Hard reject if any enabled built-in dimension meets its reject threshold (`spam`, `crawling_bot`, `language_mismatch`) or `composite_risk >= composite_reject_threshold`.
5. Else borderline if `composite_risk >= borderline_threshold` or `overall_risk == "suspicious"`.
6. Else approve.

## Two-Tier Cache & Deduplication

- **L1 Cache**: In-memory concurrent TTL map bounded by `cache.memory_max_entries` (default `4096`), evicting expired entries first and oldest entries when full.
- **L2 Cache**: SQLite `decision_cache` table surviving restarts, pruned periodically by a background goroutine.
- **Deduplication**: `golang.org/x/sync/singleflight.Group` guarantees concurrent events for the same key issue at most one upstream AI request.
- **Key Modes**:
  - `user_group` (default): `sha256(chat_id | user_id | provider | model | policy_fingerprint)` — resists malicious profile churn exhausting API quota.
  - `profile_aware`: appends `profile_hash` so changing name/bio/avatar invalidates cache immediately.

## SQLite Schema

1. `group_configs`: `chat_id` (PK), `mode`, `config_json`, `updated_at`
2. `decision_cache`: `cache_key` (PK), `chat_id`, `user_id`, `profile_hash`, `result_json`, `expires_at`, `created_at`
3. `pending_verifications`: `id` (PK), `chat_id`, `user_id`, `user_chat_id`, `query_id`, `mode`, `reason`, `status`, `external_ref`, `message_id`, `result_json`, `expires_at`, `created_at`, `updated_at`
4. `audit_logs`: `id` (PK autoincrement), `chat_id`, `user_id`, `username`, `mode`, `verdict`, `action`, `composite_risk`, `from_cache`, `provider`, `result_json`, `created_at`

## Pending / Fallback & Web Captcha (Mini App + Turnstile)

```go
type FallbackHandler interface {
    Handle(ctx context.Context, req FallbackRequest) (FallbackOutcome, error)
}
```

- At least one of `ai.enabled` (default `true`) or `web_captcha.enabled` (default `false`) must be enabled at startup. When `ai.enabled: false`—or when a group admin enables per-group `force_captcha` (via `/forcecaptcha on` or `/settings` → Mode submenu while `web_captcha.enabled: true`)—incoming joins bypass AI evaluation and route directly to Web Captcha (`status = "pending"`, reason `direct_captcha`).
- When `web_captcha.enabled: false`, `KeepPendingFallbackHandler` leaves the request pending / user restricted without calling any extra Telegram APIs.
- When `web_captcha.enabled: true`, `WebCaptchaFallbackHandler` pairs with `internal/webcaptcha.Server` (HTTP or direct TLS 1.2+), and Bot panels (`/settings`, `/status`, `/check`) dynamically display `pending` policies as Web Captcha verification:
  - **`join_request` (standard / non-Guard)**: direct AI approvals and rejections send no DM; only when Web Captcha is required does it pre-persist SHA-256 `external_ref` (`"wc:" + sha256(token)`) and send a DM `WebApp` button to `user_chat_id`.
  - **`join_request` (Guard Bot mode, `web_captcha.guard_bot_mode: true`)**: when `chat_join_request.query_id` is present for a group, AI evaluates first without popping up a Mini App. Direct AI approve/reject calls `answerChatJoinRequestQuery` directly (falling back to `approveChatJoinRequest`/`declineChatJoinRequest` if `QUERY_ID_INVALID`). `sendChatJoinRequestWebApp` is called only when human verification is required (`borderline`/`api_error`/`timeout` with policy `pending`, `ai.enabled: false`, or `force_captcha`), falling back to DM Web Captcha if the Guard query expired (`QUERY_ID_INVALID`).
  - **`post_join`**: sends a group prompt message; when Web Captcha is enabled and awaiting user verification, shows only the `startapp` direct link (`https://t.me/<bot>/<short_name>?startapp=<token>` or Main Mini App `https://t.me/<bot>?startapp=<token>`); when Web Captcha is disabled (or fallback is unhandled), shows side-by-side admin-only Approve / Reject callback buttons (`pj:<a|r>:<chatID>:<userID>`, strictly verified via `isGroupAdmin`).
  - **Anti-bypass security**: HMAC-SHA256 `initData` verification (retaining `signature`, rejecting duplicate keys & stale/future `auth_date`), strict `user.id` / `start_param` / `chat_join_request_query_id` binding, server-side Turnstile `/siteverify` (`hostname` + `action` enforcement), per-IP rate limiting, retry limit (`max_attempts`), per-record mutex + SQLite CAS `TransitionStatus`, CSP `frame-ancestors`, and `Referrer-Policy: no-referrer`.
  - **Expiry sweeper**: runs every 30s; `on_timeout: reject` declines join requests (or `answerChatJoinRequestQuery("decline")`) and **kicks** `post_join` members (never permanently bans). `on_timeout: keep_pending` marks links expired and answers Guard Bot queries with `"queue"`.
