.PHONY: web server agent build-agents build dist version clean

# 版本号来源：仓库根目录 VERSION 文件（不用 git describe：发版号手工控制，go run 时为 dev）
VERSION := $(shell cat VERSION 2>/dev/null | tr -d ' \n')
VERSION := $(if $(VERSION),$(VERSION),dev)
# 只展开一次：写成 ?= $(shell ...) 会递归展开，导致同一次 make 里各目标的时间戳不同，
# 界面上会出现“同版本但构建时间不同”的伪落后。BUILD_TIME 仍可用环境变量或命令行覆盖。
BUILD_TIME := $(if $(BUILD_TIME),$(BUILD_TIME),$(shell date -Iseconds 2>/dev/null || echo unknown))

# 注入构建信息，Agent 上报版本号与 data/bin 清单都用它
LDFLAGS := -s -w -X falconpulse/internal/buildinfo.Version=$(VERSION) -X falconpulse/internal/buildinfo.BuildTime=$(BUILD_TIME)

version:
	@echo $(VERSION)

web:
	npm --prefix web run build

server: web
	CGO_ENABLED=0 go build -trimpath -ldflags="$(LDFLAGS)" -o bin/falconpulse-server ./cmd/server

agent:
	CGO_ENABLED=0 go build -trimpath -ldflags="$(LDFLAGS)" -o bin/falconpulse-agent ./cmd/agent

# 供后台一键安装 / 手动升级下载的 Linux 二进制
build-agents:
	mkdir -p data/bin
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="$(LDFLAGS)" -o data/bin/falconpulse-agent-linux-amd64 ./cmd/agent
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="$(LDFLAGS)" -o data/bin/falconpulse-agent-linux-arm64 ./cmd/agent
	go run ./cmd/release -dir data/bin -version $(VERSION) -build-time "$(BUILD_TIME)"

build: server agent build-agents

# 发版产物：server 与 agent 的 linux amd64/arm64 + Agent 清单 + sha256 + VERSION，全部进 dist/
# CI 与本地发版用同一条命令：make dist VERSION=0.6.0 BUILD_TIME=2026-12-20T02:00:00Z
dist: web
	mkdir -p dist data/bin
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="$(LDFLAGS)" -o dist/falconpulse-server-linux-amd64 ./cmd/server
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="$(LDFLAGS)" -o dist/falconpulse-server-linux-arm64 ./cmd/server
	$(MAKE) build-agents BUILD_TIME="$(BUILD_TIME)"
	cp data/bin/falconpulse-agent-linux-amd64 data/bin/falconpulse-agent-linux-arm64 data/bin/manifest.json dist/
	# VERSION 作为 Release 资产一起发：install.sh 先探 GitHub 上的版本号，
	# 用 $(VERSION) 而不是 cat VERSION —— CI 是拿 tag 覆盖 VERSION 的，写文件内容会错位
	echo $(VERSION) > dist/VERSION
	cd dist && rm -f sha256sums.txt && sha256sum falconpulse-server-linux-* falconpulse-agent-linux-* manifest.json VERSION > sha256sums.txt

clean:
	rm -rf bin cmd/server/dist dist
