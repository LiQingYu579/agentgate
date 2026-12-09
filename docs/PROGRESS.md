# PROGRESS(活文档)

最后更新:2026-12-09

## 阶段
- 阶段 1(完成,2026-11-30):登录、主机管理、SSH→tmux 终端桥接、前端、5 组测试。VM 上 `make test`、`make run` 通过,浏览器验证:关标签页、重启网关后 tmux 程序仍在。
- 阶段 2(完成,2026-12-01):网关持有会话(`internal/term`)、环形缓冲、偏移量续传 WS 协议、终端尺寸归属。已推送,GitHub Actions 首次运行全绿。
- 阶段 3(已验收,2026-12-07):提示词草稿、单行粘贴与回车、多行复制、可配置按键栏和 PWA 安装清单。VM 上前端构建、`go vet`、`go test -race -count=1 ./...` 通过。隔离浏览器用真实 SSH/tmux 核对输入、断线恢复和 Codex CLI 启动，SSH 握手故障约 15 秒后显示超时。Chromium 在本机回环地址认可安装清单。详见[第三阶段讲解](第三阶段讲解.md)。
- 阶段 4(已验收,2026-12-08):Codex 等待状态、手机首页待处理卡片、点开原终端和处理后清除。VM 上前端构建、`go vet`、`go test -race -count=1 ./...` 通过。390 像素宽度的浏览器通过真实 SSH/tmux/Codex 验证了首次信任和运行权限两种提示，终端离开后卡片出现，按键处理后清除。运行权限测试用回环模拟模型服务。详见[第四阶段讲解](第四阶段讲解.md)。
- 阶段 5(内网预览通过,2026-12-08):增加 Web Push 订阅和撤销、加密、Service Worker 通知与会话跳转。VM 前端构建、Go 竞态测试和通知数据独立解密通过。390 像素宽度浏览器用模拟订阅验证了开启、关闭、刷新保留、退出撤销和重新登录后回到原终端。iPhone 实际投递等待专用 HTTPS。详见[第五阶段讲解](第五阶段讲解.md)。
- 阶段 6（v0.1.0，2026-12-09）: 任务绑定同一主机上的主做和评审终端，记录提交号、意见和复核结果。在独立的 .42 数据库和 tmux 服务上，两条实际 Codex 会话完成了一轮实现、发回修改、再提交和复核。用 390 像素宽度浏览器接入两条原终端并登记交接，桌面宽度刷新后恢复四条记录。旧链接拒绝同名替换会话。Go 竞态测试、前端构建、类型检查和通知 Worker 测试通过。详见[任务工作台上手说明](任务工作台.md)。

## 进行中 / 待办
- [x] 修复握手错误：浏览器等待 25 秒，收到 `live` 后开启输入与心跳。SSH 握手超时保留原始超时原因。
- [ ] 手机真机验收：输入法、软键盘、锁屏恢复和 HTTPS 安装。
- [ ] 配置专用 HTTPS 后完成 iPhone 锁屏推送真机验收。
- [ ] 评估 Claude Code CLI 装到 VM 上(等学校网关信息)。
- [ ] 完整阅读 Corral 源码并写对照文档(此前仅看过 README/CHANGELOG,结论属推断)。

## 已知事项
- 我(Claude 桌面端)的 Linux 沙箱在本机无法启动,不能自己编译/测试/推送。流程:我在 outputs 写文件 → 用户复制到 `~/code/agentgate`(不要复制我生成的 go.mod)→ 推送 → 我用公开 GitHub API 查 CI(`api.github.com/repos/LiQingYu579/agentgate/actions/runs`)。
- 学校 LLM 网关:`ANTHROPIC_BASE_URL=https://llm.inner.bza.edu.cn/hub`,Token 在用户环境变量;auto 模式的服务端分类器不通过该网关。
- 8080 可能被占用,可用 `AG_ADDR` 改端口。

## 变更记录
- 2026-12-01:新增 CLAUDE.md(含 Compact instructions)、本文件、.claude/settings.json 内容草稿。
- 2026-12-01:package-lock.json 改用官方源生成(CI 无法访问国内镜像);`make web` 默认镜像从 npmmirror 换成腾讯镜像(npmmirror 缺 rollup 4.69.2,404);package.json 用 overrides 固定 rollup 4.69.1。
