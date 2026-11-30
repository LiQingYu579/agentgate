# 项目设计文档（第一阶段：最小闭环）

> **实现状态（2026-11-30）**：项目名定为 `agentgate`。第一阶段已按本文档实现，和下文的差异有三点：
> 前端暂时没用 React，而是 TypeScript + 一个很小的 DOM 工具（页面只有 4 个，等做对话视图时再引入 React）；
> 还没有 Dockerfile，用 Makefile + systemd 部署；断线续传采用第 4.2 节最后一条的"先靠 tmux 重新 attach"方案，
> 环形缓冲与偏移续传留到下一阶段。代码讲解见 `docs/讲解.md`。
>
> 本文档参考 ihainan/corral 整理。**第 0 节是读过部分源码后的核实结果，与下文第 3、4 节的最初设计有冲突时，以第 0 节为准。**

## 0. 源码核实结果

**阅读范围（如实说明）**：仓库约 1250 个提交、数百个文件（`internal/web` 一个包就有两百多个文件，大量是 Agent 相关逻辑和测试），没有逐文件读完。实际逐行读过的：`internal/term/session.go`、`ring.go`、`modes.go`、`manager.go`，`internal/vault/vault.go`，`internal/sshx/dial.go`，`internal/convo/convo.go`，`internal/corrald/agent/pane_send.go`，`web/src/terminal/connection.ts`，`go.mod`，`web/package.json`；另外读了 `internal/web/api_sessions.go` 的注释片段，以及完整文件树。其余（auth、store 的表结构、通知、录制、OIDC、SFTP、前端大部分组件）只看了文件名。下面的结论只覆盖读过的部分。

1. **网关自己持有 SSH 连接，而不是每次 WebSocket 新开一条。** 网关里一个 `Session` 对象常驻内存：持有 SSH 连接、PTY、输入队列，以及一个 2 MiB 的环形缓冲（`ring`），输出的每个字节都有绝对偏移量。浏览器断线时网关不关 SSH，浏览器回来后带着"我已收到的偏移量"重连，网关精确补发缺失部分；偏移量太旧或网关重启过，则通知浏览器清屏并全量重放。
2. **tmux 是第二层保险。** 远端命令是 `tmux -u new-session -A -s <名字>`，所以网关重启后也能重新 attach；网关重启时还会自动恢复一小时内打开过的终端。
3. **重放时要补终端模式。** 环形缓冲被截断后，鼠标上报、括号粘贴、备用屏幕等模式是程序启动时只设置一次的，丢了会导致重放后触摸和滚轮失灵。作者写了一个小型 VT 解析器（`modes.go`）专门追踪这些模式，全量重放前先补发。
4. **多窗口共享同一会话，有"谁说了算尺寸"的协调。** 谁最近操作谁定终端尺寸，带序号和确认，避免互相覆盖。
5. **输入不静默丢弃。** 主机来不及读输入时，网关阻塞反压，10 秒后明确报错；浏览器断线期间的输入只暂存 10 秒、最多 8 KiB，且仅当断线期间终端没有新输出才发送。
6. **WebSocket 协议**：二进制帧 = 8 字节大端偏移 + 原始输出；文本帧是 JSON 控制消息（`hello`、`live`、`size`、`state`、`ping/pong` 等）。客户端每 15 秒 ping，8 秒无 pong 就重连，并监听 `visibilitychange` 与 `online` 事件主动探活。
7. **SSH 细节**：`golang.org/x/crypto/ssh`；30 秒一次 keepalive，连续 3 次失败关闭连接；主机密钥首次信任并固定；支持单跳跳板机；有网络范围限制（`netguard`）；远端命令只由常量和经 `QuoteShell` 转义的值拼成。
8. **凭据加密是信封加密**：每条凭据一个随机数据密钥，数据密钥再被主密钥包裹，保存主密钥 ID 以便轮换，并把密文绑定到所属行（AAD）。agentgate 第一阶段是单层 AES-GCM + AAD，是它的简化版。
9. **Agent 工作台**：`convo` 包按 Agent 类型解析各自的会话日志，所有字段按"不可信、可缺失、有长度上限"处理，增量更新用 revision。向 Agent 发消息由主机端守护进程 `corrald` 完成：校验 pane 前台进程的 PID、启动时间、pane id、会话 id，再检查屏幕状态，粘贴后读屏确认。
10. **技术栈**：Go 1.26；`coder/websocket`、`x/crypto/ssh`、`pkg/sftp`、`webpush-go`、`go-oidc`、`modernc.org/sqlite`。前端 React 19 + TypeScript + Vite + xterm.js 6。

Corral 已经做了：多 Agent 统一列表、等待提醒与推送、结构化对话、费用与额度展示、git 状态与 diff、多用户、录制、审计。哪些方向它没做过，需要读完 issues 和相关代码才能确认。

## 1. 目标与非目标

**目标（第一阶段）**：在手机或电脑浏览器里登录，选一台已保存的 Linux 主机，打开一个 tmux 会话，在里面运行 Claude Code 等 Agent；关掉页面、断网、换设备后重新打开，能回到同一个会话继续用。

**非目标（第一阶段不做）**：多用户与 SSO、会话录制、结构化对话、推送通知、跳板机、文件面板、端口转发、PWA。

**验收标准**

