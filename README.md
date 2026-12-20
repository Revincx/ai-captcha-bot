# AI Captcha Bot

基于 **Go + [Telego](https://telego.pixelbox.dev/) (v1) + Gemini Decisions 2 API** 的 Telegram 智能入群验证机器人。利用 Gemini Decision 2 的单次前向多模态决策能力（0 输出 Token），对加群用户的昵称、用户名、简介、关联频道、商业资料及头像图片进行多维度打分与自动化判定。

## 核心特性

- **多 Provider 可配置（仅服务端）**：统一抽象层，首发支持 **Google AI Studio (`aistudio`)**、**GCP Agent Platform / Vertex AI (`gcp_agent_platform`)**、**OpenRouter (`openrouter`)**，支持命名多实例配置（不在 Telegram 界面暴露 Provider / 模型信息）。
- **Bot 界面多语言（i18n）**：首批内置 **简体中文 (`zh-hans`) / 繁體中文 (`zh-hant`) / English (`en`)**，默认根据 Telegram Bot API 返回的用户 `language_code` 自动切换；也可通过 `/setlang` 或设置面板手动指定。
- **双互斥验证模式**：
  - `join_request`（入群申请审批模式）：处理 `chat_join_request`，直接批准或拒绝。
  - `post_join`（加入后验证模式）：监听 `chat_member`，入群瞬间先禁言防止刷屏，评估后自动解禁或按策略 `kick` / `ban` / `mute`。
  - 同一个群同一时刻只能处于 `off` / `join_request` / `post_join` 中的一种模式，严格互斥。
- **全量用户信息与多模态头像采集**：采集 `User` 全部字段、`ChatJoinRequest` 附带信息、`getChat` (`ChatFullInfo`) 扩展字段（`bio`、活跃用户名、`personal_chat`、`business_intro` 等）以及 `getUserProfilePhotos` 头像图片。
- **单次前向多维度打分**：
  - `spam_score`（Spamming / 广告灰产引流风险）
  - `crawling_bot_score`（爬虫机器人 / 批量小号风险）
  - `language_match_score` + `detected_language`（目标语言匹配度与语种识别）
  - `profile_authenticity_score`（账号真实度）
  - `avatar_risk`（头像二维码 / 广告 / 异常风险概率）
  - `overall_risk`（综合定性档位）
- **二级 TTL 缓存与并发去重**：L1 内存 + L2 嵌入式纯 Go SQLite（`modernc.org/sqlite`，零 CGO）持久化缓存，配合 `singleflight` 防止并发重复请求 AI API。支持 `user_group`（默认）与 `profile_aware` 两种缓存键策略。
- **待审 / 回退扩展接口**：针对难以确定（`borderline`）、AI 报错（`api_error`）与 AI 超时（`timeout`）场景，默认保持待审并持久化到 `pending_verifications` 表，预留 `FallbackHandler` 与 `ResolvePending` 接口用于后续接入 Telegram Mini App CAPTCHA。
- **管理员命令与交互按钮面板**：提供完整斜杠命令与多级 Inline Keyboard 配置菜单（支持群内直接展开或深链跳转私聊配置），所有操作严格校验群管理员权限。

## 快速开始

### 1. 环境准备

- Go 1.26+（使用纯 Go SQLite，无需 CGO / gcc）
- Telegram Bot Token（向 [@BotFather](https://t.me/BotFather) 申请）
- 至少一个 Gemini Decisions 2 Provider 凭据（AI Studio / GCP Agent Platform / OpenRouter）

### 2. 配置与运行

```bash
cp config.example.yaml config.yaml
cp .env.example .env
# 编辑 config.yaml 或导出对应环境变量（如 TELEGRAM_BOT_TOKEN、GEMINI_API_KEY 等）

# 构建并启动
make build
./bin/ai-captcha-bot -config config.yaml
```

> 也可以直接运行 `go test -v -race ./...` 和 `go vet ./...` 验证。

## 三大 Provider 配置说明

在 `config.yaml` 的 `ai.providers` 下可以同时配置多个命名实例，通过 `ai.default_provider` 指定默认实例：

| `type` | 默认端点 | 默认模型 | 鉴权字段 |
| :--- | :--- | :--- | :--- |
| `aistudio` | `https://generativelanguage.googleapis.com/v1beta/decisions` | `gemini-decision-2` | `api_key`（通过 `x-goog-api-key` 传递） |
| `gcp_agent_platform` | `https://aiplatform.googleapis.com/v1beta1/projects/{project_id}/locations/{location}/decisions` | `gemini-decision-2` | 优先级：`credentials_json` → `credentials_file` → `access_token` → `api_key` → 默认 ADC |
| `openrouter` | `https://openrouter.ai/api/v1/decisions` | `google/gemini-decision-2` | `api_key`（`Authorization: Bearer`），可选 `http_referer` / `app_title` |

> **安全说明**：所有 API Key 与 GCP 服务账号凭据仅存在于服务端配置/环境变量中，绝不会写入 SQLite 或展示在 Telegram 菜单中。

## Telegram 群权限清单

将 Bot 加入超级群并设为管理员后，不同模式所需权限如下：

| 模式 | 必需权限 | 建议权限 |
| :--- | :--- | :--- |
| `join_request`（入群申请） | `Invite Users`（邀请用户 / 审批入群申请） | `Delete Messages`（清理命令提示） |
| `post_join`（加入后验证） | `Restrict Members`（限制/封禁成员） | `Delete Messages`（清理命令提示） |

切换模式时（`/mode` 或按钮面板），Bot 会自动执行权限自检并提示缺失项。

## 管理员命令

| 命令 | 说明 |
| :--- | :--- |
| `/start` | 欢迎与帮助；支持深链 `cfg_<chat_id>` 在私聊中打开指定群配置面板 |
| `/help` | 显示命令与权限说明 |
| `/settings` / `/config` | 打开交互式 Inline Keyboard 配置面板 |
| `/mode [off\|join_request\|post_join]` | 查看或互斥切换验证模式（附带 Bot 权限自检） |
| `/status` | 查看当前群模式、Bot 界面语言、允许用户语言、阈值、缓存统计、待审数量与近 24h 审核统计 |
| `/check [user_id]` | 回复某用户消息或指定 `user_id` 试运行多维度打分（显示缓存命中与耗时，不暴露底层 Provider/模型） |
| `/cache [stats\|clear [user_id]]` | 查看缓存状态或清除指定用户/本群缓存 |
| `/setlang [auto\|zh-hans\|zh-hant\|en]` | 设置 **Bot 界面文案语言**（群内限管理员，私聊可由用户自设；无参数时弹出选择按钮） |
| `/setprompt <规则文本\|clear>` | 设置或清除本群自定义补充规则/群主题描述 |

## Inline Keyboard 配置菜单

- **模式切换**：`关闭` / `入群申请` / `加入后验证`（互斥单选）
- **阈值与预设**：一键切换 `宽松 / 标准 / 严格` 预设，并支持微调 Spam、Crawling Bot、综合拒绝、灰区与语言不匹配阈值（±0.05）
- **维度开关**：独立开关 Spamming、Crawling Bot、语言匹配、资料真实度、头像图片检测
- **处置策略**：配置 `post_join` 拒绝动作（`kick` / `ban` / `mute`）、灰区策略（`pending` / `reject` / `approve`）、异常策略（`pending` / `fail_open` / `fail_closed`）
- **用户语言与缓存**：12 种常用允许用户语言多选切换按钮（匹配任意一种即放行，并支持清空不限语言；其他自定义语种可在 `config.yaml` 的 `defaults.allowed_languages` 中配置）、缓存开关、TTL 档位（`10m` / `1h` / `6h` / `24h` / `7d`）与清空本群缓存
- **Bot 界面语言**：`自动跟随 Telegram` / `简体中文` / `繁體中文` / `English`

## 日志级别说明

在 `config.yaml` 中通过 `log.level`（`debug` / `info` / `warn` / `error`）与 `log.format`（`text` / `json`）控制结构化日志：

- **`info`**：输出启动配置摘要、Bot 群身份变更（`my_chat_member`）、入群申请与新成员加入事件、AI 调用耗时与 Token 消耗、用户评估结论及各维度分数、待审/回退与解禁处置、缓存清理以及管理员命令/菜单配置变更。
- **`debug`**：额外输出完整的 AI Decisions 2 请求 JSON（`request_json`）与原始响应 JSON（`response_json`）、采集到的用户资料（`profile_json`）、完整评分明细与概率分布（`scores_json`）、当前生效阈值与权重（`thresholds_json`）、L1/L2 缓存命中与 `singleflight` 去重记录。所有密钥、Token、HTTP 请求头以及图片原始二进制/base64 字节均会自动脱敏省略。

## 可选扩展：Web Captcha（Telegram Mini App + Cloudflare Turnstile）

- `ai.enabled`（默认 `true`）与 `web_captcha.enabled`（默认 `false`）**至少需开启一项**程序才允许启动。
- 当 `ai.enabled: false` 且 `web_captcha.enabled: true` 时，无需配置任何 AI Provider / API Key，所有新入群验证将直接走 Web Captcha（Guard Bot 模式下立即展示 Turnstile，普通 `join_request` 直接私聊发按钮，`post_join` 禁言后发 `startapp` 直链）。
- 当两者同时开启时，对于 **难以确定 (`borderline`) / AI 报错 (`api_error`) / AI 超时 (`timeout`)** 且群策略为 `pending` 的情况自动回退至 Web Captcha：

1. **监听与 TLS**：启用后会独立监听 `web_captcha.listen_addr`（默认 `:8081`），支持 `tls.enabled: true` 直接终止 TLS，或置于 Cloudflare Tunnel / Nginx / Caddy 反向代理后（需设置 `trust_proxy_headers: true`）。
2. **`join_request` 模式**：
   - 默认模式：私聊 `user_chat_id` 发送带 `WebApp` 按钮的验证提示。
   - **Guard Bot 模式（`guard_bot_mode: true`）**：收到带 `query_id` 的入群申请时立即通过 `sendChatJoinRequestWebApp` 弹出 Mini App；网页实时显示“正在审核 / 已通过 / 已拒绝”状态，仅在 AI 无法确定或出错/超时（且策略为 `pending`）时渲染 Cloudflare Turnstile。
3. **`post_join` 模式（`startapp` 直链）**：管理员在 `@BotFather` 配置好 Mini App URL 后，群内发送 `https://t.me/<bot>/<miniapp_short_name>?startapp=<token>`（未填 `miniapp_short_name` 时使用主 Mini App 链接 `https://t.me/<bot>?startapp=<token>`）。
4. **超时与重试**：在 `challenge_ttl` 内允许重试（默认最多 `max_attempts: 5` 次）；`on_timeout: reject`（默认）会自动拒绝入群申请或在 `post_join` 模式下踢出（**不会永久封禁**）。
5. **安全校验**：严格校验 Telegram `initData` 的 HMAC-SHA256 签名与 `auth_date` 时效、禁止重复参数、强绑定 `user.id`（及 Guard Bot `chat_join_request_query_id` / `start_param`）、服务端 `/siteverify` 校验 `hostname` 与 `action`、原子状态流转防重放并发绕过，并设置严格 CSP 与 `Referrer-Policy: no-referrer`。

详见 [docs/architecture.md](docs/architecture.md)。
