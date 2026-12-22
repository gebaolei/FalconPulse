package main

import (
	"fmt"
	"strings"
)

func renderInstallScript(serverURL string) string {
	serverURL = strings.TrimRight(serverURL, "/")
	return fmt.Sprintf(`#!/usr/bin/env bash
set -euo pipefail

TOKEN="${1:-}"
SERVER_URL="%s"

if [[ -z "$TOKEN" ]]; then
  echo "用法: curl -fsSL ${SERVER_URL}/install.sh | sudo bash -s -- <NODE_TOKEN>"
  exit 1
fi

ARCH="$(uname -m)"
case "$ARCH" in
  x86_64|amd64) GOARCH="amd64" ;;
  aarch64|arm64) GOARCH="arm64" ;;
  *) echo "不支持的架构: $ARCH"; exit 1 ;;
esac

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
if [[ "$OS" != "linux" ]]; then
  echo "当前一键脚本仅支持 Linux systemd 环境，检测到: $OS"
  exit 1
fi

INSTALL_DIR="/opt/falconpulse"
BIN_PATH="${INSTALL_DIR}/falconpulse-agent"
STAGE_PATH="${BIN_PATH}.tmp.$$"
SERVICE_PATH="/etc/systemd/system/falconpulse-agent.service"
TMP_PATH="$(mktemp /tmp/fp-agent.XXXXXX)"
TMP_VER="/tmp/fp-agent-ver.$$"
TMP_SUMS="/tmp/fp-agent-sums.$$"
TMP_VOUT="/tmp/fp-agent-out.$$"

# 下载来源优先级：
#   FP_AGENT_URL=...    只用这个地址（自己保证来源可信，这条路径不做 sha256 比对）
#   FP_SOURCE=server    只从 falconPulse 服务端 downloads 目录拉
#   FP_SOURCE=github    只从 GitHub Release 拉，失败就直接退出
#   默认 auto           先试 GitHub Release，不通 / 太慢 / 校验不过再回服务端
SOURCE="${FP_SOURCE:-auto}"
# 自己的 fork 换仓库名：FP_GH_REPO=you/Repo
GH_REPO="${FP_GH_REPO:-gebaolei/FalconPulse}"
# GitHub 单次尝试的总时长上限（秒）。境内机器到 GitHub 常常只有几十 KB/s 甚至卡死，
# 而自己服务器是 MB/s 级 —— 配合上面的低速熔断，一般十几秒就换路径，不会干等。
GH_MAX_TIME="${FP_GH_MAX_TIME:-120}"
# FP_DRY=1：只解析来源 + 下载校验，不写 /opt、不动 systemd
DRY="${FP_DRY:-0}"
AGENT_FROM=""
GH_VER=""

# 境外机器直连国内服务器常常只有几 KB/s，可以用镜像/GitHub Release 地址覆盖：
#   curl -fsSL https://<server>/pulse/install.sh | sudo FP_AGENT_URL=https://.../falconpulse-agent-linux-arm64 bash -s -- <TOKEN>
# 用 FP_AGENT_URL 时请自己确认来源可信（这个路径不做 sha256 比对）。
AGENT_URL="${FP_AGENT_URL:-${SERVER_URL}/downloads/falconpulse-agent-${OS}-${GOARCH}}"

cleanup() {
  rm -f "$TMP_PATH" "$TMP_VER" "$TMP_SUMS" "$TMP_VOUT" "$STAGE_PATH"
}
trap cleanup EXIT

# 跨境链路上常常只有几 KB/s 且会中途 RST：失败就重试，并用 Range 断点续传；
# 连续 60s 低于 2KB/s 就当这条路径没戏，直接断开重连而不是干耗 10 分钟。
# 注意 --compressed 不能与 -C - 同时用（压缩流上的 Range 偏移不可靠）。
download() {
  local url="$1" dest="$2" try=0 resume="-C -" got
  until curl -fSL --connect-timeout 10 --retry 1 --retry-delay 2 --speed-limit 2000 --speed-time 60 $resume "$url" -o "$dest"; do
    try=$((try + 1))
    got=$(wc -c < "$dest" 2>/dev/null || echo 0)
    if [ "$try" -ge 6 ]; then
      echo "下载失败（已重试 $try 次，最后一次停在 $got 字节）：$url"
      echo "跨境弱网可以先手动把文件续传下来，再重跑一次安装命令："
      echo "  curl -fSL -C - --speed-limit 2000 --speed-time 60 '$url' -o /tmp/falconpulse-agent"
      exit 1
    fi
    # 一开始就连 Range 都用不上（代理不支持）时，退回整文件重下
    if [ -n "$resume" ] && [ "$got" -eq 0 ]; then resume=""; fi
    echo "下载中断（已下 $got 字节），第 $try 次重试：$([ -n "$resume" ] && echo 断点续传 || echo 从头重下)..."
    sleep 2
  done
}

# 探一个小文件（版本号、校验清单）。拿不到就返回非 0，绝不卡住安装。
# 实测国内机器：github.com 本身一两秒就有响应，raw.githubusercontent.com 却常常
# TCP/TLS 直接卡死 —— 所以 connect 只给 4s、总时长 6s，探不着就赶紧换路径。
fetch_small() {
  curl -fsSL --connect-timeout 4 --max-time 6 "$1" -o "$2" 2>/dev/null
}

# GitHub 上的最新版本号：优先 Release 资产里的 VERSION（和二进制同源，不会错位），
# 再退回仓库 main 分支的 VERSION 文件（旧 Release 没带 VERSION 资产时照样能用）
github_version() {
  local u v
  for u in "https://github.com/${GH_REPO}/releases/latest/download/VERSION" \
           "https://raw.githubusercontent.com/${GH_REPO}/main/VERSION"; do
    if fetch_small "$u" "$TMP_VER"; then
      v="$(tr -d '[:space:]' < "$TMP_VER")"
      if [[ "$v" =~ ^[0-9]+\.[0-9]+\.[0-9]+([.-][A-Za-z0-9]+)?$ ]]; then
        echo "$v"
        return 0
      fi
    fi
  done
  return 1
}

# 从 GitHub Release 取一份，并且自己证明自己是干净的：版本号对得上、
# sha256sums.txt 对得上、二进制跑得起来 —— 任何一步不对都算失败，交给服务端兜底
try_github() {
  local file="falconpulse-agent-${OS}-${GOARCH}" want got reported
  GH_VER="$(github_version)" || { echo "拿不到 GitHub 上的版本号（${GH_REPO}），改用服务端"; return 1; }
  if ! fetch_small "https://github.com/${GH_REPO}/releases/download/v${GH_VER}/sha256sums.txt" "$TMP_SUMS"; then
    echo "GitHub 上没有 v${GH_VER} 的 sha256sums.txt（VERSION 可能领先于已发布的 Release），改用服务端"
    return 1
  fi
  want="$(awk -v f="$file" '$2==f{print $1}' "$TMP_SUMS")"
  if [ -z "$want" ]; then
    echo "v${GH_VER} 的校验清单里没有 ${file}，改用服务端"
    return 1
  fi
  echo "先试 GitHub Release：v${GH_VER} 的 ${file}（限时 ${GH_MAX_TIME}s，低于 30KB/s 持续 8s 就放弃）..."
  : > "$TMP_PATH"
  # 实测国内机器拿到 302 之后会卡在 objects.githubusercontent.com 上（0 字节）。光靠
  # --max-time 要干满时限，再叠 --retry 就是六七分钟；--speed-limit/--speed-time
  # 让它在十几秒内认输、回落服务端。重试只留给服务端那条路径（那边才有续传的意义）。
  if ! curl -fSL --connect-timeout 8 --retry 0 --speed-limit 30000 --speed-time 8 --max-time "$GH_MAX_TIME" \
       "https://github.com/${GH_REPO}/releases/download/v${GH_VER}/${file}" -o "$TMP_PATH"; then
    echo "GitHub 拉不通或太慢（低于 30KB/s 或超过 ${GH_MAX_TIME}s），改用服务端..."
    return 1
  fi
  if command -v sha256sum >/dev/null 2>&1; then
    got="$(sha256sum "$TMP_PATH" | awk '{print $1}')"
    if [ -n "$got" ] && [ "$got" != "$want" ]; then
      echo "GitHub 文件校验不一致（${got} ≠ ${want}），改用服务端..."
      return 1
    fi
  else
    echo "（本机没有 sha256sum，跳过 GitHub 的哈希比对）"
  fi
  chmod +x "$TMP_PATH"
  reported="$("$TMP_PATH" -print-version 2>/dev/null | awk '{print $1}')"
  if [ "$reported" != "$GH_VER" ]; then
    echo "下载到的是 ${reported}，和期望的 ${GH_VER} 对不上，改用服务端..."
    return 1
  fi
  AGENT_FROM="github:v${GH_VER}"
  echo "GitHub Release 校验通过，就用 v${GH_VER}"
  return 0
}

# 解析来源：返回 0 表示文件已经在 $TMP_PATH 里且校验过，返回 1 表示还要从服务端拉
resolve_source() {
  case "$SOURCE" in
    server)
      return 1 ;;
    github)
      try_github || { echo "FP_SOURCE=github，但 GitHub 拉取失败，已退出（去掉 FP_SOURCE 可自动回落服务端）"; exit 1; }
      return 0 ;;
    auto)
      if [ -n "${FP_AGENT_URL:-}" ]; then
        AGENT_FROM="FP_AGENT_URL"
        return 1
      fi
      try_github && return 0
      return 1 ;;
    *)
      echo "FP_SOURCE 只能是 auto / server / github，当前为：$SOURCE"
      exit 1 ;;
  esac
}

if ! resolve_source; then
  if [ "$AGENT_FROM" = "FP_AGENT_URL" ]; then
    echo "正在从 FP_AGENT_URL 指定的地址下载 falconpulse-agent..."
  else
    echo "正在从 falconPulse 服务端下载 falconpulse-agent (${OS}/${GOARCH})..."
  fi
  : > "$TMP_PATH"
  download "$AGENT_URL" "$TMP_PATH"
fi
chmod +x "$TMP_PATH"
# 断点续传拼坏、或下到一半被截断时在这里就拦住，别让 systemd 拉起一个半截的二进制
if ! "$TMP_PATH" -print-version > "$TMP_VOUT" 2>/dev/null; then
  echo "下载到的文件跑不起来（可能传输被截断），已放弃安装；重跑一次安装命令即可。"
  exit 1
fi
echo "来源：${AGENT_FROM:-server}｜$(tr -d '\n' < "$TMP_VOUT")"
if [ "$DRY" = "1" ]; then
  echo "FP_DRY=1：只下载校验，没写 ${INSTALL_DIR}，也没动 systemd。"
  exit 0
fi
mkdir -p "$INSTALL_DIR"
# 先落到与 BIN_PATH 同目录的临时文件再原子 mv，避免跨文件系统替换运行中二进制时报 Text file busy
cp -f "$TMP_PATH" "$STAGE_PATH"
chmod +x "$STAGE_PATH"
mv -f "$STAGE_PATH" "$BIN_PATH"

cat > "$SERVICE_PATH" <<EOF
[Unit]
Description=falconPulse Server Probe Agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=${BIN_PATH} -server ${SERVER_URL} -token ${TOKEN}
Restart=always
RestartSec=5
User=root

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable falconpulse-agent >/dev/null 2>&1 || true
systemctl restart falconpulse-agent
echo "falconpulse-agent 安装/升级并启动成功！可用 systemctl status falconpulse-agent 查看状态。"
`, serverURL)
}
