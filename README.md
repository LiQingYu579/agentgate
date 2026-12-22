# AgentGate

[![CI](https://github.com/LiQingYu579/agentgate/actions/workflows/ci.yml/badge.svg)](https://github.com/LiQingYu579/agentgate/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

在浏览器和手机里管理跑在 tmux 中的编码 Agent（Claude Code / Codex）。

AgentGate 是一个自托管的 Web 终端网关：在自己的 Linux 服务器上用 tmux 跑 Claude Code、Codex 等编码 Agent，
从电脑或手机浏览器随时接上去看、回答、继续。关掉网页、手机锁屏、换设备，Agent 都不会停。
在终端之上还有一个任务工作台：在手机上派工、看代码改动、按行写评审意见、逐条确认复审结果。

思路参考了 [ihainan/corral](https://github.com/ihainan/corral)，代码从零编写。

<!-- 截图占位：拍一张手机上的任务页或终端页，放到 docs/screenshot.png 后在这里引用 -->

## 能做什么

- **Web 终端**：浏览器 xterm.js ⇄ WebSocket ⇄ Go 网关 ⇄ SSH ⇄ tmux。程序在 tmux 里运行，网关重启或浏览器断开都不影响。
- **网关常驻会话**：输出环形缓冲、按偏移量续传、多窗口尺寸归属，手机切后台回来不用重画。
- **手机优先**：可配置按键栏、提示词草稿与粘贴、PWA 安装。
- **等你处理与 Web Push**：首页列出正在等待输入的 Codex 会话，点卡片接回原终端；支持锁屏推送。
- **[安装、升级与恢复](docs/安装升级与恢复.md)** 用命令行加密备份数据库，恢复到新目录，检查主密钥、任务分支和工作目录。Git 文件需要单独保存。
- **任务工作台（v1.0.0-rc.1 候选版）** 在手机上选择授权项目和本地目标分支，分别选择主做和评审的模型与推理强度，新开独立 Codex 或沿用历史对话。派工后可以在多个聊天之间切换，随时打开原终端。每个自动任务使用独立的 Git 分支和 worktree。交付后可只读预演合并，查看冲突文件、目标分支变化和未提交改动。交付时网关在独立副本里运行自测，记录退出码，通过后按任务设置交给独立评审或等你人工检查。新任务可允许 Codex 自动返工一到两轮，最后由你确认。评审通过后可再次预演，手动确认将本地目标分支快进至已审提交，网关随后自动复测。复测通过后可归档任务，按需清理独立目录，保留分支和评审记录。你可以按行写意见、查看返工回执、核对主做的逐条回应并确认结果。详见[任务工作台上手说明](docs/任务工作台.md)和[手机与电脑接力验收](docs/候选版验收.md)。

## 架构

```
浏览器 (xterm.js)  ──HTTPS/WebSocket──►  agentgate (Go)  ──SSH──►  Linux 主机
                                          │                          └ tmux 会话
                                          └ SQLite（凭据 AES-GCM 加密）     └ claude / codex
```

## 快速开始（在虚拟机上）

```sh
git clone https://github.com/LiQingYu579/agentgate.git
cd agentgate
bash scripts/setup-vm.sh                 # 安装 git、tmux、openssh-server、Go、Node.js
source /etc/profile.d/agentgate-dev.sh   # 让新装的 Go、Node 生效
make run                                 # 编译并启动，监听 0.0.0.0:8080
```

启动日志会打印一个一次性链接，形如 `http://10.1.130.42:8080/#/setup?token=...`
（`make run` 会自动填上虚拟机的第一个 IP；如果不对，启动时设置 `AG_PUBLIC_URL=http://你的IP:8080`）。
在电脑或手机浏览器打开它，创建管理员。

然后添加主机。网关和 Agent 在同一台虚拟机上时，地址填 `127.0.0.1`，用户名和密码填虚拟机的登录账号。
点"打开"，新建会话 `main`，在里面运行 `claude`。关掉网页再打开，会接回同一个会话。

如果虚拟机开了防火墙，放行 8080 端口：`sudo ufw allow 8080/tcp`（Ubuntu）。

## 配置（环境变量）

| 变量 | 默认值 | 说明 |
|---|---|---|
| `AG_MASTER_KEY` | 必填 | 主密钥，用 `agentgate genkey` 生成。用来加密 SSH 凭据，**丢了就解不开已保存的凭据**，不要和数据库放在一起备份 |
| `AG_ADDR` | `127.0.0.1:8080` | 监听地址。`make run` 默认用 `0.0.0.0:8080` 以便局域网访问 |
| `AG_DATA_DIR` | `./data` | 数据库所在目录 |
| `AG_PUBLIC_URL` | `http://<AG_ADDR>` | 用于打印初始化链接。专用 HTTPS 入口也用于启用 Web Push |
| `AG_WEB_PUSH_CONTACT` | 空 | 可选，用于 VAPID 的联系邮箱。给回环地址做开发测试时显式设置 |
| `AG_SECURE_COOKIE` | 空 | 设为 `1` 时 Cookie 只走 HTTPS。放在 HTTPS 反向代理后面时打开 |
| `AG_IDLE_TIMEOUT` | `12h` | 常驻会话没有任何浏览器查看超过这么久，网关断开 SSH（tmux 照常运行）。格式如 `30m`、`12h` |

任务工作台是可选功能，不配置时上面的基础终端照常可用：

| 变量 | 默认值 | 说明 |
|---|---|---|
| `AG_REVIEW_REPO` | 空 | 本机 Git 仓库的绝对路径。设置后启用独立只读 Codex 评审 |
| `AG_REVIEW_OWNER_ID` | 空 | 启用自动评审时必填，可派发评审的 AgentGate 用户 ID |
| `AG_REVIEW_CODEX` | `codex` | Codex CLI 路径 |
| `AG_RELAY_TMUX_SOCKET` | 空 | 网关同一 Linux 账号下的 tmux 套接字路径。设置后启用向主做 Codex 会话投递消息（需要 Codex App Server） |
| `AG_RELAY_OWNER_ID` / `AG_RELAY_HOST_ID` | 空 | 消息投递使用的工作台账号 ID 和主机记录 ID |
| `AG_PROJECTS` | 空 | 授权附加项目，逐项配置名称、绝对路径和自测命令。见[项目配置](docs/任务工作台.md#配置多个项目) |
| `AG_HANDOFF_CHECKS` | 空 | 交付自测命令数组的 JSON，例如 `[["go","test","-race","./..."]]`。设置后启用主做自动交付 |

自动派工、自动交付和消息投递只适用于网关同一 Linux 账号下的本机 tmux 会话，主做会话需要以 Codex App Server 方式接入。
完整说明和操作步骤见[任务工作台上手说明](docs/任务工作台.md)。

## 文档

- [任务工作台上手说明](docs/任务工作台.md)：派工、自动交付、独立评审、逐行意见和逐条复审
- [从零读懂 AgentGate](docs/第三阶段讲解.md)：整体设计和工作原理
- [第四阶段讲解](docs/第四阶段讲解.md)：等待检测与首页待处理列表
- [锁屏通知讲解](docs/第五阶段讲解.md)：Web Push
- [设计文档](docs/DESIGN.md) · [开发进度](docs/PROGRESS.md) · [更新记录](CHANGELOG.md)

## 安全说明

默认是**局域网内 HTTP**，登录密码和终端内容在局域网里是明文传输的。只在可信网络里用；
要从外网访问，请放在 HTTPS 反向代理（Caddy、Nginx）后面或用 Tailscale，并设置 `AG_SECURE_COOKIE=1`。
网关能以你的身份 SSH 到主机，等同于拥有这台主机的 shell 权限。

已有的防护：argon2id 密码哈希、登录限速（15 分钟 5 次）、HttpOnly + SameSite=Strict Cookie、
防 CSRF 请求头、WebSocket Origin 校验、凭据 AES-256-GCM 加密并绑定到所属行、
SSH 主机指纹首次信任并固定、远端命令只由常量和转义后的参数拼成。

## 作为系统服务运行

```sh
make build
sudo install -m 755 bin/agentgate /usr/local/bin/agentgate
sudo mkdir -p /var/lib/agentgate && sudo chown "$USER" /var/lib/agentgate
cp data/master.key ~/agentgate-master.key.backup     # 主密钥另外备份一份！
sudo sh -c "umask 077; printf 'AG_MASTER_KEY=%s\nAG_ADDR=0.0.0.0:8080\nAG_DATA_DIR=/var/lib/agentgate\n' \"\$(cat data/master.key)\" > /etc/agentgate.env"
sed "s/CHANGE_ME/$USER/" deploy/agentgate.service | sudo tee /etc/systemd/system/agentgate.service >/dev/null
sudo systemctl daemon-reload && sudo systemctl enable --now agentgate
journalctl -u agentgate -f                           # 看日志（初始化链接也在这里）
```

## 开发

```sh
make test          # go vet + Go 单元测试
make check         # 再加前端类型检查
cd web && npm run dev   # 前端热更新，访问 http://localhost:5173（/api 转发到 8080 上的网关）
```

目录结构：

```
cmd/agentgate/      程序入口：读配置、启动 HTTP 服务
internal/vault/     凭据加密（AES-256-GCM）
internal/auth/      密码哈希（argon2id）、登录限速
internal/store/     SQLite 数据访问
internal/sshx/      SSH 连接、主机指纹、tmux 命令
internal/term/      网关常驻会话：环形缓冲、订阅者、尺寸归属、会话管理器
internal/attention/ Codex 等待状态检测
internal/relay/     通过 Codex App Server 向主做会话投递消息
internal/review/    交付自测、独立评审、Git 差异与 worktree
internal/server/    HTTP 路由、登录、主机管理、终端 WebSocket、任务工作台接口
web/src/            前端（TypeScript + xterm.js，无框架）
scripts/            虚拟机环境安装脚本、主做会话接回脚本
deploy/             systemd 服务文件
```

## 路线图

已完成：

- [x] 第一阶段：Web 终端 + tmux 持久会话 + 断线重连
- [x] 第二阶段：网关常驻会话 + 输出环形缓冲 + 按偏移量续传 + 多窗口尺寸归属
- [x] 第三阶段：可配置按键栏、提示词草稿和粘贴、PWA 安装配置
- [x] 第四阶段：Codex 等待检测、首页待处理列表、接入原终端和处理后清除
- [x] 第五阶段：Web Push 订阅、加密发送、点击返回终端
- [x] 任务工作台 v0.1–v0.10：任务交接、自动交付、独立评审、Git worktree 隔离、差异查看、逐行意见与逐条复审

- [x] v0.11 在派工前检查主做状态，支持接回已知对话，突出逐行评审入口

- [x] v0.12 从当前项目启动主做，按任务名或编号查找历史，保留原任务或复制上下文

- [x] v0.13 在独立主做聊天、任务和原终端之间切换，分别保留草稿、阅读位置和新回复提示

- [x] v0.14 分开选择主做和评审模型，支持人工评审和可选的 Claude Code 差异评审
- [x] v0.15 查看有命令记录的评审建议，按任务选择自动返工轮数

- [x] v0.16 选择项目和本地目标分支，只读预演合并
- [x] v0.17 人工确认后快进合并到本地分支，单独记录复测结果
- [x] v0.18 归档和取消归档，单独检查并确认清理已合并任务的工作目录

- [x] v0.19 加密备份、隔离恢复和工作目录检查

[开发路线图](docs/ROADMAP.md)列出了每版的使用场景和验收标准。
