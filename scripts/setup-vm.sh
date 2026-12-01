#!/usr/bin/env bash
# 在 Linux 虚拟机上安装 agentgate 需要的环境：
#   git、tmux、openssh-server（运行时必需）
#   Go、Node.js（编译 agentgate 时需要）
#
# 用法（在虚拟机上）：
#   bash scripts/setup-vm.sh            # 国内镜像（默认）
#   MIRROR=global bash scripts/setup-vm.sh
#
# 支持 Ubuntu/Debian（apt）和 CentOS/RHEL/Fedora/Rocky（dnf/yum），x86_64 和 arm64。
set -euo pipefail

MIRROR="${MIRROR:-cn}"
NODE_MAJOR="${NODE_MAJOR:-22}"

say() { printf '\n\033[1;34m==> %s\033[0m\n' "$*"; }
die() { printf '\033[1;31m错误：%s\033[0m\n' "$*" >&2; exit 1; }

if [ "$(id -u)" -eq 0 ]; then SUDO=""; else
  command -v sudo >/dev/null || die "需要 sudo 权限"
  SUDO="sudo"
fi

case "$(uname -m)" in
  x86_64|amd64) GOARCH=amd64; NODEARCH=x64 ;;
  aarch64|arm64) GOARCH=arm64; NODEARCH=arm64 ;;
  *) die "不支持的 CPU 架构：$(uname -m)" ;;
esac

if [ "$MIRROR" = "cn" ]; then
  GO_DL="https://golang.google.cn/dl"
  NODE_DL="https://npmmirror.com/mirrors/node"
  GOPROXY_VAL="https://goproxy.cn,direct"
  NPM_REG="https://registry.npmmirror.com"
else
  GO_DL="https://go.dev/dl"
  NODE_DL="https://nodejs.org/dist"
  GOPROXY_VAL="https://proxy.golang.org,direct"
  NPM_REG="https://registry.npmjs.org"
fi

# ---------- 1. 系统软件包 ----------
say "安装系统软件包：git tmux openssh-server curl tar xz python3"
if command -v apt-get >/dev/null; then
  $SUDO apt-get update -y
  $SUDO env DEBIAN_FRONTEND=noninteractive apt-get install -y git tmux openssh-server curl tar xz-utils python3 ca-certificates make
  SSH_UNIT=ssh
elif command -v dnf >/dev/null; then
  $SUDO dnf install -y git tmux openssh-server curl tar xz python3 ca-certificates make
  SSH_UNIT=sshd
elif command -v yum >/dev/null; then
  $SUDO yum install -y git tmux openssh-server curl tar xz python3 ca-certificates make
  SSH_UNIT=sshd
else
  die "没找到 apt-get / dnf / yum，请手动安装 git tmux openssh-server curl"
fi

say "启动 SSH 服务（agentgate 通过 SSH 连主机，包括连本机）"
$SUDO systemctl enable --now "$SSH_UNIT" 2>/dev/null || $SUDO systemctl enable --now sshd || true

# ---------- 2. Go ----------
# 之前装过但还没加进 PATH 的 Go 也要认出来，否则会重复下载
export PATH="/usr/local/go/bin:/usr/local/node/bin:$PATH"
need_go=1
if command -v go >/dev/null; then
  have=$(go env GOVERSION | sed 's/^go//')
  # 需要 1.26 及以上（最新的 x/crypto 和 sqlite 驱动要求）
  if [ "$(printf '%s\n1.26\n' "$have" | sort -V | head -1)" = "1.26" ]; then need_go=0; say "已安装 Go $have，跳过"; fi
