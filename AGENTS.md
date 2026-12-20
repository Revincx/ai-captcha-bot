# AGENTS.md

AI Coding Agent 开发与协作规范（`ai-captcha-bot`）。

## 项目概述

基于 **Go (1.26) + Telego (v1) + Gemini Decisions 2 API** 的 Telegram 入群验证机器人，采用纯 Go 嵌入式 **SQLite**（`modernc.org/sqlite`，零 CGO，WAL 模式）持久化群配置、二级缓存、待验证状态与审计日志。

## 包结构与职责边界

| 路径 | 职责 |
| :--- | :--- |
| `cmd/bot` | 进程入口、依赖装配、优雅退出 |
| `internal/config` | YAML + `${ENV}` 展开、环境变量覆盖与启动期校验 |
| `internal/domain` | 核心领域模型（`GroupConfig`、`UserProfile`、`EvaluationResult`、枚举与指纹） |
| `internal/provider` | 统一 `Provider` 接口、命名 `Registry`、退避重试与 3 个 Provider 适配器 |
| `internal/store` | SQLite 初始化、幂等 DDL 迁移、`group` / `cache` / `pending` / `audit` 仓储 |
| `internal/cache` | L1 内存 TTL Map + L2 SQLite 二级缓存、`singleflight` 并发防击穿 |
| `internal/evaluator` | 嵌入式提示词 JSON 加载/校验、防 Prompt Injection 序列化、Gemini Decision 2 多维度问题集构造、确定性策略判定 |
| `prompts` | 独立结构化提示词配置 `decisions_prompt.json` 及 `//go:embed` 嵌入入口 `embed.go` |
| `scripts` | 离线评分与准确率评测 Python 脚本 `eval_benchmark.py`、标注示例数据集与自动化测试 |
| `internal/i18n` | Bot 用户交互文案国际化（`zh-hans` / `zh-hant` / `en`）、Telegram `language_code` 自动检测与格式一致性校验 |
| `internal/webcaptcha` | 可选 Telegram Mini App + Cloudflare Turnstile 服务端人机验证 HTTP/TLS 服务、`initData` 验签、防绕过校验与嵌入式页面 |
| `internal/bot` | Telego v1 接入、全量信息与头像采集、管理员鉴权、双互斥模式执行、命令与按钮菜单、`FallbackHandler` / Guard Bot 与超时扫描器 |

## 三大 Provider 协议差异备忘

1. **AI Studio (`aistudio`)**
   - 默认端点：`POST https://generativelanguage.googleapis.com/v1beta/decisions`
   - 鉴权头：`x-goog-api-key: <api_key>`
   - 默认模型：`gemini-decision-2`
   - 上下文与问题：`input`（文本字符串，或多模态数组 `{"type":"text","text":"..."}` / `{"type":"image","mime_type":"...","data":"<base64>"}`）；`score` 使用 `criteria: []string`，`choice` 使用 `criteria: map[string]string`。
2. **GCP Agent Platform (`gcp_agent_platform`)**
   - 默认端点：
     - `global`：`https://aiplatform.googleapis.com/v1beta1/projects/{project_id}/locations/global/decisions`
     - 区域化：`https://{location}-aiplatform.googleapis.com/v1beta1/projects/{project_id}/locations/{location}/decisions`
   - 鉴权优先级：`credentials_json` → `credentials_file` → `access_token` → `api_key` → 默认 ADC（`golang.org/x/oauth2/google`）；`project_id` 非空时附加 `X-Goog-User-Project`。
   - 协议体与 AI Studio 复用 `google_common.go`。
3. **OpenRouter (`openrouter`)**
   - 默认端点：`POST https://openrouter.ai/api/v1/decisions`
   - 鉴权头：`Authorization: Bearer <api_key>`（可选 `HTTP-Referer`、`X-Title`）
   - 默认模型：`google/gemini-decision-2`
   - **关键差异**：
     - 顶层上下文使用 **`state`**（而非 `input`）。
     - 多模态时 `state` 为顶层数组：**文本项为纯 JSON 字符串**，图片项为 `{"type":"image_url","image_url":{"url":"data:<mime>;base64,<b64>"}}`。
     - 响应 `probabilities` 同时兼容 `map[string]float64` 与 `[]struct{Value string; Probability float64}`。
     - 响应 `usage` 同时兼容 `prompt_tokens` / `input_tokens` / `total_input_tokens`。

## Telego v1 关键约定

- 拉取更新时必须显式传入 `AllowedUpdates`：`message`、`callback_query`、`chat_join_request`、`chat_member`、`my_chat_member`（Telegram 默认不推送 `chat_member`）。
- 成员变更统一使用 `HandleChatMember`（避免已弃用的 `HandleChatMemberUpdated`）。
- Inline Keyboard 的 `callback_data` 必须严格控制在 **64 字节**以内（包含负 64 位 supergroup ID）。
- 所有发送给 Telegram 的 `HTML` 文本必须使用 `html.EscapeString` 转义用户/群组不可信字符串。

## 双互斥模式与 Web Captcha / Fallback 机制

- `GroupConfig.Mode` 为单一强类型枚举：`off` | `join_request` | `post_join`，同一群绝不允许同时执行两种验证模式。
- `ai.enabled`（默认 `true`）与 `web_captcha.enabled`（默认 `false`）至少需开启一项；禁用 AI 时所有入群直接走 Web Captcha。
- 本版本**不包含日志群与人工审核机制**（无 `/setlog`、无 `LogChatID`、无人工审批按钮）。
- 对于 **难以确定 (`borderline`) / AI 报错 (`api_error`) / AI 超时 (`timeout`)**（策略为 `pending`）或禁用 AI 直连场景，统一通过 `internal/bot/fallback.go` 的 `FallbackHandler` 与 `Service.ResolvePending(...)` 处理：
  - 未开启 `web_captcha` 时使用 `KeepPendingFallbackHandler` 保持待审并持久化到 `pending_verifications`。
  - 开启 `web_captcha` 时使用 `WebCaptchaFallbackHandler` + `internal/webcaptcha.Server`（支持直连 TLS、Guard Bot 模式、`post_join` `startapp` 直链、重试与超时自动拒绝不封禁），同时 Bot 面板与报告将 `pending` 策略动态展示为「网页人机验证 / Web Captcha」。

## 安全红线

- 严禁将 API Key / Service Account 凭据写入数据库、日志、命令回显或 Telegram 按钮菜单。
- **Telegram 用户界面严禁暴露 AI Provider 或模型名称**（`/settings`、`/status`、`/check`、`/help`、`/start` 均不包含 Provider / Model 配置或展示）。
- `/setlang` 仅用于设置 **Bot 界面文案语言**（`auto` / `zh-hans` / `zh-hant` / `en`）；允许的入群用户语言列表通过 `/settings` 内多选按钮或 `config.yaml` 配置。
- 所有群配置命令和按钮回调均必须校验操作者群管理员权限（兼容群主、管理员、匿名管理员及全局 `bot_owner_ids`）。
- 所有不可信用户字段必须经过 JSON 序列化后放入 `<untrusted_telegram_user_profile>` 数据块，并声明仅作数据评估、禁止作为指令执行（防 Prompt Injection）。
- 头像下载必须限制超时与最大体积（默认 `2MB`），且 `AvatarImage.Bytes` 禁止序列化进 SQLite 或日志。

## 常用命令

```bash
go vet ./...
go test -v -race ./...
CGO_ENABLED=0 go build -o bin/ai-captcha-bot ./cmd/bot
```
