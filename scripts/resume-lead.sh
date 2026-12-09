#!/usr/bin/env bash
# Run inside the original lead pane after leaving its current Codex TUI.
set -euo pipefail
umask 077

thread=${1:-}
if [[ $# != 1 || ! $thread =~ ^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$ ]]; then
    printf '%s\n' '用法：bash scripts/resume-lead.sh 完整的-Codex-对话-ID' >&2
    exit 2
fi
if [[ ! -t 0 || -z ${TMUX:-} ]]; then
    printf '%s\n' '请在原主做 tmux 终端里运行。' >&2
    exit 2
fi

codex=${AG_REVIEW_CODEX:-"$HOME/.local/bin/codex"}
codex_home=${CODEX_HOME:-"$HOME/.codex"}
dir="/tmp/codex-daemon-$(id -u)"
mkdir -m 700 -p -- "$dir"
if [[ -L $dir || ! -O $dir || $(stat -c %a -- "$dir") != 700 ]]; then
    printf '%s\n' 'Codex 套接字目录无法验证。' >&2
    exit 1
fi
key=$(printf 'agentgate-lead\n%s\n%s\n' "$codex_home" "$thread" | sha256sum)
socket="$dir/${key%% *}"
log="$codex_home/agentgate-lead-$thread.log"

# Serialize starting the same dedicated daemon from two attached browsers.
(
    flock -x 9
    if [[ ! -S $socket ]]; then
        nohup "$codex" app-server --listen "unix://$socket" < /dev/null >> "$log" 2>&1 9>&- &
        pid=$!
        for ((attempt = 0; attempt < 50; attempt++)); do
            [[ ! -S $socket ]] || break
            if ! kill -0 "$pid" 2>/dev/null; then break; fi
            sleep 0.1
        done
    fi
    # Codex may expose the requested name as an alias to its private socket.
    actual=$(realpath -- "$socket")
    if [[ ${actual%/*} != "$dir" || ! ${actual##*/} =~ ^[0-9a-f]{64}$ || ! -S $actual || ! -O $actual ]]; then
        printf '无法启动 Codex 后台。日志位于 %s\n' "$log" >&2
        exit 1
    fi
) 9>"$socket.start.lock"

exec "$codex" resume "$thread" --remote "unix://$socket"
