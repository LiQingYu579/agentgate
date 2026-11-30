module github.com/LiQingYu579/agentgate

go 1.26.0

// 依赖：golang.org/x/crypto（SSH、argon2）、github.com/coder/websocket、modernc.org/sqlite。
// 第一次编译前运行 go mod tidy，它会下载这些依赖的最新版本并生成 go.sum（Makefile 已自动执行）。
