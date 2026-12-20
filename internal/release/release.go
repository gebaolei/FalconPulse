// Package release 负责发现服务器上可下载的 Agent 二进制，并给出版本号与 sha256。
//
// 约定（与一键安装脚本、下载路由一致）：
//
//	data/bin/falconpulse-agent-<goos>-<goarch>      例如 falconpulse-agent-linux-amd64
//	data/bin/manifest.json                          make build-agents 生成的版本清单
//
// 版本号优先取 manifest.json，这样往 data/bin 里扔别人编译的二进制也能标对版本；
// sha256 始终按磁盘上的实际内容即时计算（按 mtime+size 缓存），避免清单过期时校验失败。
package release

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"falconpulse/internal/buildinfo"
	"falconpulse/internal/protocol"
)

// BinaryPrefix 下载文件名前缀
const BinaryPrefix = "falconpulse-agent-"

// ManifestName 版本清单文件名
const ManifestName = "manifest.json"

// FileMeta 单个架构的下载信息
type FileMeta struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	// Path 站内下载路径（不含统一 URL 前缀），前端用 absoluteAppURL 补全，Agent 用自己的 -server 基址解析
	Path string `json:"path"`
}

// Manifest 服务器上发布的 Agent 版本信息
type Manifest struct {
	Version     string              `json:"version"`
	BuildTime   string              `json:"build_time"`
	Protocol    int                 `json:"protocol"`
	GeneratedAt int64               `json:"generated_at"`
	Files       map[string]FileMeta `json:"files"` // key 形如 linux/amd64
}

// Load 扫描给定目录（按顺序，先匹配到的架构生效），得到当前可发布的 Agent 版本。
// 目录不存在或没有二进制时也会返回一个非 nil 结果，Files 为空即“服务器上没有可下载的 Agent”。
func Load(dirs ...string) *Manifest {
	m := &Manifest{
		Version:   buildinfo.Version,
		BuildTime: buildinfo.BuildTime,
		Protocol:  protocol.ProtocolVersion,
		Files:     map[string]FileMeta{},
	}

	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		if fm, ok := readManifestFile(filepath.Join(dir, ManifestName)); ok {
			if fm.Version != "" {
				m.Version = fm.Version
			}
			if fm.BuildTime != "" {
				m.BuildTime = fm.BuildTime
			}
			if fm.Protocol > 0 {
				m.Protocol = fm.Protocol
			}
			break // 版本只看主目录，回退目录仅补二进制
		}
	}

	seen := map[string]bool{}
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			arch := archOf(e.Name())
			if arch == "" || seen[arch] {
				continue
			}
			meta, err := fileMeta(filepath.Join(dir, e.Name()))
			if err != nil {
				continue
			}
			seen[arch] = true
			meta.Path = DownloadPath(arch)
			m.Files[arch] = meta
		}
	}

	m.GeneratedAt = time.Now().Unix()
	return m
}

// Write 生成（或刷新）dir/manifest.json，供外部工具与人工核对
func Write(dir, version, buildTime string) (*Manifest, error) {
	m := Load(dir)
	if v := strings.TrimSpace(version); v != "" {
		m.Version = v
	}
	if bt := strings.TrimSpace(buildTime); bt != "" {
		m.BuildTime = bt
	}
	m.GeneratedAt = time.Now().Unix()

	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestName), append(b, '\n'), 0o644); err != nil {
		return nil, err
	}
	return m, nil
}

// For 返回指定架构（形如 linux/amd64）的下载信息
func (m *Manifest) For(arch string) (FileMeta, bool) {
	if m == nil || m.Files == nil {
		return FileMeta{}, false
	}
	f, ok := m.Files[strings.TrimSpace(arch)]
	return f, ok
}

// Arches 返回已就绪的架构列表（排序后展示稳定）
func (m *Manifest) Arches() []string {
	if m == nil {
		return nil
	}
	out := make([]string, 0, len(m.Files))
	for k := range m.Files {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Empty 表示服务器上没有任何可下载的 Agent 二进制
func (m *Manifest) Empty() bool {
	return m == nil || len(m.Files) == 0
}

// DownloadName 架构 → 下载文件名
func DownloadName(arch string) string {
	return BinaryPrefix + strings.ReplaceAll(strings.TrimSpace(arch), "/", "-")
}

// DownloadPath 架构 → 站内下载路径（不含统一 URL 前缀，由调用方拼接）
func DownloadPath(arch string) string {
	return "/downloads/" + DownloadName(arch)
}

func archOf(name string) string {
	if !strings.HasPrefix(name, BinaryPrefix) || name == ManifestName {
		return ""
	}
	rest := strings.TrimPrefix(name, BinaryPrefix)
	parts := strings.Split(rest, "-")
	if len(parts) != 2 {
		return ""
	}
	goos, goarch := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	if goos == "" || goarch == "" {
		return ""
	}
	return goos + "/" + goarch
}

func readManifestFile(path string) (*Manifest, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, false
	}
	return &m, true
}

type cachedFile struct {
	key  string
	meta FileMeta
}

var (
	metaMu    sync.Mutex
	metaCache = map[string]cachedFile{}
)

// fileMeta 计算（并按 mtime+size 缓存）文件的 sha256 与大小
func fileMeta(path string) (FileMeta, error) {
	st, err := os.Stat(path)
	if err != nil {
		return FileMeta{}, err
	}
	if st.IsDir() {
		return FileMeta{}, os.ErrInvalid
	}
	cacheKey := path + "\x00" + st.ModTime().UTC().Format(time.RFC3339Nano) + "\x00" + strconv.FormatInt(st.Size(), 10)

	metaMu.Lock()
	defer metaMu.Unlock()
	if c, ok := metaCache[path]; ok && c.key == cacheKey {
		return c.meta, nil
	}

	f, err := os.Open(path)
	if err != nil {
		return FileMeta{}, err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return FileMeta{}, err
	}
	meta := FileMeta{SHA256: hex.EncodeToString(h.Sum(nil)), Size: st.Size()}
	metaCache[path] = cachedFile{key: cacheKey, meta: meta}
	return meta, nil
}

// ResetCache 清空 sha256 缓存（单测或热替换二进制后调用）
func ResetCache() {
	metaMu.Lock()
	metaCache = map[string]cachedFile{}
	metaMu.Unlock()
}
