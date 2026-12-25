# AI Captcha Bot

**简体中文** | [English](README.en.md)

基于 Go + [Telego](https://telego.pixelbox.dev/) v1 + 多模型 Decisions API（Gemini / OpenAI / TypeSafe Jev）的 Telegram 智能入群验证机器人。通过单次多模态决策，对新成员的昵称、用户名、简介、关联频道、商业资料和头像进行多维度打分，并自动放行、拒绝或回退到网页人机验证。

## 特性

- **三种 Provider 协议**：`gemini`、`openai`、`jev`，支持多个命名实例与自定义 `base_url`（如 OpenRouter）。Telegram 界面不会暴露 Provider / 模型信息。
- **互斥验证模式**：`off` / `join_request`（审批入群申请；选择 `ban` 时拒绝并封禁，出错/超时除外）/ `post_join`（入群后先禁言，评估后解禁或 `kick` / `ban` / `mute`）。
- **多维度评分**：Spam、爬虫机器人、语言匹配、账号真实度、头像风险，外加可选的群自定义规则，并给出综合风险档位。
- **二级缓存**：内存 + SQLite（纯 Go，零 CGO），`singleflight` 去重并发请求；`user_group` 模式下查缓存前置，命中时跳过资料与头像采集。
- **限流与临时封禁**：按 `(chat_id, user_id)` 保护 `join_request` 与 `post_join` 双模式，支持冷却、拒后退避、未命中缓存 AI 评估次数上限、并发去重锁，以及超限后调用 Telegram `banChatMember(until_date)` 临时封禁。
- **Web Captcha 回退**：AI 无法确定 / 报错 / 超时时，转为 Telegram Mini App + Cloudflare Turnstile 验证；也可关闭 AI，仅使用 Web Captcha。
- **管理面板**：斜杠命令 + Inline Keyboard 菜单，所有操作校验管理员权限。
- **审计日志推送**：可选通过 `/setlogchannel` 将验证、限流与管理员手动处理记录精简推送到专用群组或频道（无全局默认值、不提供按钮面板），AI 分数使用折叠引用块展示，每条事件带唯一 UUIDv7 编号。
- **界面多语言**：简体中文 / 繁體中文 / English，按用户 `language_code` 自动切换。

## 快速开始

**前置条件**：Go 1.26+；Telegram Bot Token（[@BotFather](https://t.me/BotFather)）；至少一个 AI Provider 凭据，或 Cloudflare Turnstile 凭据（`ai.enabled` 与 `web_captcha.enabled` 至少开启一项）。

```bash
cp config.example.yaml config.yaml
cp .env.example .env       # 填写 TELEGRAM_BOT_TOKEN 与模型 API Key
make build
./bin/ai-captcha-bot -config config.yaml
```

可通过 `telegram.api_url`（`BOT_TELEGRAM_API_URL`）指定自建 Bot API 服务器，留空使用官方地址。

### Docker Compose

[docker-compose.example.yaml](docker-compose.example.yaml) 默认只启动 Bot；加上 `--profile local-api` 会同时启动同机 `aiogram/telegram-bot-api`（`--local` 模式），并通过共享卷直接读取头像文件。

```bash
# 官方 Bot API
docker compose -f docker-compose.example.yaml up -d --build

# 同机本地 Bot API，需在 .env 中设置：
#   BOT_TELEGRAM_API_URL=http://telegram-bot-api:8081
#   BOT_TELEGRAM_LOCAL_FILE_DIR=/var/lib/telegram-bot-api
#   TELEGRAM_API_ID / TELEGRAM_API_HASH（从 https://my.telegram.org 获取）
# 若该 Bot 之前用过官方 API，切换前需先调用一次 logOut。
docker compose -f docker-compose.example.yaml --profile local-api up -d --build
```

非 Docker 部署或挂载目录不同，可用 `telegram.local_file_dir`（`BOT_TELEGRAM_LOCAL_FILE_DIR`）指定宿主机路径，程序会自动重映射并防止路径逃逸。

## Provider 配置

在 `ai.providers` 下配置多个命名实例，用 `ai.default_provider` 指定默认。每项必填 `type`、`model`（无内置默认）、`api_key`；`base_url` 可选，用于覆盖完整 POST 端点。

| `type` | 默认端点 | 鉴权头 |
| :--- | :--- | :--- |
| `gemini` | `https://generativelanguage.googleapis.com/v1beta/decisions` | `x-goog-api-key` |
| `openai` | `https://api.openai.com/v1/decisions` | `Authorization: Bearer` |
| `jev` | `https://api.typesafe.ai/v1/systemone` | `Authorization: Bearer`（含图片时附加 `TypeSafe-Danger-Zone-Images: true`） |

- **OpenRouter**：使用 `type: jev`，`base_url: https://openrouter.ai/api/v1/decisions`，并填入 OpenRouter 的模型名。
- **Jev 图像输入**需要 Jev 1.16+，程序不校验版本。
- **GIF 头像**会自动取首帧、白底合成、限制最长边 `640px` 并转为压缩 JPEG。
- API Key 仅存在于配置 / 环境变量中，不会写入 SQLite、日志或 Telegram 菜单。

## Bot 权限

| 模式 | 必需权限 | 建议权限 |
| :--- | :--- | :--- |
| `join_request` | Invite Users（群组启用「封禁」时另需 Restrict Members） | Delete Messages、Restrict Members（可选，用于触发限流后临时封禁） |
| `post_join` | Restrict Members | Delete Messages |

切换模式时 Bot 会自动自检权限并提示缺失项。

## 管理员命令

| 命令 | 说明 |
| :--- | :--- |
| `/start` | 欢迎信息；深链 `cfg_<chat_id>` 在私聊中打开群配置面板 |
| `/help` | 命令与权限说明 |
| `/settings` / `/config` | 打开交互式配置面板 |
| `/mode [off\|join_request\|post_join]` | 查看 / 切换验证模式 |
| `/forcecaptcha [on\|off]` | 强制全部使用 Web Captcha（需开启 `web_captcha`） |
| `/setttl [时长\|default]` | 设置验证超时，范围 `30s`～`24h`（需开启 `web_captcha`） |
| `/status` | 查看群配置、缓存统计、待审数量与近 24h 统计 |
| `/check [user_id]` | 回复消息或指定用户试运行评分 |
| `/cache [stats\|clear [user_id]]` | 查看 / 清除缓存 |
| `/setlang [auto\|zh-hans\|zh-hant\|en]` | 设置 Bot 界面语言 |
| `/setrules <文本\|clear>` | 设置 / 清除群自定义审核规则 |
| `/setlogchannel [chat_id\|@username\|clear]` | 设置 / 清空审计日志目标群组或频道（无按钮面板、无全局默认） |

配置面板涵盖：验证模式、阈值预设（宽松 / 标准 / 严格）与微调、评分维度开关、处置策略（拒绝动作、待定策略、异常策略）、允许的用户语言、缓存、验证超时、限流保护开关和界面语言。

## Web Captcha

开启 `web_captcha.enabled` 后，Bot 会独立监听 `web_captcha.listen_addr`（默认 `:8081`），可直接终止 TLS，或置于反向代理之后（需设置 `trust_proxy_headers: true`）。

- **触发条件**：`ai.enabled: false` 时所有入群均走 Web Captcha；否则仅在 AI 判定为 `borderline` / `api_error` / `timeout` 且群策略为 `pending` 时触发。未开启 `web_captcha` 时，这类用户保持待审并持久化到 `pending_verifications`。
- **`join_request`**：仅在需要人机验证时触发验证界面——非 Guard Mode 仅在需人机验证时私聊发送 WebApp 按钮，`guard_bot_mode: true` 时仅在需人机验证时通过 `sendChatJoinRequestWebApp` 弹出 Mini App；AI 直接放行或直接拒绝时均不弹窗也不发私聊。
- **`post_join`**：用户入群后先禁言并在群内展示提示消息；开启 Web Captcha 且等待用户验证时仅展示用户验证按钮（`startapp` 直链，需在 @BotFather 配置 Mini App URL），未开启 Web Captcha（或降级人工待审）时底部提供仅供管理员操作的「通过 / 拒绝」并排按钮。除非最终验证通过，任何拒绝、超时、手动封禁或未通过即退群的结束路径都会自动清理群内残留的入群 / 退群 service message 与验证提示（需授予 Bot Delete Messages 权限）。
- **超时与重试**：超时时间取自 `web_captcha.challenge_ttl`，可按群通过 `/setttl` 或面板修改；默认最多 `max_attempts: 5` 次（同一待审记录跨重新申请保留失败次数）；`on_timeout: reject` 会拒绝申请或踢出用户，不会永久封禁。
- **安全**：校验 `initData` 签名与时效、绑定 `user.id`、服务端校验 Turnstile、原子状态流转防重放，并设置严格 CSP。

详见 [docs/architecture.md](docs/architecture.md)。

## 限流与防刷

通过 `config.yaml` 中的 `rate_limit` 配置全局参数（默认开启），并可在 `/settings` 面板（验证超时按钮右侧）按群/频道独立开启或关闭（默认开启，可通过 `defaults.rate_limit_enabled` 调整新群默认值），同时覆盖 `join_request` 与 `post_join` 两种模式：

- **默认策略**：`window: 10m` 内最多 `max_attempts: 5` 次尝试（第 6 次触发临时封禁）；相邻尝试冷却 `cooldown: 20s`；被拒绝或验证超时后冷却 `reject_cooldown: 5m`；窗口内最多 `max_ai_evaluations: 2` 次未命中缓存的 AI 评估（防止 `profile_aware` 改资料薅 Token）。
- **缓存前置与并发锁**：`user_group` 模式下命中缓存时直接跳过 Telegram 资料与头像采集 API（`post_join` 缓存放行直接静默通过，不刷禁言/解禁消息）；并发重复更新按 `(chat_id, user_id)` 非阻塞去重，待审状态变更使用引用计数锁防竞态与内存泄漏。
- **临时封禁安全边界**：超限默认调用 `banChatMember` 临时封禁 `ban_duration: 1h`。为避免 Telegram 将 `until_date <= 30s` 或 `> 366d` 视为永久封禁，配置校验限定为 `0s`（关闭 Telegram 封禁、仅保留本地拦截窗口）或 `1m`～`365d`；普通小群（`chat_type=group`）绝不调用带 `until_date` 的封禁；`join_request` 模式下缺少 Restrict Members 权限时自动降级为快速拒绝 + 本地拦截窗口。

## 提示词

系统提示词、问题与评分标准位于 [prompts/decisions_prompt.json](prompts/decisions_prompt.json)，通过 `//go:embed` 编译进二进制。修改后重新构建即可；提示词指纹会参与缓存键，旧缓存自动失效。群自定义规则（`/setrules`）仅注入独立问题 `custom_rules_decision`（不写入共享状态），由 AI 在 `approve` / `reject` / `no_match` 中三选一：命中 `approve` 或 `reject` 时直接优先于内置规则生效（规则冲突时优先 `reject`），`no_match`（未命中）时沿用内置规则判定；未设置时无额外 Token 开销。

## 日志

通过 `log.level`（`debug` / `info` / `warn` / `error`）与 `log.format`（`text` / `json`）配置。`info` 输出事件、AI 耗时与 Token、评估结论和管理变更；`debug` 额外输出完整请求 / 响应 JSON、用户资料、评分明细与缓存命中。密钥、Token、请求头与图片字节均自动脱敏。

每个群组或频道也可通过 `/setlogchannel <chat_id|@username>` 单独绑定审计日志目标聊天（未设置则不推送；`/setlogchannel clear` 清空；绑定时要求操作人同时是目标聊天管理员且机器人具有发消息/发布消息权限）。推送内容精简，不包含 Provider、模型、Token、耗时或数据库数字主键，验证被拒绝时会直接展示触发拦截的原因与指标，AI 评分默认使用 Telegram 可折叠引用块 `<blockquote expandable>` 展示，并附带 `audit_logs.event_id`（UUIDv7）。推送范围覆盖成员验证结果、人机验证终态/超时、限流拦截（临时封禁与 AI 评估超限）以及管理员手动操作（`post_join` 审核按钮、原生审批/封禁/解禁与手动拉人跳过验证）。

## 离线评测

[scripts/eval_benchmark.py](scripts/eval_benchmark.py) 复用 Go 端的提示词、请求构造与策略判定，用于评测单个账号或标注数据集，输出各维度分数、判定结果以及准确率 / Precision / Recall / F1 / 混淆矩阵。仅依赖 Python 3 标准库（GIF 头像转换按需使用 `Pillow`）。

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

- **凭据**：`--model` 或 `AI_MODEL`；`AI_API_KEY` 或 `GEMINI_API_KEY` / `OPENAI_API_KEY` / `JEV_API_KEY` / `TYPESAFE_API_KEY`；可选 `AI_BASE_URL`（或各 Provider 专属变量）。未指定 `--provider` 时按已设置的 Key 自动识别。
- **头像（可选）**：`profile` 中可用 `avatar_path`（相对路径相对于数据文件目录）、`avatar_base64`（含 Data URI）或 `avatar` 简写字段，体积上限 `2MB`；报告中的 Base64 会被脱敏。
- **脚本测试**：`pytest -v scripts/test_eval_benchmark.py`

## 开发

```bash
go vet ./...
go test -v -race ./...
CGO_ENABLED=0 go build -o bin/ai-captcha-bot ./cmd/bot
```

贡献者与 AI 编码助手请参阅 [AGENTS.md](AGENTS.md)。
