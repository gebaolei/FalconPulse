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
TMP_PATH="${BIN_PATH}.tmp.$$"
SERVICE_PATH="/etc/systemd/system/falconpulse-agent.service"

# 境外机器直连国内服务器常常只有几 KB/s，可以用镜像/GitHub Release 地址覆盖：
#   curl -fsSL https://<server>/pulse/install.sh | sudo FP_AGENT_URL=https://.../falconpulse-agent-linux-arm64 bash -s -- <TOKEN>
# 用 FP_AGENT_URL 时请自己确认来源可信（这个路径不做 sha256 比对）。
AGENT_URL="${FP_AGENT_URL:-${SERVER_URL}/downloads/falconpulse-agent-${OS}-${GOARCH}}"

cleanup() {
  rm -f "$TMP_PATH"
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

mkdir -p "$INSTALL_DIR"
echo "正在下载 falconpulse-agent (${OS}/${GOARCH})..."
: > "$TMP_PATH"
download "$AGENT_URL" "$TMP_PATH"
chmod +x "$TMP_PATH"
# 断点续传拼坏、或下到一半被截断时在这里就拦住，别让 systemd 拉起一个半截的二进制
if ! "$TMP_PATH" -print-version >/dev/null 2>&1; then
  echo "下载到的文件跑不起来（可能传输被截断），已放弃安装；重跑一次安装命令即可。"
  exit 1
fi
mv -f "$TMP_PATH" "$BIN_PATH"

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
