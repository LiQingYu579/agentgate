# AgentGate

- Read `docs/PROGRESS.md` and recent Git commits before picking up ongoing work.
- The root is the project. `docs/` holds the guides; `docs/PROGRESS.md` is the living progress log.
- The Go gateway transports terminal bytes. Claude Code and Codex run on the SSH host and own their model configuration and login.
- Build the embedded frontend with `make web`. Run `make check` and `go test -race -count=1 ./...` for changes. Use a separate database and tmux session for integration checks.
- Keep account credentials, API keys, SQLite files, and build output out of commits. Preserve the existing SSH host-key verification and terminal session boundaries.
- Update `docs/PROGRESS.md` with completed work and verification results. Explain changes to the user in Chinese.
