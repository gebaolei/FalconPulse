package main

import (
	"testing"

	"falconpulse/internal/hub"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.3.0", "0.4.0", -1},
		{"0.4.0", "0.4.0", 0},
		{"0.4.1", "0.4.0", 1},
		{"0.9.9", "1.0.0", -1},
		{"v0.4.0", "0.4.0", 0},
		{"0.4", "0.4.0", -1}, // 段数少的按更旧处理
		{"0.4.0-dev", "0.4.0", 1},
		{"", "0.1.0", -1},
	}
	for _, c := range cases {
		if got := compareVersions(c.a, c.b); got != c.want {
			t.Fatalf("compareVersions(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
	// 自反性：a<b 必须 b>a
	for _, c := range cases {
		if compareVersions(c.b, c.a) != -c.want {
			t.Fatalf("compareVersions 不自洽: %q / %q", c.a, c.b)
		}
	}
}

func TestUpgradeEligible(t *testing.T) {
	const target = "0.5.0"
	const relBuild = "2026-12-20T11:00:00+08:00"

	cases := []struct {
		name         string
		current      string
		currentBuild string
		target       string
		targetBuild  string
		want         bool
	}{
		{"版本落后", "0.4.0", "2026-12-20T10:00:00+08:00", target, relBuild, true},
		{"旧版没报版本", "", "unknown", target, relBuild, true},
		{"节点跑的是 dev 编译", "dev", "unknown", target, relBuild, true},
		{"同版本但服务器上是新构建", "0.5.0", "2026-12-20T10:00:00+08:00", target, relBuild, true},
		{"完全一致", "0.5.0", relBuild, target, relBuild, false},
		{"同版本但节点构建更新", "0.5.0", "2026-12-20T12:00:00+08:00", target, relBuild, false},
		{"版本更高不做降级", "1.2.0", "2026-12-20T12:00:00+08:00", target, relBuild, false},
		{"同版本且构建时间比不了", "0.5.0", "unknown", target, relBuild, false},
		{"清单没有构建时间", "0.5.0", "2026-12-20T10:00:00+08:00", target, "", false},
	}
	for _, c := range cases {
		got, why := upgradeEligible(c.current, c.currentBuild, c.target, c.targetBuild)
		if got != c.want {
			t.Fatalf("%s: got %v (%s), want %v", c.name, got, why, c.want)
		}
		if !got && why == "" {
			t.Fatalf("%s: 不给升级时必须说明原因", c.name)
		}
	}

	// 直接 go build 的产物（版本号 dev / unknown）不该提示升级
	if ok, _ := upgradeEligible("0.4.0", "2026-01-01T00:00:00+08:00", "dev", relBuild); ok {
		t.Fatalf("dev 版本不该判成可升级")
	}
	if ok, _ := upgradeEligible("0.4.0", "2026-01-01T00:00:00+08:00", "unknown", relBuild); ok {
		t.Fatalf("unknown 版本不该判成可升级")
	}
}

func TestUpgradeConfirmed(t *testing.T) {
	const (
		newBuild = "2026-12-20T11:00:00+08:00"
		oldBuild = "2026-12-20T10:00:00+08:00"
	)

	// 跨版本升级：版本 + 构建时间都对上
	p := upgradePlanResult{Target: "0.5.0", TargetTime: newBuild, From: "0.4.0", FromTime: oldBuild}
	if !upgradeConfirmed(hub.AgentBuildInfo{Online: true, Version: "0.5.0", Build: newBuild}, p) {
		t.Fatalf("版本与构建都对上应判定成功")
	}
	// 版本对上了但构建还是老的（其实没换二进制）→ 不算成功
	if upgradeConfirmed(hub.AgentBuildInfo{Online: true, Version: "0.5.0", Build: oldBuild}, p) {
		t.Fatalf("构建没变不该判定成功")
	}
	// 离线时什么都不算
	if upgradeConfirmed(hub.AgentBuildInfo{Online: false, Version: "0.5.0", Build: newBuild}, p) {
		t.Fatalf("离线不该判定成功")
	}

	// 同版本重刷：版本号不变，只能靠构建时间确认
	p2 := upgradePlanResult{Target: "0.5.0", TargetTime: newBuild, From: "0.5.0", FromTime: oldBuild}
	if !upgradeConfirmed(hub.AgentBuildInfo{Online: true, Version: "0.5.0", Build: newBuild}, p2) {
		t.Fatalf("同版本重刷应靠构建时间确认")
	}
	// 清单时间戳与二进制不同步：换了构建也算到位
	if !upgradeConfirmed(hub.AgentBuildInfo{Online: true, Version: "0.5.0", Build: "2026-12-20T12:30:00+08:00"}, p2) {
		t.Fatalf("换了构建就该算到位，别卡在清单时间戳上")
	}
	if upgradeConfirmed(hub.AgentBuildInfo{Online: true, Version: "0.5.0", Build: oldBuild}, p2) {
		t.Fatalf("同版本但构建没变，不该算到位")
	}
}

func TestBuildTimeHelpers(t *testing.T) {
	if _, ok := parseBuildTime("unknown"); ok {
		t.Fatalf("unknown 应视为不可用")
	}
	if _, ok := parseBuildTime(""); ok {
		t.Fatalf("空值应视为不可用")
	}
	if _, ok := parseBuildTime("2026-12-20 11:00"); ok {
		t.Fatalf("非 RFC3339 应视为不可用")
	}
	if got, ok := compareBuildTimes("2026-12-20T10:00:00+08:00", "2026-12-20T11:00:00+08:00"); !ok || got != -1 {
		t.Fatalf("构建时间比较不对: %d %v", got, ok)
	}
	if _, ok := compareBuildTimes("unknown", "2026-12-20T11:00:00+08:00"); ok {
		t.Fatalf("时间不可用时不该给结论")
	}
	if orUnknownTime("unknown") != "未知" || orUnknownTime("") != "未知" {
		t.Fatalf("展示兜底不对")
	}
	if orUnknown("") != "未知（旧版）" || orUnknown("0.4.0") != "v0.4.0" {
		t.Fatalf("版本展示兜底不对")
	}
}

// Agent 升级的 GitHub 兜底地址：缺任何一段就不给，宁可不兜底也别拼出废地址
func TestGitHubAssetURL(t *testing.T) {
	cases := []struct {
		name    string
		repo    string
		version string
		file    string
		want    string
	}{
		{"正常", "gebaolei/FalconPulse", "0.6.1", "falconpulse-agent-linux-amd64", "https://github.com/gebaolei/FalconPulse/releases/download/v0.6.1/falconpulse-agent-linux-amd64"},
		{"留空就不兜底", "", "0.6.1", "falconpulse-agent-linux-amd64", ""},
		{"没版本号", "gebaolei/FalconPulse", "", "x", ""},
		{"没文件名", "gebaolei/FalconPulse", "0.6.1", "", ""},
		{"只有 owner", "gebaolei", "0.6.1", "x", ""},
	}
	for _, c := range cases {
		if got := githubAssetURL(c.repo, c.version, c.file); got != c.want {
			t.Fatalf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}
