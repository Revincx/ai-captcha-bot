# AI Captcha Bot

基于 **Go + [Telego](https://telego.pixelbox.dev/) (v1) + 多模型 Decisions API（Gemini Decisions 2 / OpenAI Decisions / TypeSafe Jev 1.16+）** 的 Telegram 智能入群验证机器人。利用单次前向多模态决策能力，对加群用户的昵称、用户名、简介、关联频道、商业资料及头像图片进行多维度打分与自动化判定。

## 核心特性

- **平台无关多协议 Provider（仅服务端）**：统一抽象层，支持 **`gemini`**、**`openai`**、**`jev`（Jev 1.16+）** 三种标准协议类型。每项仅需填入 `type`、`model`（必填，无内置默认模型）和 `api_key`，可选覆盖 `base_url`（例如接入 OpenRouter 或兼容网关）。支持命名多实例配置，不在 Telegram 界面暴露 Provider / 模型信息。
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
- **可选 Web Captcha 回退与直连验证**：针对 AI 难以确定（`borderline`）、报错（`api_error`）与超时（`timeout`）场景，开启 `web_captcha` 后自动转为 **Telegram Mini App + Cloudflare Turnstile** 服务端人机验证（支持 Guard Bot 即时弹窗、`post_join` `startapp` 直链、直连 TLS 与超时自动拒绝不封禁）；也可关闭 `ai.enabled` 纯 Web Captcha 运行（二者至少开启其一）；未开启 `web_captcha` 时默认保留待审并持久化到 `pending_verifications`。
- **管理员命令与交互按钮面板**：提供完整斜杠命令与多级 Inline Keyboard 配置菜单（支持群内直接展开或深链跳转私聊配置），所有操作严格校验群管理员权限。

## 快速开始

### 1. 环境准备

- Go 1.26+（使用纯 Go SQLite，无需 CGO / gcc）
- Telegram Bot Token（向 [@BotFather](https://t.me/BotFather) 申请）；可选通过 `telegram.api_url`（或环境变量 `BOT_TELEGRAM_API_URL`）指定自建 Telegram Bot API 服务器地址（留空则默认使用官方 `https://api.telegram.org`）
- 至少一个 Decisions API Provider 凭据（启用 `ai.enabled` 时），或 Cloudflare Turnstile 凭据（仅启用 `web_captcha.enabled` 时），二者至少开启一项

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

### 3. Docker Compose 与同机本地 Bot API 部署

仓库提供 [docker-compose.example.yaml](docker-compose.example.yaml)，支持直接启动 Bot，或通过 `--profile local-api` 一并拉起同机 `aiogram/telegram-bot-api`（`--local` 模式）并共享数据卷直接读取本地头像文件（免 HTTP 下载）：

```bash
cp config.example.yaml config.yaml
cp .env.example .env
# 在 .env 中填写 TELEGRAM_BOT_TOKEN 与模型 API Key

# 1）使用官方 Telegram Bot API 启动：
docker compose -f docker-compose.example.yaml up -d --build

# 2）使用同机本地 Bot API（共享 telegram-bot-api-data 数据卷）：
#    在 .env 中取消注释并填写：
#      BOT_TELEGRAM_API_URL=http://telegram-bot-api:8081
#      BOT_TELEGRAM_LOCAL_FILE_DIR=/var/lib/telegram-bot-api
#      TELEGRAM_API_ID=<从 https://my.telegram.org 获取>
#      TELEGRAM_API_HASH=<从 https://my.telegram.org 获取>
#    若该 Bot 之前已在官方 API 运行过，切换前需先调用一次官方 logOut 接口。
docker compose -f docker-compose.example.yaml --profile local-api up -d --build
```

> **共享数据卷工作原理**：`telegram-bot-api` 开启 `TELEGRAM_LOCAL=1`（即 `--local`），调用 `getFile` 会返回 `/var/lib/telegram-bot-api/<token>/photos/...` 本地路径；`bot` 容器以只读方式挂载同一命名卷 `telegram-bot-api-data:/var/lib/telegram-bot-api:ro` 并加入 `group_add: ["101"]`（匹配 `aiogram/telegram-bot-api` 的 GID `101`，可读其生成的 `0750`/`0640` 媒体文件），直接从共享卷读取头像，无需走 HTTP 下载。若非 Docker 部署或宿主机挂载到其他目录，可通过 `telegram.local_file_dir`（或环境变量 `BOT_TELEGRAM_LOCAL_FILE_DIR`）指定宿主机目录，程序会自动将容器路径重映射到该目录下并限制路径逃逸。

## 三大协议 Provider 配置说明

在 `config.yaml` 的 `ai.providers` 下可以同时配置多个命名实例，通过 `ai.default_provider` 指定默认实例。架构与具体平台解耦，**每项必填字段均为 `type`、`model`（无内置默认模型）、`api_key`**；`base_url` 可选（留空使用内置默认地址，填写时覆盖为目标 POST 端点）：

| `type` | 内置默认端点（`base_url` 留空时） | 鉴权头 | 常用模型示例 |
| :--- | :--- | :--- | :--- |
| `gemini` | `https://generativelanguage.googleapis.com/v1beta/decisions` | `x-goog-api-key: <api_key>` | `gemini-decision-2` |
| `openai` | `https://api.openai.com/v1/decisions` | `Authorization: Bearer <api_key>` | `gpt-6-luna` |
| `jev` | `https://api.typesafe.ai/v1/systemone` | `Authorization: Bearer <api_key>`（含图片时自动附加 `TypeSafe-Danger-Zone-Images: true`） | `jev-1.16.0`（支持图像需 1.16+） |

> **接入 OpenRouter**：OpenRouter 的 Decisions 端点统一使用 `jev` / System One 协议格式。只需配置 `type: jev`、`base_url: "https://openrouter.ai/api/v1/decisions"`、`api_key: "${OPENROUTER_API_KEY}"` 并指定 OpenRouter 的 `model`（如 `typesafe/jev-1.16`、`google/gemini-decision-2`、`openai/gpt-6-luna-decisions`）即可。
>
> **动态头像处理**：若用户头像为 GIF 动图，机器人会在下载阶段（以及 Provider 编码前兜底）自动提取首帧、白底合成、按最大边长 `640px` 等比缩放并压缩为 JPEG，以确保所有多模态协议兼容。
>
> **Jev 模型说明**：程序不做 Jev 版本号强制校验，由配置编写者自行负责；启用头像检测时请务必使用支持图像输入的 **Jev 1.16+** 版本。
>
> **安全说明**：所有 API Key 仅存在于服务端配置/环境变量中，绝不会写入 SQLite 或展示在 Telegram 菜单中。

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
| `/forcecaptcha [on\|off]` | 群级开关「强制网页人机验证」（跳过 AI 评分，全部使用 Web Captcha；仅在配置开启 `web_captcha` 时可用） |
| `/setttl [时长\|default]` | 设置或重置群级验证超时时间（如 `30s`、`2min`、`5m`、`1h`；范围 `30s`～`24h`，无参数弹出快捷按钮面板；仅开启 `web_captcha` 时可用） |
| `/status` | 查看当前群模式、Bot 界面语言、允许用户语言、阈值、缓存统计、待审数量与近 24h 审核统计 |
| `/check [user_id]` | 回复某用户消息或指定 `user_id` 试运行多维度打分（显示缓存命中与耗时，不暴露底层 Provider/模型） |
| `/cache [stats\|clear [user_id]]` | 查看缓存状态或清除指定用户/本群缓存 |
| `/setlang [auto\|zh-hans\|zh-hant\|en]` | 设置 **Bot 界面文案语言**（群内限管理员，私聊可由用户自设；无参数时弹出选择按钮） |
| `/setrules <规则文本\|clear>` | 设置或清除本群自定义审核规则（优先于默认规则生效） |

## Inline Keyboard 配置菜单

- **模式切换**：`关闭` / `入群申请` / `加入后验证`（互斥单选）；启用 `web_captcha` 时同时提供群级「强制人机验证」开关按钮
- **阈值与预设**：一键切换 `宽松 / 标准 / 严格` 预设，并支持微调 Spam、Crawling Bot、综合拒绝、灰区与语言不匹配阈值（±0.05）
- **维度开关**：独立开关 Spamming、Crawling Bot、语言匹配、资料真实度、头像图片检测
- **处置策略**：配置 `post_join` 拒绝动作（`kick` / `ban` / `mute`）、待定策略（`pending`：开启 Web Captcha 时显示并执行「网页人机验证」，未开启时「暂不处理」 / `reject` / `approve`）、异常策略（`pending` / `fail_open` / `fail_closed`）
- **用户语言与缓存**：12 种常用允许用户语言多选切换按钮（匹配任意一种即放行，并支持清空不限语言；其他自定义语种可在 `config.yaml` 的 `defaults.allowed_languages` 中配置）、缓存开关、TTL 档位（`10m` / `1h` / `6h` / `24h` / `7d`）与清空本群缓存
- **验证超时**：启用 `web_captcha` 时在主面板提供「验证超时」快捷选择菜单（`30s` / `1m` / `2m` / `3m` / `5m` / `10m` / `15m` / `30m` / `1h` 与恢复默认），也可通过 `/setttl` 设置任意时长（`30s`～`24h`）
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
4. **超时与重试**：在验证超时时间（默认读取 `web_captcha.challenge_ttl`，可按群通过 `/settings` 或 `/setttl` 自定义 `30s`～`24h`）内允许重试（默认最多 `max_attempts: 5` 次）；`on_timeout: reject`（默认）会自动拒绝入群申请或在 `post_join` 模式下踢出（**不会永久封禁**）。
5. **安全校验**：严格校验 Telegram `initData` 的 HMAC-SHA256 签名与 `auth_date` 时效、禁止重复参数、强绑定 `user.id`（及 Guard Bot `chat_join_request_query_id` / `start_param`）、服务端 `/siteverify` 校验 `hostname` 与 `action`、原子状态流转防重放并发绕过，并设置严格 CSP 与 `Referrer-Policy: no-referrer`。

详见 [docs/architecture.md](docs/architecture.md)。

## 提示词配置（`prompts/decisions_prompt.json`）

所有发送给 Gemini Decisions 2 API 的系统前缀、`custom_rules` 最高优先级指令、防注入包裹标签、语言描述映射与 8 个评估维度的问题/评分标准（含专用 `custom_rules_violation_score`）均已抽取到 [prompts/decisions_prompt.json](prompts/decisions_prompt.json)，编译时由 [prompts/embed.go](prompts/embed.go) 通过 `//go:embed` 嵌入二进制中：

- 审阅或调整提示词只需编辑 `prompts/decisions_prompt.json` 并重新构建。
- 当群组通过 `/setrules` 或配置设置了 `custom_rules` 时，请求会自动注入最高优先级指令并附带 `custom_rules_violation_score` 问题：违背规则会优先触发拒绝或待定（默认拒绝阈值 `custom_rules_reject_threshold: 0.70`），而规则中显式豁免/允许的特征不会被内置启发式误罚；未设置 `custom_rules` 时零额外 Token 开销。
- `internal/evaluator` 在启动与测试时会对 JSON 结构、必填问题、题型及占位符（`{{allowed_languages}}`、`{{custom_rules}}`、`{{code}}`）执行严格校验。
- 提示词的规范化 SHA-256 指纹会自动拼入缓存键 `policy_fingerprint`，修改提示词并重启后旧缓存会自动失效，无需手动清库。

## 离线评分与准确率评测脚本

[scripts/eval_benchmark.py](scripts/eval_benchmark.py) 读取同一份 `prompts/decisions_prompt.json`，并严格复用 Go 端的请求构造（防注入 JSON 转义、头像多模态编码与 GIF 转压缩 JPEG）与策略判定逻辑，用于测试单个账号或批量标注数据集的判定效果与准确率。核心流程仅依赖 Python 3 标准库（仅处理 GIF 动图头像转 JPEG 时按需使用 `Pillow`）。

### 环境变量凭据

| Provider (`--provider`) | 必需参数 / 环境变量 | 可选环境变量 |
| :--- | :--- | :--- |
| `gemini` | `--model` 或 `AI_MODEL`；`AI_API_KEY` 或 `GEMINI_API_KEY` | `AI_BASE_URL` / `GEMINI_BASE_URL` |
| `openai` | `--model` 或 `AI_MODEL`；`AI_API_KEY` 或 `OPENAI_API_KEY` | `AI_BASE_URL` / `OPENAI_BASE_URL` |
| `jev` | `--model` 或 `AI_MODEL`；`AI_API_KEY` / `JEV_API_KEY` / `TYPESAFE_API_KEY` | `AI_BASE_URL` / `JEV_BASE_URL` |

可通过 `--provider` 或 `AI_PROVIDER` 指定协议类型，未指定时按 `GEMINI_API_KEY` → `OPENAI_API_KEY` → `JEV_API_KEY`/`TYPESAFE_API_KEY` 自动识别。

### 使用示例

```bash
# 1. 无凭据干跑校验批量数据集（10 条含正常/垃圾/爬虫/提示词注入/边界样本，其中 3 条附带可选头像）
python3 scripts/eval_benchmark.py --input scripts/datasets/sample_dataset.json --dry-run

# 2. 批量评测标注数据集并导出完整 JSON 报告
export GEMINI_API_KEY=your-key
python3 scripts/eval_benchmark.py \
  --provider gemini \
  --model gemini-decision-2 \
  --input scripts/datasets/sample_dataset.json \
  --concurrency 2 \
  --output reports/bench.json

# 3. 测试单条 JSON 文件（支持结构化样本文件或直接导出的扁平用户 profile JSON；也可用位置参数传入）
python3 scripts/eval_benchmark.py --input scripts/datasets/sample_single_user.json --dry-run
python3 scripts/eval_benchmark.py scripts/datasets/sample_single_user.json --provider openai --model gpt-6-luna --allowed-languages zh,en

# 4. 测试单条内联 JSON 账号（支持直接粘贴 debug 日志中的 profile_json 并附带标注）
python3 scripts/eval_benchmark.py \
  --provider jev --model jev-1.16.0 \
  --json '{"user_id":123456789,"first_name":"Alice","bio":"Hi","is_spam":false,"is_crawling_bot":false}' \
  --allowed-languages zh,en

# 5. 使用 .env 文件并通过 jev 协议覆盖 base_url 接入 OpenRouter
python3 scripts/eval_benchmark.py --env-file .env \
  --provider jev \
  --base-url https://openrouter.ai/api/v1/decisions \
  --model typesafe/jev-1.16 \
  --input scripts/datasets/sample_dataset.json
```

#### 可选头像字段说明（支持文件路径与 Base64）

每条用户的 `profile` 中头像均为可选字段（无头像时省略、设为 `null` 或留空字符串即可，脚本不会发送 `avatar_risk` 问题）：

- `avatar_path`：本地图片路径（相对路径优先相对于数据集/单条 JSON 文件所在目录解析，也支持绝对路径）。
- `avatar_base64`：原始 Base64 字符串或 `data:<mime>;base64,<data>` URI（可选配合 `avatar_mime_type`）。
- `avatar`：简写字段，可为文件路径字符串、Base64 / Data URI 字符串，或对象 `{"path"|"file_path": "...", "base64": "...", "mime_type": "..."}`。
- 头像体积上限默认为 `2MB`；导出 JSON 报告时会自动将内联 Base64 脱敏为 `<base64 omitted: N chars>`，并保留 `avatar.attached` / `mime_type` / `bytes` 元信息。
- 若附加了头像且未显式提供 `profile_photo_count`，脚本会自动将其补全为 `1`。

输出包含每个样本的各维度归一化打分、原始分、置信度、`detected_language`、`overall_risk`、`composite_risk`、`verdict` 及理由，并汇总 **Spam 检测**、**Crawling Bot 检测**、**整体恶意账号（strict=`reject` 与 intercept=`reject+borderline`）** 及 **3 分类精确判定** 的准确率、Precision、Recall、F1、混淆矩阵、耗时与 Token 消耗。

### 运行脚本测试

```bash
pytest -v scripts/test_eval_benchmark.py
```
