# AGENTS.md

AI Coding Agent 开发与协作规范（`ai-captcha-bot`）。

## 项目概述

基于 **Go (1.26) + Telego (v1) + 多模型 Decisions API（`gemini` / `openai` / `jev`）** 的 Telegram 入群验证机器人，采用纯 Go 嵌入式 **SQLite**（`modernc.org/sqlite`，零 CGO，WAL 模式）持久化群配置、二级缓存、待验证状态与审计日志。

## 包结构与职责边界

| 路径 | 职责 |
| :--- | :--- |
| `cmd/bot` | 进程入口、依赖装配、优雅退出 |
| `internal/config` | YAML + `${ENV}` 展开、环境变量覆盖与启动期校验 |
| `internal/domain` | 核心领域模型（`GroupConfig`、`UserProfile`、`EvaluationResult`、枚举与指纹） |
| `internal/provider` | 统一 `Provider` 接口、命名 `Registry`、退避重试、GIF 动图转压缩 JPEG 及 3 个平台无关协议适配器（`gemini` / `openai` / `jev`） |
| `internal/store` | SQLite 初始化、幂等 DDL 迁移、`group` / `cache` / `pending` / `audit` 仓储 |
| `internal/cache` | L1 内存 TTL Map + L2 SQLite 二级缓存、`singleflight` 并发防击穿 |
| `internal/evaluator` | 嵌入式提示词 JSON 加载/校验、防 Prompt Injection 序列化、Gemini Decision 2 多维度问题集构造、确定性策略判定 |
| `prompts` | 独立结构化提示词配置 `decisions_prompt.json` 及 `//go:embed` 嵌入入口 `embed.go` |
| `scripts` | 离线评分与准确率评测 Python 脚本 `eval_benchmark.py`、标注示例数据集与自动化测试 |
| `internal/i18n` | Bot 用户交互文案国际化（`zh-hans` / `zh-hant` / `en`）、Telegram `language_code` 自动检测与格式一致性校验 |
| `internal/webcaptcha` | 可选 Telegram Mini App + Cloudflare Turnstile 服务端人机验证 HTTP/TLS 服务、`initData` 验签、防绕过校验与嵌入式页面 |
| `internal/bot` | Telego v1 接入、全量信息与头像采集、管理员鉴权、双互斥模式执行、命令与按钮菜单、`FallbackHandler` / Guard Bot 与超时扫描器 |

## 三大平台无关 Provider 协议备忘

新架构与平台解耦，每项配置统一仅包含 `type`（必填）、`model`（必填，无内置默认模型）、`api_key`（必填）与 `base_url`（可选，覆盖完整 POST 端点 URL）。

1. **Gemini (`gemini`)**
   - 默认端点：`POST https://generativelanguage.googleapis.com/v1beta/decisions`
   - 鉴权头：`x-goog-api-key: <api_key>`
   - 上下文与问题：`input`（文本字符串，或多模态数组 `{"type":"text","text":"..."}` / `{"type":"image","mime_type":"...","data":"<base64>"}`）；`questions` 为对象映射，`score` 使用 `criteria: []string`，`choice` 使用 `criteria: map[string]string`。
2. **OpenAI (`openai`)**
   - 默认端点：`POST https://api.openai.com/v1/decisions`
   - 鉴权头：`Authorization: Bearer <api_key>`
   - 上下文与问题：`input`（文本字符串，或多模态消息数组 `[{"role":"user","content":[{"type":"input_text",...},{"type":"input_image","image_url":"data:<mime>;base64,<b64>"}]}]`）；`questions` 为有序数组（`noul`→`predicate`、`choice`→`choices: [{value, description}]`、`score`→`levels: [{label, description}]`）。
   - 响应 `answers` 为数组，按 `name`（缺失时按位置）映射回统一 `map[string]Answer`；遇到 `type: "refusal"` 显式报错触发 `error_policy`。
3. **TypeSafe Jev 1.16+ (`jev`)**
   - 默认端点：`POST https://api.typesafe.ai/v1/systemone`
   - 鉴权头：`Authorization: Bearer <api_key>`；包含图片资产时自动附加 `TypeSafe-Danger-Zone-Images: true`。
   - **关键差异**：
     - 顶层上下文使用 **`state`**（纯文本为字符串；含图片时为顶层数组 `["<text>", "__tg_avatar_img_0__"]`），图片放在顶层 **`assets`** 映射中（`type: "image"`, `format: "png" | "jpg"`, 无 `data:` 前缀的纯 `data_base64`）。
     - 该格式同时原生兼容 OpenRouter Decisions API（只需将 `base_url` 覆盖为 `https://openrouter.ai/api/v1/decisions` 并填入 OpenRouter 模型名）。
     - 代码不做 Jev 版本号校验，由配置编写者自行保证支持图像输入（Jev 1.16+）。
     - 响应 `probabilities` 同时兼容 `map[string]float64` 与 `[]struct{Value/Key, Probability}`；`usage` 兼容 `input_tokens` / `prompt_tokens` / `total_input_tokens` 及 nullable 字段。

## 动态头像转换

- Telegram 用户头像若为 GIF 动图，会在 `internal/bot/collector.go` 下载阶段与 `internal/provider/image.go` 编码前复用 `ConvertAnimatedGIFToJPEG`：提取首帧、白底合成透明通道、按 `640px` 上限等比缩放并编码为压缩 JPEG（默认质量 `80`，超大时降级 `65`/`50`）。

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