1. 浏览器登录后能添加一台主机（地址、端口、用户名、密码或私钥）。
2. 点击主机，看到该主机上已有的 tmux 会话列表，可选择接入或新建。
3. 终端可正常输入输出，能运行 `claude`、`vim`、`htop`，窗口缩放后尺寸正确。
4. 关闭浏览器标签再打开，重新接入同一 tmux 会话，Agent 仍在运行。
5. 重启网关进程后，tmux 里的程序不受影响，重新接入即可。
6. SSH 密码与私钥在数据库里是密文。

## 2. 技术选型与理由

| 层 | 选择 | 理由 |
|---|---|---|
| 后端语言 | Go | 核心是大量 SSH 与 WebSocket 长连接，goroutine 模型贴合；单个二进制部署；Corral 同样用 Go |
| SSH | `golang.org/x/crypto/ssh` | 官方维护，支持 PTY、窗口变化、主机密钥校验 |
| WebSocket | `github.com/coder/websocket` | 与 Corral 一致，API 简洁，默认校验 Origin |
| HTTP 路由 | 标准库 `net/http`（Go 1.22+ 路由） | 依赖少 |
| 数据库 | SQLite，`modernc.org/sqlite`（纯 Go） | 单文件，备份简单，无需 CGO |
| 前端 | TypeScript + Vite（暂不用 React） | 页面少，先少一层框架；复杂界面时再引入 |
| 终端组件 | xterm.js + fit 插件 | Web 终端事实标准 |
| 持久会话 | 目标主机上的 tmux | 成熟可靠，不自己实现 |
| 密码哈希 | argon2id | 当前推荐做法 |
| 凭据加密 | AES-256-GCM + AAD，主密钥来自环境变量 | 主密钥与数据库分离 |
| 部署 | 单个二进制（`go:embed` 前端）+ systemd | 一条命令启动 |

## 3. 总体架构

```
 浏览器 (TypeScript + xterm.js)
        │  HTTP(S) + WebSocket
        ▼
 ┌──────────────────────────┐
 │  agentgate (Go)          │
 │  ├ 认证与登录会话        │
 │  ├ 主机与凭据管理        │──► SQLite（凭据 AES-GCM 加密）
 │  └ 终端桥接              │
 └──────────┬───────────────┘
            │ SSH（带 PTY）
            ▼
   目标 Linux 主机
   └ tmux 会话 ── claude / codex / ...
```

第一阶段：网关只做"浏览器 WebSocket ↔ SSH PTY"的字节搬运，持久性由 tmux 负责。下一阶段改成 Corral 那样的"网关常驻会话 + 环形缓冲 + 偏移续传"。

## 4. 核心流程

### 4.1 接入终端

1. 前端请求 `GET /api/hosts/{id}/sessions`，网关 SSH 到主机执行 `tmux list-sessions`。
2. 用户选择会话名（或输入新名）。
3. 前端建立 `WS /api/hosts/{id}/terminal?session=NAME&cols=..&rows=..`。
4. 网关 SSH 连接主机，申请 PTY，执行 `tmux new-session -A -s NAME`。
5. 双向转发：二进制帧是终端字节，文本帧是 JSON 控制消息（resize、ping/pong、ready、exit、error）。

### 4.2 断线重连（第一阶段）

- 浏览器断开：网关关闭这条 SSH 连接，tmux 会话在主机上继续运行。
- 浏览器重连：重新执行 4.1 的第 3、4 步，`-A` 接回原会话，tmux 重画屏幕。
- 前端指数退避重连，页面回到前台或网络恢复时立即探活，心跳检测假死连接。

### 4.3 主机密钥校验

首次连接记录公钥指纹（TOFU）；之后指纹变化则在发送凭据前拒绝，用户确认后可在界面上重置。

## 5. 数据模型（SQLite）

```
users(id, username, password_hash, created_at)
login_sessions(token_hash, user_id, expires_at)
hosts(id, user_id, name, address, port, username, auth_type, secret, host_key, created_at)
```

## 6. API

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/status` | 是否需要初始化、当前用户 |
| POST | `/api/setup` | 凭一次性令牌创建首个管理员 |
| POST | `/api/login`、`/api/logout` | 登录与登出 |
| GET/POST | `/api/hosts` | 列表与新增 |
| DELETE | `/api/hosts/{id}` | 删除 |
| DELETE | `/api/hosts/{id}/hostkey` | 重置主机指纹 |
| GET | `/api/hosts/{id}/sessions` | 列出 tmux 会话 |
| WS | `/api/hosts/{id}/terminal` | 终端桥接 |

## 7. 安全基线

- 外网访问必须放在 HTTPS 后面（反向代理或 Tailscale），并开启 `AG_SECURE_COOKIE=1`。
- 密码用 argon2id；登录限速；用户名不存在时也做同样耗时的计算。
- 凭据密文存储，主密钥通过环境变量传入，不进数据库备份。
- Cookie HttpOnly + SameSite=Strict；修改类请求要求自定义请求头防 CSRF。
- WebSocket 握手校验 `Origin`。
- 网关能 SSH 到你的主机，等同拥有高权限。后续可加"允许连接的目标网段"限制。

## 8. 后续路线

1. 网关常驻会话 + 输出环形缓冲 + 按偏移续传 + 终端模式补发。
2. 手机体验：可自定义按键栏、composer 输入框、PWA。
3. "Agent 在等你"检测与 Web Push。
4. 读取 Agent 会话日志，渲染结构化对话。
5. 差异化方向：从自己日常使用中最痛的点里选，开工前先核实 Corral 是否已做。
