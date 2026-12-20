// cmd/release 生成 Agent 版本清单（由 make build-agents 调用）。
//
//	go run ./cmd/release -dir data/bin -version 0.4.0 -build-time 2026-12-20T10:00:00+08:00
package main

import (
	"flag"
	"fmt"
	"log"

	"falconpulse/internal/buildinfo"
	"falconpulse/internal/release"
)

func main() {
	dir := flag.String("dir", "data/bin", "Agent 二进制所在目录")
	version := flag.String("version", buildinfo.Version, "清单里的 Agent 版本号")
	buildTime := flag.String("build-time", buildinfo.BuildTime, "清单里的构建时间（RFC3339）")
	flag.Parse()

	m, err := release.Write(*dir, *version, *buildTime)
	if err != nil {
		log.Fatalf("写入 %s 失败: %v", release.ManifestName, err)
	}
	fmt.Printf("已生成 %s/%s：version=%s build_time=%s arches=%v\n", *dir, release.ManifestName, m.Version, m.BuildTime, m.Arches())
	if m.Empty() {
		fmt.Printf("警告: %s 下没有 %s<os>-<arch> 二进制，界面将无法一键升级\n", *dir, release.BinaryPrefix)
	}
}
