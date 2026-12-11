# freepi-cliproxy

**FreePI（freepi.ai）** 的 CPA（CLIProxyAPI）原生动态插件。它把免费档的
OpenAI 兼容对话接口发布为 CLIProxyAPI 的 provider，包含 GitHub 登录、广告
闸门预热、会话槽位恢复、额度上报以及对话归属保护。

```
OpenAI SDK / Claude Code / Codex
        │  （CPA 宿主：/v1/chat/completions）
        ▼
  freepi 插件（本仓库）
        │  ① 认证：GitHub 设备码，或粘贴 JWT
        │  ② 广告曝光对（免费档强制要求）
        │  ③ 对话上游：api.freepi.ai/v1/chat/completions
        │  ④ 闸门恢复：重新预热、会话重置、等待一次请求
        ▼
  api.freepi.ai
```

## 状态

早期实现，**尚未用真实的 FreePI 账号验证**。协议常量与错误码来自两个公开的
freepi 项目（`pingmike2/freepi-magpie-plugin` 和 `xmsssssss/FREEPI2API`）及其
记录的观测结果；插件目前只针对模拟上游跑通过。

## 安装

```sh
# 编译并放入宿主的插件目录，然后在配置中启用 plugins.configs.freepi
./install.sh

# 或者手动编译
CGO_ENABLED=1 go build -buildmode=c-shared -o "$HOME/.cli-proxy-api/plugins/freepi.dylib" .
```

`config.yaml`：

```yaml
plugins:
  enabled: true
  configs:
    freepi:
      enabled: true
      priority: 100
```

## 登录

1. 管理面板 → Auth files → 添加 provider **freepi**。默认走浏览器辅助的 FreePi
   连接流程（`/auth/connect/start`）。设置 `login_mode: device` 可改用 GitHub
   设备码。
2. 或者粘贴 free-pi CLI 的 JWT（`FREEPI_TOKEN=…`，会去掉引号和 `Bearer `
   前缀）。令牌在写入前会先经 `/me` 校验；粘贴错误的内容会在导入时被拒绝，
   而不是让每个请求都失败。
3. 如果想用 GitHub 设备码代替默认的连接流程，设置 `login_mode: device`
   （`/auth/github/device`）。

令牌是有效期 90 天的 JWT，没有 refresh token。插件会把 `NextRefreshAfter`
设为过期前一小时；当宿主报告凭据过期时，重新登录即可。

## 插件处理的内容

| 上游闸门 | 含义 | 插件的应对 |
|---|---|---|
| `ads_required` 403（或带空内容的伪 200） | 账号必须先展示一次广告曝光才能首次对话 | `GET /ads/next` → 可选的重力像素 → `POST /ads/impression`，按 creditor 缓存 `ads_ttl_seconds`（900 秒），命中闸门时重跑 |
| `concurrent_session` 409/429 | 四个 CLI 会话槽位都被占用 | `POST /session/reset`，轮换 session id，最多重试 `session_reset_retries` 次 |
| `concurrent` 429 | 每个账号同一时间只允许一个请求 | 在 `account_wait_seconds` 内等待上报的冷却时间，然后重试 |
| `hourly_ceiling` / `daily_cap` / `credits_exhausted` | 用量上限 | 返回 429，带 `retry_after_seconds` 和 `credential_scoped`，由宿主冷却该凭据并轮换 |
| `account_review` 403 | 账号处于审核中 | 返回 403，由宿主丢弃该凭据（在广告闸门之前检查） |
| "This conversation belongs to another free-pi account" | 上游把会话固定到首个账号，并在 200 响应体中说明 | 在转发任何 chunk 之前识别，返回 `409 conversation_owner_conflict` |

插件优先使用上游的流式响应：总是向上游请求 SSE，再把流折叠成单个
`chat.completion` 交给非流式客户端。对于流式客户端，首批带内容的 chunk 会被
暂扣，直到排除归属占位提示后才转发。

## 模型

模型列表实时来自 `GET /client-version`（10 分钟缓存，不可达时使用静态回退
列表），并按 `model_policy` 过滤：

- `free_only`（默认）：仅免费档模型。21 个 `premium_only` 模型会被隐藏，
  因为它们需要高级积分。
- `all`：目录中提供的全部模型。

在该策略之上，本构建只发布三个模型：`particle`、`glm-5.3-flash` 和
`deepseek-v4.1-flash`。目录中的其他模型无论 `model_policy` 如何都会被隐藏。

未知模型 id 会以 400 拒绝，而不是转发：上游会静默回退到 `particle`，透传会让
客户端看到一个它并未请求的模型。设置 `allow_unknown_models: true` 可关闭该
行为。

## 额度卡片

`quota.describe` / `quota.fetch` 读取 `GET /me`，展示剩余/每日积分、档位和 UTC
重置时间。`quota.reset` 报告为不支持。已缓存为耗尽的额度会在请求到达上游之前
就返回带凭据作用域的 429；探测失败则放行。

## 配置

| 键 | 默认值 | 含义 |
|---|---|---|
| `base_url` | `https://api.freepi.ai` | 上游源站 |
| `login_mode` | `connect` | `connect` 或 `device` |
| `client_version` | `0.6.32` | 上游发送的 `x-client-version` |
| `ads_ttl_seconds` | `900` | 多少秒后重新执行曝光对 |
| `ads_warmup` | `true` | 仅在调试时关闭 |
| `model_policy` | `free_only` | `free_only` 或 `all` |
| `allow_unknown_models` | `false` | 透传目录中不存在的模型 id |
| `capture_stream_usage` | `true` | 请求 `stream_options.include_usage` |
| `session_reset_retries` | `3` | 每个请求遇到 `concurrent_session` 时的重置次数 |
| `account_wait_seconds` | `25` | 单个请求等待单请求并发上限的最长时间 |
| `timezone` / `locale` | `Asia/Shanghai` / `zh-CN` | 指纹请求头 |
| `consent_version` | `4` | 同意书版本 |

## 与独立代理的区别

宿主负责账号轮换、冷却和排队，因此本插件**不**实现池：一次请求一个凭据，由
宿主的调度器挑选。会话亲和同样是宿主的职责（它的调度器和亲和查找能看到插件
执行器看不到的会话状态）；插件只在归属占位提示漏过来时进行识别。

插件也不伪造客户端指纹：`os` / `arch` 取自真实运行环境，而不是按账号随机化。
无论哪种方式，单机多账号的部署对上游都是可见的；为每个凭据伪造不同机器是
留给部署方的刻意选择（支持按凭据配置 `proxy_url`）。

## 合规

上游协议是从 free-pi CLI 逆向得到的。把 CLI 会话包装成 API 可能违反 freepi 的
服务条款，上游也可能随时更改协议或取消免费档。请使用你自己的账号，风险自负。
本项目与 freepi 无关。

## 测试

```sh
go test ./...
```

测试套件针对模拟上游运行：目录、广告、设备码/连接登录、`/me`、对话流式、
归属占位提示、广告闸门式伪 200、会话重置、额度闸门以及注册信封。

## 许可证

MIT