fi
if [ $need_go -eq 1 ]; then
  say "查询最新的 Go 稳定版"
  goinfo=$(curl -fsSL "$GO_DL/?mode=json" | python3 -c '
import json, sys
arch = sys.argv[1]
rel = json.load(sys.stdin)[0]
f = next(f for f in rel["files"] if f["os"] == "linux" and f["arch"] == arch and f["kind"] == "archive")
print(rel["version"], f["sha256"])' "$GOARCH") || die "无法获取 Go 版本信息（检查网络，或换 MIRROR=global 重试）"
  read -r GOVER GOSHA <<<"$goinfo"
  say "下载 $GOVER（$GOARCH）"
  tmp=$(mktemp -d)
  # golang.google.cn 和 go.dev 都会跳转到 dl.google.com，国内常常连不上，
  # 所以国内模式优先从阿里云、中科大的 Go 镜像下载，最后才试官方地址。
  if [ "$MIRROR" = "cn" ]; then
    GO_SRCS="https://mirrors.aliyun.com/golang https://mirrors.ustc.edu.cn/golang $GO_DL"
  else
    GO_SRCS="$GO_DL"
  fi
  got=0
  for src in $GO_SRCS; do
    echo "尝试 $src"
    if curl -fL --connect-timeout 15 --progress-bar -o "$tmp/go.tgz" "$src/$GOVER.linux-$GOARCH.tar.gz" \
       && echo "$GOSHA  $tmp/go.tgz" | sha256sum -c --quiet -; then
      got=1; break
    fi
    echo "这个地址不行，换下一个"
  done
  [ $got -eq 1 ] || die "所有地址都下载失败。镜像可能还没同步 $GOVER，可以稍后再试"
  $SUDO rm -rf /usr/local/go
  $SUDO tar -C /usr/local -xzf "$tmp/go.tgz"
  rm -rf "$tmp"
fi

# ---------- 3. Node.js ----------
need_node=1
if command -v node >/dev/null; then
  nm=$(node -v | sed 's/^v//; s/\..*//')
  if command -v npm >/dev/null && [ "$nm" -ge 20 ]; then need_node=0; say "已安装 Node $(node -v)，跳过"; fi
fi
if [ $need_node -eq 1 ]; then
  say "下载 Node.js $NODE_MAJOR（$NODEARCH）"
  base="$NODE_DL/latest-v$NODE_MAJOR.x"
  sums=$(curl -fsSL "$base/SHASUMS256.txt")
  file=$(printf '%s\n' "$sums" | awk -v a="linux-$NODEARCH.tar.xz" '$2 ~ a"$" {print $2; exit}')
  [ -n "$file" ] || die "找不到 Node 安装包"
  tmp=$(mktemp -d)
  curl -fL --progress-bar -o "$tmp/$file" "$base/$file"
  (cd "$tmp" && printf '%s\n' "$sums" | grep " $file\$" | sha256sum -c -) || die "Node 安装包校验失败"
  $SUDO rm -rf /usr/local/node
  $SUDO mkdir -p /usr/local/node
  $SUDO tar -C /usr/local/node --strip-components=1 -xJf "$tmp/$file"
  rm -rf "$tmp"
fi

# ---------- 4. 环境变量 ----------
say "写入环境变量 /etc/profile.d/agentgate-dev.sh"
$SUDO tee /etc/profile.d/agentgate-dev.sh >/dev/null <<EOF
export PATH="/usr/local/go/bin:/usr/local/node/bin:\$HOME/go/bin:\$PATH"
export GOPROXY="$GOPROXY_VAL"
EOF
export PATH="/usr/local/go/bin:/usr/local/node/bin:$PATH"
export GOPROXY="$GOPROXY_VAL"
npm config set registry "$NPM_REG" >/dev/null

say "完成，版本如下："
git --version
tmux -V
go version
echo "node $(node -v)  npm $(npm -v)"
cat <<'EOF'

下一步：
  1. 重新登录一次 shell（或执行 source /etc/profile.d/agentgate-dev.sh），让 PATH 生效
  2. 在项目目录执行：make run
  3. 按日志里打印的链接创建管理员

可选：在虚拟机上安装 Claude Code（需要能访问 Anthropic 服务）：
  npm install -g @anthropic-ai/claude-code
EOF
