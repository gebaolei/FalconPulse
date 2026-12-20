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

cleanup() {
  rm -f "$TMP_PATH"
}
trap cleanup EXIT

mkdir -p "$INSTALL_DIR"
echo "正在下载 falconpulse-agent (${OS}/${GOARCH})..."
curl -fsSL "${SERVER_URL}/downloads/falconpulse-agent-${OS}-${GOARCH}" -o "$TMP_PATH"
chmod +x "$TMP_PATH"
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
