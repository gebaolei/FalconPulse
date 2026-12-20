// Package selfupdate 实现 Agent 收到手动升级指令后的自替换流程：
//
//	下载 → 校验 sha256/大小 → 同目录 rename 备份并替换 → 交给 systemd 重启（或 exec 自举）
//
// 失败时绝不覆盖正在运行的二进制：弱网截断、大小或校验不符、权限不足都会保留旧版本继续跑，
// 服务端会在超时后把这次升级判定为失败并写入告警中心。
package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	// DefaultTimeout 跨境弱网下载 6~7MB 二进制的兜底超时
	// 实测跨境链路（境外机器拉国内 Server）只有 2~8KB/s，6~7MB 要跑十几到几十分钟，
	// 3 分钟根本不够；这里给足 30 分钟，下载失败旧版本照常跑，不会刷坏。
	DefaultTimeout = 30 * time.Minute
	// defaultMaxDownload 服务端没给 size 时的下载上限
	defaultMaxDownload = 64 << 20
	// BackupSuffix 上一版二进制的备份后缀，手动回滚用
	BackupSuffix = ".bak"
)

// Options 一次自更新的参数
type Options struct {
	BaseURL string        // Agent 自己的 -server 基址（http/https，已含统一 URL 前缀）
	Path    string        // 服务端下发的站内路径，不含前缀，例如 /downloads/falconpulse-agent-linux-amd64
	SHA256  string        // 服务端实时计算的校验值，必填
	Size    int64         // 期望字节数，>0 时严格比对
	Version string        // 目标版本号，仅用于日志
	MinSize int64         // 合理下限，防止下载到错误页面；Agent 侧建议 1MB
	Timeout time.Duration // 下载超时，默认 DefaultTimeout
	Client  *http.Client

	// Mirrors 按优先级排列的下载候选。为空时退化成 BaseURL+Path 单候选（老行为）。
	// 境外机器拉国内 Server 只有几 KB/s、拉 GitHub CDN 是 MB/s，境内正好反过来，
	// 与其猜哪边快，不如给每个候选配自己的低速熔断，跑不动就换下一个。
	Mirrors []Mirror

	// Logf 可选的进度日志（换来源这类信息只有 Agent 本地看得到，界面上看不到）
	Logf func(format string, args ...any)

	// Executable 覆盖当前可执行文件路径（单测注入）
	Executable string
}

// Mirror 一个下载候选
type Mirror struct {
	URL      string        // 完整地址
	MinSpeed int64         // 字节/秒：平均速度低于它就放弃这个候选（<=0 不熔断）
	Window   time.Duration // 熔断观察窗口，默认 20s
	MaxTime  time.Duration // 这个候选的总时长上限，默认取 Options.Timeout
}

// Result 替换成功后的信息
type Result struct {
	NewPath    string
	BackupPath string
	Size       int64
	Version    string
	Source     string // 真正下载成功的那个地址（排查“到底是从哪儿下的”）
}

