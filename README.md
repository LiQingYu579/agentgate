# agentgate

[![CI](https://github.com/LiQingYu579/agentgate/actions/workflows/ci.yml/badge.svg)](https://github.com/LiQingYu579/agentgate/actions/workflows/ci.yml)

自托管的 Web 终端网关：在自己的 Linux 服务器上用 tmux 跑 Claude Code、Codex 等编码 Agent，
从电脑或手机浏览器随时接上去看、回答、继续。关掉网页、手机锁屏、换设备，Agent 都不会停。

> 第四阶段：手机首页显示需要你处理的 Codex 会话，点卡片接入原终端。见[第四阶段讲解](docs/第四阶段讲解.md)和[从零读懂 AgentGate](docs/第三阶段讲解.md)。
> 第五阶段：Web Push 已实现并在独立内网预览测试。见[锁屏通知讲解](docs/第五阶段讲解.md)。
> 任务工作台：在手机上派工、查看提交差异、发回逐行意见和复审。配置自动交付后，主做会话和独立评审使用 Codex。见[任务工作台上手说明](docs/任务工作台.md)。
> 思路参考了 [ihainan/corral](https://github.com/ihainan/corral)，代码从零编写。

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

## 安全说明

第一阶段默认是**局域网内 HTTP**，登录密码和终端内容在局域网里是明文传输的。只在可信网络里用；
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
internal/server/    HTTP 路由、登录、主机管理、终端 WebSocket
web/src/            前端（TypeScript + xterm.js，无框架）
scripts/            虚拟机环境安装脚本
deploy/             systemd 服务文件
```

## 路线图

- [x] 第一阶段：Web 终端 + tmux 持久会话 + 断线重连
- [x] 第二阶段：网关常驻会话 + 输出环形缓冲 + 按偏移量续传 + 多窗口尺寸归属（手机切后台回来不用重画）
- [x] 第三阶段：可配置按键栏、提示词草稿和粘贴、PWA 安装配置（HTTPS 或本机回环地址）
- [x] 第四阶段：Codex 等待检测、首页待处理列表、接入原终端和处理后清除
- [x] 第五阶段开发：Web Push 订阅、加密发送、点击返回终端
- [ ] 为 AgentGate 配置专用 HTTPS，完成 iPhone 锁屏投递验收
- [ ] 读取 Agent 会话日志，渲染成结构化对话
