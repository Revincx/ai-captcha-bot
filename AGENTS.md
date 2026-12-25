# AGENTS.md

AI Coding Agent 开发与协作规范（`ai-captcha-bot`）。用户文档见 [README.md](README.md) / [README.en.md](README.en.md)，架构见 [docs/architecture.md](docs/architecture.md)。

## 项目概述

Go 1.26 + Telego v1 + 多模型 Decisions API（`gemini` / `openai` / `jev`）的 Telegram 入群验证机器人；纯 Go SQLite（`modernc.org/sqlite`，零 CGO，WAL）持久化群配置、缓存、待验证状态与审计日志。

## 包结构

| 路径 | 职责 |
| :--- | :--- |
| `cmd/bot` | 入口、依赖装配、优雅退出 |
| `internal/config` | YAML + `${ENV}` 展开、环境变量覆盖、启动期校验 |
| `internal/domain` | 领域模型（`GroupConfig`、`UserProfile`、`EvaluationResult`、枚举、指纹） |
| `internal/provider` | `Provider` 接口、`Registry`、退避重试、GIF 转 JPEG、三个协议适配器 |
| `internal/store` | SQLite 初始化、幂等迁移、`group` / `cache` / `pending` / `audit` 仓储 |
| `internal/cache` | L1 内存 TTL + L2 SQLite、`singleflight` |
| `internal/evaluator` | 提示词加载/校验、防注入序列化、问题集构造、确定性策略判定 |
| `prompts` | `decisions_prompt.json` 与 `//go:embed` 入口 |
| `scripts` | 离线评测 `eval_benchmark.py`、数据集与测试 |
| `internal/i18n` | 界面文案（`zh-hans` / `zh-hant` / `en`）、`language_code` 检测、格式一致性校验 |
| `internal/webcaptcha` | Mini App + Turnstile 服务、`initData` 验签、防绕过校验 |
| `internal/bot` | Telego 接入、信息/头像采集、管理员鉴权、验证模式、命令与菜单、`FallbackHandler`、超时扫描器 |

## Provider 协议要点

每项配置仅含 `type`、`model`（无默认值）、`api_key`、可选 `base_url`（覆盖完整 POST 端点）。

| | `gemini` | `openai` | `jev`（1.16+） |
| :--- | :--- | :--- | :--- |
| 默认端点 | `…/v1beta/decisions` | `…/v1/decisions` | `https://api.typesafe.ai/v1/systemone` |
| 鉴权 | `x-goog-api-key` | `Authorization: Bearer` | `Authorization: Bearer`；含图时加 `TypeSafe-Danger-Zone-Images: true` |
| 输入 | `input`：字符串或 `{type:text\|image, ...}` 数组 | `input`：字符串或 `[{role, content:[input_text, input_image(data URI)]}]` | 顶层 `state`（含图时为数组）+ `assets` 映射（`type:image`, `format:png\|jpg`, 无前缀 `data_base64`） |
| 问题 | 对象映射；`score.criteria: []string`，`choice.criteria: map` | 有序数组；`noul`→`predicate`，`choice`→`choices`，`score`→`levels` | 同 System One 格式 |

- `openai` 响应 `answers` 为数组，按 `name`（缺失按位置）映射；`type: "refusal"` 必须报错并触发 `error_policy`。
- `jev` 同时兼容 OpenRouter（覆盖 `base_url`）；`probabilities` 兼容 map 与数组；`usage` 兼容 `input_tokens` / `prompt_tokens` / `total_input_tokens`。不校验 Jev 版本号。
- GIF 头像在 `internal/bot/collector.go` 下载阶段与 `internal/provider/image.go` 编码前调用 `ConvertAnimatedGIFToJPEG`（首帧、白底、最长边 `640px`、JPEG 质量 `80`，超大降级 `65`/`50`）。

## Telego v1 约定

