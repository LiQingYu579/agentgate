# PROGRESS(活文档)

最后更新:2026-12-01

## 阶段
- 阶段 1(完成,2026-11-30):登录、主机管理、SSH→tmux 终端桥接、前端、5 组测试。VM 上 `make test`、`make run` 通过,浏览器验证:关标签页、重启网关后 tmux 程序仍在。
- 阶段 2(完成,2026-12-01):网关持有会话(`internal/term`)、环形缓冲、偏移量续传 WS 协议、终端尺寸归属。已推送,GitHub Actions 首次运行全绿。

## 进行中 / 待办
- [x] 修复 `web/src/connection.ts`:加 10 秒 `helloDeadline`(已推送,4dc19fd)。注意:它短于服务端 SSH 拨号超时 15 秒,主机不可达时页面会一直「重连中」而看不到错误,待定。
- [ ] 手机端体验(按键栏、软键盘、锁屏恢复)。
- [ ] "Agent 等待输入"检测 + 推送通知(依赖阶段 2 的会话与缓冲)。
- [ ] 评估 Claude Code CLI 装到 VM 上(等学校网关信息)。
- [ ] 完整阅读 Corral 源码并写对照文档(此前仅看过 README/CHANGELOG,结论属推断)。

## 已知事项
- 我(Claude 桌面端)的 Linux 沙箱在本机无法启动,不能自己编译/测试/推送。流程:我在 outputs 写文件 → 用户复制到 `~/code/agentgate`(不要复制我生成的 go.mod)→ 推送 → 我用公开 GitHub API 查 CI(`api.github.com/repos/LiQingYu579/agentgate/actions/runs`)。
- 学校 LLM 网关:`ANTHROPIC_BASE_URL=https://llm.inner.bza.edu.cn/hub`,Token 在用户环境变量;auto 模式的服务端分类器不通过该网关。
- 8080 可能被占用,可用 `AG_ADDR` 改端口。

## 变更记录
- 2026-12-01:新增 CLAUDE.md(含 Compact instructions)、本文件、.claude/settings.json 内容草稿。
- 2026-12-01:package-lock.json 改用官方源生成(CI 无法访问国内镜像);`make web` 默认镜像从 npmmirror 换成腾讯镜像(npmmirror 缺 rollup 4.69.2,404);package.json 用 overrides 固定 rollup 4.69.1。
