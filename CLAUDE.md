# agentgate

自托管的 Web 终端 + SSH 网关:在浏览器/手机里使用跑在 tmux 中的 Claude Code / Codex。
灵感来自 github.com/ihainan/corral。个人使用优先,同时作为简历项目。

## 技术栈
- 后端:Go 1.26+,coder/websocket,golang.org/x/crypto/ssh,modernc.org/sqlite
- 前端:TypeScript + Vite + xterm.js(暂不使用 React),源码在 `web/src/`
- 目录:`cmd/`(入口)、`internal/{auth,server,sshx,store,vault,term}`、`web/`、`scripts/`、`docs/`

## 常用命令
- `make test`:go vet + go test(CI 里是 `go test -race`)
- `make web`:安装前端依赖并用 Vite 打包
- `make build`:打包前端并编译 `bin/agentgate`(前端嵌入二进制)
- `make run`:编译并启动;换端口用 `AG_ADDR=0.0.0.0:8090 make run`

## 环境约定
- 用户在中国:依赖默认走国内镜像(goproxy.cn、腾讯 npm 镜像);dl.google.com 不可达。
- npmmirror 对新发布的包有同步延迟,会 404,所以 `make web` 默认用腾讯镜像(`NPM_REGISTRY`,可覆盖)。
- `web/package-lock.json` 必须用官方源生成(resolved 全是 registry.npmjs.org),否则 GitHub Actions 下载失败;本地 `npm ci --registry=...` 会自动换成镜像地址。
- 测试 VM:Ubuntu 24.04,10.1.130.42,用户 ubuntu。VM 上用 `source /etc/profile.d/agentgate-dev.sh` 加载 Go/Node。
- 远端仓库:git@github.com:LiQingYu579/agentgate.git,分支 main。提交邮箱用 GitHub noreply。
- CI:`.github/workflows/ci.yml`(go vet、go test -race、web build)。

## 协作规则
- 解释一律用中文,目标让用户理解约 70%;先讲"是什么、为什么",再讲代码。
- 区分"已验证(读过代码/跑过)"与"推断";分析 Corral 时先读源码再下结论。
- 不要提交:`data/`、`*.key`、`*.db`、`node_modules`、`bin/`。绝不改动 go.mod/go.sum 以外人工拷贝的版本(以 VM 上 `go mod tidy` 结果为准)。
- 安全底线:密码用 argon2id;主机凭据用 AES-256-GCM;首次连接记录主机指纹(TOFU),指纹变化即拒绝;tmux 会话名只允许 `[A-Za-z0-9_-]` 并做 shell 转义。

## 架构要点
浏览器 xterm.js ⇄ WebSocket ⇄ Go 网关 ⇄ SSH ⇄ `tmux new-session -A -s <name>`。
第二阶段起网关自己持有会话(`internal/term`):环形缓冲 + 按偏移量续传的 WS 协议 + 终端尺寸归属。
网关重启或浏览器断开不影响 tmux 里的程序。

## 当前状态
见 `docs/PROGRESS.md`(活文档,每次工作结束前更新)。

# Compact instructions
压缩上下文时必须保留:
1. 项目目标、技术栈、目录结构和上面的"协作规则"。
2. `docs/PROGRESS.md` 中的当前阶段、已完成项、待办项和已知 bug。
3. 尚未解决的报错原文(完整保留)与已做过的排查结论(含"已排除"的原因)。
4. 用户明确提出的偏好与纠正。
可以丢弃:已成功的命令输出、被否决的方案细节、重复的文件内容(需要时重新读文件)。
压缩后第一步:读取 `docs/PROGRESS.md` 与 `git log --oneline -10`,再继续工作。