// DownloadURL 把服务端给的站内路径拼到 Agent 自己的回连基址上。
// 服务端故意只给不带统一前缀的路径，这样“内网直连”和“走反代域名”两种部署都不会拼错。
func DownloadURL(base, path string) (string, error) {
	p := strings.TrimSpace(path)
	if p == "" {
		return "", errors.New("缺少下载地址")
	}
	if strings.HasPrefix(p, "http://") || strings.HasPrefix(p, "https://") {
		return p, nil
	}
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil {
		return "", fmt.Errorf("解析回连地址失败：%v", err)
	}
	if u.Scheme == "ws" {
		u.Scheme = "http"
	} else if u.Scheme == "wss" {
		u.Scheme = "https"
	}
	if u.Host == "" {
		return "", fmt.Errorf("回连地址缺少 host：%q", base)
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	u.Path = strings.TrimRight(u.Path, "/") + p
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

// Run 下载并原子替换自身二进制。按 Mirrors 顺序逐个尝试，每个候选自己的低速熔断和
// 限时独立生效；全部失败时旧版本照常运行，绝不会拿半截文件覆盖正在跑的二进制。
func Run(ctx context.Context, o Options) (*Result, error) {
	if strings.TrimSpace(o.SHA256) == "" {
		return nil, errors.New("升级指令缺少 sha256，为避免刷坏二进制已中止")
	}
	if o.Timeout <= 0 {
		o.Timeout = DefaultTimeout
	}
	cands, err := o.mirrorList()
	if err != nil {
		return nil, err
	}
	if len(cands) == 0 {
		return nil, errors.New("升级指令缺少下载地址")
	}
	if o.Client == nil {
		o.Client = &http.Client{Timeout: o.Timeout}
	}

	exe := strings.TrimSpace(o.Executable)
	if exe == "" {
		p, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("无法定位自身可执行文件：%v", err)
		}
		exe = p
	}
	// 替换后旧进程的 os.Executable() 可能带 " (deleted)" 后缀
	exe = strings.TrimSuffix(exe, " (deleted)")

	dir := filepath.Dir(exe)
	if _, err := os.Stat(dir); err != nil {
		return nil, fmt.Errorf("安装目录不可用（%s）：%v", dir, err)
	}
	tmp := filepath.Join(dir, filepath.Base(exe)+".new")
	_ = os.Remove(tmp) // 清掉上次残留，避免 O_EXCL 失败

	var (
		n      int64
		source string
	)
	var fails []string
	for idx, m := range cands {
		if len(cands) > 1 && o.Logf != nil {
			o.Logf("升级：来源 %d/%d %s", idx+1, len(cands), m.URL)
		}
		n, err = attemptDownload(ctx, o, tmp, m)
		if err == nil {
			source = m.URL
			break
		}
		_ = os.Remove(tmp)
		if len(cands) == 1 {
			// 只有一个来源时保留原来的报错文案，别裹一层“所有来源”让人看不懂
			return nil, err
		}
		fails = append(fails, fmt.Sprintf("%s —— %v", m.URL, err))
	}
	if err != nil {
		return nil, fmt.Errorf("所有来源都拿不到可用的二进制（旧版本继续运行）：%s", strings.Join(fails, "；"))
	}

	bak := BackupPath(exe)
	_ = os.Remove(bak) // 只保留最近一次备份，避免占磁盘
	if _, err := os.Stat(exe); err == nil {
		if err := os.Rename(exe, bak); err != nil {
			_ = os.Remove(tmp)
			return nil, fmt.Errorf("备份旧版本失败（目录 %s 权限不足？）：%v", dir, err)
		}
	}
	if err := os.Rename(tmp, exe); err != nil {
		// 关键：替换失败必须把备份放回去，否则这台机器会没有可执行的 Agent
		if _, e := os.Stat(bak); e == nil {
			_ = os.Rename(bak, exe)
		}
		_ = os.Remove(tmp)
		return nil, fmt.Errorf("替换二进制失败：%v（已恢复旧版本）", err)
	}

	if o.Logf != nil && source != "" {
		o.Logf("升级：已从 %s 取得 %d 字节，sha256 校验通过", source, n)
	}
	return &Result{NewPath: exe, BackupPath: bak, Size: n, Version: o.Version, Source: source}, nil
}

// mirrorList 归一化候选列表：没给 Mirrors 就退回 BaseURL+Path（老行为，不设熔断）。
func (o Options) mirrorList() ([]Mirror, error) {
	var out []Mirror
	for _, m := range o.Mirrors {
		u := strings.TrimSpace(m.URL)
		if u == "" {
			continue
		}
		m.URL = u
		if m.MaxTime <= 0 {
			m.MaxTime = o.Timeout
		}
		if m.Window <= 0 {
			m.Window = 20 * time.Second
		}
		out = append(out, m)
	}
	if len(out) > 0 {
		return out, nil
	}
	if strings.TrimSpace(o.Path) == "" {
		return nil, nil
	}
	u, err := DownloadURL(o.BaseURL, o.Path)
	if err != nil {
		return nil, err
	}
	return []Mirror{{URL: u, MaxTime: o.Timeout}}, nil
}

// attemptDownload 拉一个候选并就地校验大小与 sha256；失败一律清掉临时文件
// （临时文件就在安装目录里，留着只会让下一次 O_EXCL 创建失败）。
func attemptDownload(ctx context.Context, o Options, tmp string, m Mirror) (int64, error) {
	actx, cancel := context.WithTimeout(ctx, m.MaxTime)
	defer cancel()

	req, err := http.NewRequestWithContext(actx, http.MethodGet, m.URL, nil)
	if err != nil {
		return 0, fmt.Errorf("构造下载请求失败：%v", err)
	}
	resp, err := o.Client.Do(req)
	if err != nil {
		return 0, wrapDownloadErr(actx, err, m)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return 0, fmt.Errorf("下载失败：HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return 0, fmt.Errorf("无法在安装目录写入临时文件（%s）：%v", filepath.Dir(tmp), err)
	}

	limit := int64(defaultMaxDownload)
	if o.Size > 0 {
		limit = o.Size + (1 << 20) + 1
	}

	// 低速熔断靠独立协程盯进度：连接卡死时 Read 根本不返回，只盯 Read 的返回值
	// 会一直等到超时。watchdog 判定太慢就直接取消这个候选的 context 把连接掐掉。
	var read int64
	w := startSpeedWatch(actx, cancel, &read, m)
	h := sha256.New()
	cnt := countingReader{src: resp.Body, counter: &read}
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(&cnt, limit))
	closeErr := f.Close()
	w.stop()
	if reason := w.Reason(); reason != "" {
		return 0, errors.New(reason)
	}
	if err != nil {
		return 0, wrapDownloadErr(actx, err, m)
	}
	if closeErr != nil {
		return 0, fmt.Errorf("写入临时文件失败：%v", closeErr)
	}
	if n >= limit {
		return 0, fmt.Errorf("下载内容超出预期大小（>=%d 字节），已放弃", limit)
	}
	if o.Size > 0 && n != o.Size {
		return 0, fmt.Errorf("下载大小不符：期望 %d 字节，实际 %d 字节", o.Size, n)
	}
	if o.MinSize > 0 && n < o.MinSize {
		return 0, fmt.Errorf("下载内容过小（%d 字节），像是错误页而不是二进制", n)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, strings.TrimSpace(o.SHA256)) {
		return 0, fmt.Errorf("sha256 校验失败：期望 %s，实际 %s（这个来源的内容和清单对不上）", short(o.SHA256), short(got))
	}
	return n, nil
}

// countingReader 把读到的字节数累加给 watchdog
type countingReader struct {
	src     io.Reader
	counter *int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.src.Read(p)
	if n > 0 {
		atomic.AddInt64(c.counter, int64(n))
	}
	return n, err
}

// speedWatch 记录“这个候选是因为太慢被放弃的”
type speedWatch struct {
	ch     chan struct{}
	once   sync.Once
	mu     sync.Mutex
	reason string
}

func (w *speedWatch) stop() { w.once.Do(func() { close(w.ch) }) }

func (w *speedWatch) Reason() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.reason
}

