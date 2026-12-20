package release

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"falconpulse/internal/buildinfo"
	"falconpulse/internal/protocol"
)

func wantSHA(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func putAgent(t *testing.T, dir, arch, content string) string {
	t.Helper()
	path := filepath.Join(dir, DownloadName(arch))
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

func TestLoadDiscoversBinariesAndComputesSHA(t *testing.T) {
	dir := t.TempDir()
	amd64 := putAgent(t, dir, "linux/amd64", "agent-amd64-content")
	arm64 := putAgent(t, dir, "linux/arm64", "agent-arm64-xxxxxxxx")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("noise"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 命名不合规（缺架构段）应被忽略
	if err := os.WriteFile(filepath.Join(dir, BinaryPrefix+"linux"), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	ResetCache()

	m := Load(dir)
	if m.Version != buildinfo.Version {
		t.Fatalf("无清单时应退回编译版本: got %q want %q", m.Version, buildinfo.Version)
	}
	if m.Protocol != protocol.ProtocolVersion {
		t.Fatalf("protocol = %d", m.Protocol)
	}
	if got := m.Arches(); len(got) != 2 || got[0] != "linux/amd64" || got[1] != "linux/arm64" {
		t.Fatalf("架构列表不符: %v", got)
	}

	f, ok := m.For("linux/amd64")
	if !ok {
		t.Fatalf("缺少 linux/amd64")
	}
	if f.SHA256 != wantSHA(t, amd64) || f.Size != int64(len("agent-amd64-content")) {
		t.Fatalf("sha256/size 不对: %+v", f)
	}
	if f, ok := m.For("linux/arm64"); !ok || f.SHA256 != wantSHA(t, arm64) {
		t.Fatalf("arm64 sha 不对: %+v", f)
	}
	if _, ok := m.For("windows/amd64"); ok {
		t.Fatalf("不存在的架构不该命中")
	}
	if DownloadPath("linux/amd64") != "/downloads/falconpulse-agent-linux-amd64" {
		t.Fatalf("下载路径拼接不对: %s", DownloadPath("linux/amd64"))
	}
}

func TestWriteThenLoadUsesManifestVersion(t *testing.T) {
	dir := t.TempDir()
	putAgent(t, dir, "linux/amd64", "v1")
	ResetCache()

	m, err := Write(dir, "9.9.9", "2026-01-01T00:00:00+08:00")
	if err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	if len(m.Arches()) != 1 {
		t.Fatalf("清单里应有 1 个架构: %v", m.Arches())
	}

	raw, err := os.ReadFile(filepath.Join(dir, ManifestName))
	if err != nil {
		t.Fatalf("manifest 未落盘: %v", err)
	}
	var disk Manifest
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatalf("manifest 解析失败: %v", err)
	}
	if disk.Version != "9.9.9" || disk.BuildTime != "2026-01-01T00:00:00+08:00" {
		t.Fatalf("清单内容不对: %+v", disk)
	}

	// 之后 Load 用清单里的版本（往 data/bin 扔别人的二进制也能标对），但 sha 仍按磁盘内容算
	got := Load(dir)
	if got.Version != "9.9.9" || got.BuildTime != "2026-01-01T00:00:00+08:00" {
		t.Fatalf("未采用清单版本: %+v", got)
	}
	f, _ := got.For("linux/amd64")
	if f.SHA256 != wantSHA(t, filepath.Join(dir, DownloadName("linux/amd64"))) {
		t.Fatalf("sha 未按实际内容计算")
	}

	// 二进制被替换但没重新生成清单：sha 必须跟着变，否则 Agent 会拿旧校验值失败
	putAgent(t, dir, "linux/amd64", "v2-longer-content")
	after := Load(dir)
	f2, _ := after.For("linux/amd64")
	if f2.SHA256 == f.SHA256 {
		t.Fatalf("内容变了 sha 没变，缓存没按 mtime+size 失效")
	}
	if after.Version != "9.9.9" {
		t.Fatalf("版本应继续取清单: %q", after.Version)
	}
}

func TestLoadFallbackDirsAndMissingDir(t *testing.T) {
	primary := t.TempDir()
	fallback := t.TempDir()
	putAgent(t, primary, "linux/amd64", "primary-amd64")
	putAgent(t, fallback, "linux/arm64", "fallback-arm64")
	putAgent(t, fallback, "linux/amd64", "fallback-amd64")
	ResetCache()

	m := Load(primary, filepath.Join(t.TempDir(), "nope"), fallback)
	if len(m.Files) != 2 {
		t.Fatalf("回退目录应补齐架构: %v", m.Arches())
	}
	// 同名架构以先出现的目录为准
	f, _ := m.For("linux/amd64")
	if f.SHA256 != wantSHA(t, filepath.Join(primary, DownloadName("linux/amd64"))) {
		t.Fatalf("主目录应优先生效")
	}

	missing := Load(filepath.Join(t.TempDir(), "nope"))
	if !missing.Empty() {
		t.Fatalf("目录缺失时应为空清单而不是报错: %+v", missing.Files)
	}
	if missing.Version == "" {
		t.Fatalf("空清单也应带版本号")
	}
}

func TestFileMetaCacheStableAndInvalidated(t *testing.T) {
	dir := t.TempDir()
	path := putAgent(t, dir, "linux/amd64", "aaa")
	ResetCache()

	first, err := fileMeta(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := fileMeta(path)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("同一内容两次结果应一致（命中缓存）: %+v vs %+v", first, second)
	}
}