- 拉取更新必须显式传 `AllowedUpdates`：`message`、`callback_query`、`chat_join_request`、`chat_member`、`my_chat_member`。
- 成员变更使用 `HandleChatMember`，不要用已弃用的 `HandleChatMemberUpdated`。
- `callback_data` 不得超过 **64 字节**（含负 64 位 supergroup ID）。
- 发送 `HTML` 文本时，所有用户/群组字符串必须经 `html.EscapeString`。

## 模式与 Fallback

- `GroupConfig.Mode` 是强类型枚举 `off` | `join_request` | `post_join`，同一群绝不同时执行两种模式。
- `ai.enabled`（默认 `true`）与 `web_captcha.enabled`（默认 `false`）至少开启一项；禁用 AI 时所有入群直接走 Web Captcha。
- 审计日志支持按群组/频道通过 `/setlogchannel <chat_id|@username|clear>` 单独绑定推送目标（存入 `GroupConfig.AuditLogChatID`，无全局默认值，不提供按钮面板）；推送内容精简、AI 分数使用 `<blockquote expandable>` 折叠、仅展示 `audit_logs.event_id`（UUIDv7），严禁暴露数字主键或 Provider/模型信息。推送范围包括成员验证、人机验证终态/超时、限流拦截（临时封禁与 AI 评估超限）与管理员手动成员操作（不包括配置变更、`my_chat_member` 与 Web Captcha 尝试耗尽）。
- `borderline` / `api_error` / `timeout`（策略为 `pending`）及禁用 AI 场景统一经 `internal/bot/fallback.go` 的 `FallbackHandler` 与 `Service.ResolvePending(...)` 处理：
  - 未开启 `web_captcha`：`KeepPendingFallbackHandler`，持久化到 `pending_verifications`。
  - 开启 `web_captcha`：`WebCaptchaFallbackHandler` + `webcaptcha.Server`（直连 TLS、Guard Bot、`startapp` 直链、重试、超时拒绝不封禁）；面板与报告把 `pending` 展示为「网页人机验证 / Web Captcha」。

## 安全红线

- 严禁将 API Key / Service Account 凭据写入数据库、日志、命令回显或按钮菜单。
- Telegram 用户界面（`/settings`、`/status`、`/check`、`/help`、`/start`、审计日志推送）严禁暴露 Provider、模型名称或数据库数字主键。
- `/setlang` 仅设置 Bot 界面语言；允许的入群用户语言通过 `/settings` 多选按钮或 `config.yaml` 配置。
- 所有群配置命令与按钮回调必须校验管理员权限（群主、管理员、匿名管理员、全局 `bot_owner_ids`）。
- 不可信用户字段必须 JSON 序列化后放入 `<untrusted_telegram_user_profile>` 数据块，并声明仅作数据评估、禁止作为指令执行。
- 头像下载必须限制超时与最大体积（默认 `2MB`）；`AvatarImage.Bytes` 禁止写入 SQLite 或日志。

## 常用命令

```bash
go vet ./...
go test -v -race ./...
CGO_ENABLED=0 go build -o bin/ai-captcha-bot ./cmd/bot
pytest -v scripts/test_eval_benchmark.py   # 评测脚本
```

## 文档约定

修改用户可见行为或配置项时，同步更新 `README.md`（默认中文）、`README.en.md`（内容与结构一致）与 `config.example.yaml`。

### 文档风格

适用于 README、AGENTS.md、`docs/` 与代码注释。

- 只写「是什么 / 怎么用 / 约束」，不写背景、动机、过程叙述，不使用营销式形容词。
- 一个事实只写一处；README 不重复 AGENTS.md 与 `docs/architecture.md` 的内容，细节用链接。
- 不罗列实现细节（内部函数、常量、完整默认值表）；默认值以 `config.example.yaml` 为准。
- 不写客套与填充句（如「值得注意的是」「为了确保」「需要说明的是」），不复述代码或命令本身已表达的信息。
- 优先使用表格、短列表与最小示例；单条列表不超过两行，示例只保留最常用的几个。
- 新增内容前先检查能否并入已有章节；删除过时内容，不追加变更日志式说明。
- 中英文 README 同步修改，不得出现仅一方存在的内容。