// startSpeedWatch 自开始以来的平均速度低于 MinSpeed 就取消 context 并记下原因。
// 用平均速度而不是瞬时速度：够简单，也不会被一次突发样本误杀。
func startSpeedWatch(ctx context.Context, cancel context.CancelFunc, read *int64, m Mirror) *speedWatch {
	w := &speedWatch{ch: make(chan struct{})}
	if m.MinSpeed <= 0 {
		return w
	}
	window := m.Window
	if window <= 0 {
		window = 20 * time.Second
	}
	go func() {
		t := time.NewTicker(window)
		defer t.Stop()
		start := time.Now()
		for {
			select {
			case <-w.ch:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				el := time.Since(start).Seconds()
				got := atomic.LoadInt64(read)
				if el <= 0 {
					continue
				}
				if speed := float64(got) / el; speed < float64(m.MinSpeed) {
					w.mu.Lock()
					w.reason = fmt.Sprintf("太慢：%d 秒只下了 %d 字节（%.0fB/s，门槛 %dB/s）", int64(el), got, speed, m.MinSpeed)
					w.mu.Unlock()
					cancel()
					return
				}
			}
		}
	}()
	return w
}

// wrapDownloadErr 把 context 造成的中断翻译成人话：是分来源超时，还是被熔断掐掉
func wrapDownloadErr(actx context.Context, err error, m Mirror) error {
	if errors.Is(actx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("超过 %s 还没下完", m.MaxTime)
	}
	if errors.Is(actx.Err(), context.Canceled) {
		return fmt.Errorf("下载被中止（太慢或已换来源）：%v", err)
	}
	return fmt.Errorf("下载失败：%v", err)
}

// BackupPath 返回某个可执行文件对应的备份路径
func BackupPath(exe string) string {
	return exe + BackupSuffix
}

// Rollback 用 .bak 覆盖当前二进制，实现手动回滚（备份会被消费掉）
func Rollback(exePath string) (string, error) {
	exe := strings.TrimSuffix(exePath, " (deleted)")
	bak := BackupPath(exe)
	if _, err := os.Stat(bak); err != nil {
		return "", fmt.Errorf("没有找到备份 %s，无法回滚", bak)
	}
	if err := os.Rename(bak, exe); err != nil {
		return "", fmt.Errorf("回滚失败：%v", err)
	}
	return exe, nil
}

// RunningUnderSystemd 判断当前是否由 systemd 拉起（安装脚本默认 Restart=always，
// 此时直接退出进程就会被打起来，比 exec 自举更干净：进程号变化、日志归 systemd 管）。
func RunningUnderSystemd() bool {
	if os.Getenv("INVOCATION_ID") != "" || os.Getenv("NOTIFY_SOCKET") != "" {
		return true
	}
	if b, err := os.ReadFile("/proc/self/cgroup"); err == nil {
		s := string(b)
		if strings.Contains(s, ".service") || strings.Contains(s, "systemd") {
			return true
		}
	}
	return false
}

// ExecSelf 重新 exec 指定路径的可执行文件（非 systemd 场景的手动升级收尾）。
// 必须传替换后的目标路径：Linux 下 /proc/self/exe 跟着旧文件的 inode 走，
// 旧文件已被 rename 成 .bak，此时用 os.Executable() 会把旧版本再启动一遍。
func ExecSelf(path string) error {
	p := strings.TrimSuffix(strings.TrimSpace(path), " (deleted)")
	if p == "" {
		return errors.New("缺少可执行文件路径")
	}
	return syscall.Exec(p, os.Args, os.Environ())
}

func short(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= 12 {
		return s
	}
	return s[:12] + "…"
}
