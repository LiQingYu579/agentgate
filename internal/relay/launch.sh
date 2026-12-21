#!/bin/bash
# Embedded in the gateway. Positional arguments come from relay.Local.Launch.
set -eum
umask 077
codex=$1 socket=$2 model=$3 effort=$4 source_id=$5
export PATH="$6"
for ((i=0;i<150;i++)); do
    ready=$(tmux show-options -qv -t "$TMUX_PANE" @agentgate_ready)
    [[ -z $ready ]] || break
    sleep 0.1
done
[[ -n $ready && $ready == "$(tmux display-message -p -t "$TMUX_PANE" '#{session_name}')" ]]
dir="${socket%/*}"
mkdir -m 700 -p -- "$dir"
[[ ! -L $dir && -O $dir && $(stat -c %a -- "$dir") == 700 ]]
[[ ! -e $socket && ! -L $socket ]]
"$codex" app-server --listen "unix://$socket" </dev/null >/dev/null 2>&1 &
daemon=$!
trap 'kill "$daemon" 2>/dev/null || true; wait "$daemon" || true' EXIT
for ((i=0;i<150;i++)); do
    [[ ! -S $socket ]] || break
    kill -0 "$daemon"
    sleep 0.1
done
[[ -S $socket && -O $socket ]]
args=()
if [[ -n $source_id ]]; then args=(fork "$source_id"); fi
"$codex" "${args[@]}" --remote "unix://$socket" -m "$model" -c "model_reasoning_effort=\"$effort\"" -C "$PWD" ||
    printf '\nCodex 已退出，请检查上方提示。\n'
# Keep the verified tmux identity so an existing dispatch can be resumed.
trap - EXIT
kill "$daemon" 2>/dev/null || true
wait "$daemon" || true
exec /bin/bash -l
