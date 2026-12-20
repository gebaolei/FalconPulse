// Package buildinfo 提供 Server 与 Agent 共享的构建版本信息。
//
// 版本号来源：仓库根目录 VERSION 文件 → Makefile 通过 -ldflags -X 注入
// （不用 git describe，发版号手工控制）。不走 make（go run / go build）时为 "dev"。
package buildinfo

import (
	"runtime"
	"strconv"

	"falconpulse/internal/protocol"
)

var (
	// Version 语义化版本号，不带 v 前缀，例如 0.4.0
	Version = "dev"
	// BuildTime RFC3339 构建时间，用于判断“同一版本号但重新编译”的情况
	BuildTime = "unknown"
)

// Stamp 把自身构建信息写入 HostInfo。
// Agent 在 hello 时调用；Server 的内置自监控节点同样调用，便于界面上区分
// 「内置自监控」与服务端发布的 Agent 版本。已有字段不会被覆盖。
func Stamp(h *protocol.HostInfo) *protocol.HostInfo {
	if h == nil {
		return nil
	}
	if h.AgentVersion == "" {
		h.AgentVersion = Version
	}
	if h.AgentBuildTime == "" {
		h.AgentBuildTime = BuildTime
	}
	if h.AgentArch == "" {
		h.AgentArch = AgentArch()
	}
	if h.AgentProtocol == 0 {
		h.AgentProtocol = protocol.ProtocolVersion
	}
	return h
}

// AgentArch 返回 Go 形态的 "linux/amd64"，与 data/bin 下的文件命名一致
func AgentArch() string {
	return runtime.GOOS + "/" + runtime.GOARCH
}

// String 人类可读的构建信息，用于启动日志
func String() string {
	return Version + " (" + AgentArch() + ", built " + BuildTime + ", proto " +
		strconv.Itoa(protocol.ProtocolVersion) + ")"
}
