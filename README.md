# AI Captcha Bot

**简体中文** | [English](README.en.md)

基于 Go + [Telego](https://telego.pixelbox.dev/) v1 + 多模型 Decisions API（Gemini / OpenAI / TypeSafe Jev）的 Telegram 入群验证机器人。单次多模态调用即可对新成员的昵称、简介、关联频道和头像打分，自动放行、拒绝，或回退到网页人机验证。

## 特性

- **三种 Provider 协议**：`gemini`、`openai`、`jev`，支持多实例与自定义 `base_url`（如 OpenRouter）；Telegram 界面不暴露 Provider / 模型信息。
- **互斥验证模式**：`off` / `join_request`（审批入群申请）/ `post_join`（入群后先禁言再评估）。
- **多维度评分**：Spam、爬虫机器人、语言匹配、账号真实度、头像风险，支持群自定义规则。
- **二级缓存**：内存 + SQLite（纯 Go，零 CGO），`singleflight` 去重并发请求。
- **限流与临时封禁**：按 `(chat_id, user_id)` 限制尝试频率与 AI 评估次数，超限后临时封禁。
- **Web Captcha 回退**：AI 无法确定 / 报错 / 超时时，转为 Mini App + Cloudflare Turnstile 验证；也可关闭 AI 仅用 Web Captcha。
- **审计日志推送**：可按群组绑定日志群或频道，每条事件带 UUIDv7 编号。
- **管理面板**：斜杠命令 + Inline Keyboard，所有操作校验管理员权限。
- **界面多语言**：简体中文 / 繁體中文 / English，按用户 `language_code` 自动切换。

## 快速开始

**前置条件**：Go 1.26+；Bot Token（[@BotFather](https://t.me/BotFather)）；至少一个 AI Provider 凭据或 Turnstile 凭据（`ai.enabled` 与 `web_captcha.enabled` 至少开启一项）。

```bash
cp config.example.yaml config.yaml
cp .env.example .env       # 填写 TELEGRAM_BOT_TOKEN 与模型 API Key
make build
./bin/ai-captcha-bot -config config.yaml
```

自建 Bot API 服务器：设置 `telegram.api_url`（`BOT_TELEGRAM_API_URL`），留空使用官方地址。

### Docker Compose

[docker-compose.example.yaml](docker-compose.example.yaml) 默认只启动 Bot；`--profile local-api` 会额外启动同机 `aiogram/telegram-bot-api`（`--local` 模式），通过共享卷直接读取头像文件。

```bash
# 官方 Bot API
docker compose -f docker-compose.example.yaml up -d --build

# 同机本地 Bot API，需在 .env 中设置：
#   BOT_TELEGRAM_API_URL=http://telegram-bot-api:8081
#   BOT_TELEGRAM_LOCAL_FILE_DIR=/var/lib/telegram-bot-api
#   TELEGRAM_API_ID / TELEGRAM_API_HASH（https://my.telegram.org）
# Bot 之前用过官方 API 时，切换前需先调用一次 logOut。
docker compose -f docker-compose.example.yaml --profile local-api up -d --build
```

非 Docker 部署或挂载路径不同，用 `telegram.local_file_dir`（`BOT_TELEGRAM_LOCAL_FILE_DIR`）指定宿主机目录。

## Provider 配置

在 `ai.providers` 下配置命名实例，`ai.default_provider` 指定默认。必填 `type`、`model`、`api_key`；`base_url` 可选，覆盖完整 POST 端点。

| `type` | 默认端点 | 鉴权头 |
| :--- | :--- | :--- |
| `gemini` | `https://generativelanguage.googleapis.com/v1beta/decisions` | `x-goog-api-key` |
| `openai` | `https://api.openai.com/v1/decisions` | `Authorization: Bearer` |
| `jev` | `https://api.typesafe.ai/v1/systemone` | `Authorization: Bearer` |

- **OpenRouter**：`type: jev`，`base_url: https://openrouter.ai/api/v1/decisions`，填 OpenRouter 的模型名。
- **头像检测**使用 `jev` 时需 Jev 1.16+，程序不校验版本。
- **GIF 头像**自动转为压缩 JPEG（首帧、最长边 `640px`）。
- API Key 只存在于配置 / 环境变量，不写入数据库、日志或 Telegram 菜单。

## Bot 权限

| 模式 | 必需 | 建议 |
| :--- | :--- | :--- |
| `join_request` | Invite Users（处置策略为「封禁」时另需 Restrict Members） | Delete Messages、Restrict Members（限流临时封禁） |
| `post_join` | Restrict Members | Delete Messages |

切换模式时 Bot 会自检权限并提示缺失项。

## 管理员命令

| 命令 | 说明 |
| :--- | :--- |
| `/start` | 欢迎信息；深链 `cfg_<chat_id>` 在私聊打开群配置 |
| `/help` | 命令与权限说明 |
| `/settings` / `/config` | 打开配置面板 |
| `/mode [off\|join_request\|post_join]` | 查看 / 切换验证模式 |
| `/forcecaptcha [on\|off]` | 强制全部使用 Web Captcha（需开启 `web_captcha`） |
| `/setttl [时长\|default]` | 设置验证超时，`30s`～`24h`（需开启 `web_captcha`） |
| `/status` | 群配置、缓存、待审数量与近 24h 统计 |
| `/check [user_id]` | 回复消息或指定用户，试运行评分 |
| `/cache [stats\|clear [user_id]]` | 查看 / 清除缓存 |
| `/setlang [auto\|zh-hans\|zh-hant\|en]` | 设置 Bot 界面语言 |
| `/setrules <文本\|clear>` | 设置 / 清除群自定义审核规则 |
| `/setlogchannel [chat_id\|@username\|clear]` | 设置 / 清除审计日志目标 |

面板涵盖：验证模式、阈值预设与微调、评分维度、处置策略、允许的用户语言、缓存、验证超时、限流开关、界面语言。

## Web Captcha

启用 `web_captcha.enabled` 后，Bot 额外监听 `web_captcha.listen_addr`（默认 `:8081`），可直接终止 TLS，或置于反向代理之后（设置 `trust_proxy_headers: true`）。

- **触发**：`ai.enabled: false` 时全部入群触发；否则仅当 AI 结果为 `borderline` / `api_error` / `timeout` 且群策略为 `pending` 时触发。未开启 `web_captcha` 时，这些用户保持待审（`pending_verifications`）。
- **`join_request`**：需要验证时才私聊发送 WebApp 按钮；`guard_bot_mode: true` 时改为通过 `sendChatJoinRequestWebApp` 弹出 Mini App。AI 直接放行或拒绝时不打扰用户。
- **`post_join`**：用户入群后被禁言，群内显示验证按钮（`startapp` 直链，需在 @BotFather 配置 Mini App URL）；未开启 Web Captcha 时，改为仅管理员可操作的「通过 / 拒绝」按钮。除验证通过外，各结束路径都会清理残留的入群 / 退群 service message 与提示（需 Delete Messages 权限）。
- **超时与重试**：超时取 `web_captcha.challenge_ttl`，可按群用 `/setttl` 修改；最多 `max_attempts: 5` 次（跨重新申请累计）；`on_timeout: reject` 拒绝申请或踢出用户，不永久封禁。
- **安全**：校验 `initData` 签名与时效，绑定 `user.id`，服务端校验 Turnstile，原子状态流转防重放，严格 CSP。

详见 [docs/architecture.md](docs/architecture.md)。

## 限流与防刷

由 `rate_limit` 配置（默认开启），可在 `/settings` 按群开关（新群默认值：`defaults.rate_limit_enabled`），对两种模式均生效。

- **默认策略**：`window: 10m` 内最多 `max_attempts: 5` 次，第 6 次触发临时封禁；`cooldown: 20s`；被拒绝或超时后 `reject_cooldown: 5m`；窗口内最多 `max_ai_evaluations: 2` 次未命中缓存的 AI 评估。
- **缓存前置**：`user_group` 缓存键下命中缓存即跳过资料与头像采集，`post_join` 缓存放行时静默通过。
- **临时封禁**：超限后调用 `banChatMember`，时长 `ban_duration`（默认 `1h`），取值为 `0s`（仅本地拦截）或 `1m`～`365d`。普通小群（`chat_type=group`）不使用 `until_date`；`join_request` 缺少 Restrict Members 权限时降级为拒绝 + 本地拦截。

## 提示词

系统提示词、问题与评分标准位于 [prompts/decisions_prompt.json](prompts/decisions_prompt.json)，通过 `//go:embed` 编译进二进制；修改后重新构建，提示词指纹参与缓存键，旧缓存自动失效。

群自定义规则（`/setrules`）作为独立问题 `custom_rules_decision` 提交，AI 在 `approve` / `reject` / `no_match` 中选一：`approve` / `reject` 优先于内置规则（冲突时取 `reject`），`no_match` 沿用内置判定；未设置规则时无额外 Token 开销。

## 日志与审计

- **运行日志**：`log.level`（`debug` / `info` / `warn` / `error`）与 `log.format`（`text` / `json`）。`debug` 额外输出完整请求 / 响应与评分明细；密钥、Token、请求头与图片字节始终脱敏。
- **审计推送**：`/setlogchannel <chat_id|@username>` 为群组或频道绑定目标聊天（未设置则不推送；要求操作人是目标聊天管理员、Bot 有发消息权限）。内容包含成员验证结果、拒绝原因、人机验证终态、限流拦截与管理员手动操作，AI 分数折叠展示，每条带 `event_id`（UUIDv7）；不含 Provider、模型或数据库主键。

## 离线评测

[scripts/eval_benchmark.py](scripts/eval_benchmark.py) 复用 Go 端的提示词、请求构造与策略判定，评测单个账号或标注数据集，输出各维度分数、判定，以及 Accuracy / Precision / Recall / F1 / 混淆矩阵。仅依赖 Python 3 标准库（GIF 头像转换按需使用 `Pillow`）。

```bash
# 无凭据干跑
python3 scripts/eval_benchmark.py --input scripts/datasets/sample_dataset.json --dry-run

# 批量评测并导出报告
export GEMINI_API_KEY=your-key
python3 scripts/eval_benchmark.py --provider gemini --model gemini-decision-2 \
  --input scripts/datasets/sample_dataset.json --output reports/bench.json

# 单条内联 JSON
python3 scripts/eval_benchmark.py --provider jev --model jev-1.16.0 \
  --json '{"user_id":1,"first_name":"Alice","is_spam":false}' --allowed-languages zh,en
```

- **凭据**：`--model` 或 `AI_MODEL`；`AI_API_KEY` 或 `GEMINI_API_KEY` / `OPENAI_API_KEY` / `JEV_API_KEY` / `TYPESAFE_API_KEY`；可选 `AI_BASE_URL`。未指定 `--provider` 时按已设置的 Key 推断。
- **头像（可选）**：`profile` 中用 `avatar_path`、`avatar_base64`（含 Data URI）或 `avatar`，上限 `2MB`，报告中的 Base64 已脱敏。

## 开发

```bash
go vet ./...
go test -v -race ./...
CGO_ENABLED=0 go build -o bin/ai-captcha-bot ./cmd/bot
pytest -v scripts/test_eval_benchmark.py   # 评测脚本
```

贡献者与 AI 编码助手请参阅 [AGENTS.md](AGENTS.md)。
