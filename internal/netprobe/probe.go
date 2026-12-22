package netprobe

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"net"
	"strings"
	"sync"
	"time"

	"falconpulse/internal/protocol"

	probing "github.com/prometheus-community/pro-bing"
)

const (
	DefaultIntervalSec = 300
	MinIntervalSec     = 15
	MaxIntervalSec     = 3600

	DefaultCount = 4
	MinCount     = 1
	MaxCount     = 10

	DefaultTimeoutMs = 2000
	MinTimeoutMs     = 200
	MaxTimeoutMs     = 10000

	maxConcurrentProbes = 4
	packetSpacing       = 150 * time.Millisecond
)

// NormalizeConfig 兜底并钳制探测参数，确保两端（Server / Agent）行为一致。
func NormalizeConfig(cfg protocol.ProbeConfig) protocol.ProbeConfig {
	if cfg.IntervalSec < MinIntervalSec {
		cfg.IntervalSec = DefaultIntervalSec
	} else if cfg.IntervalSec > MaxIntervalSec {
		cfg.IntervalSec = MaxIntervalSec
	}
	if cfg.Count < MinCount {
		cfg.Count = DefaultCount
	} else if cfg.Count > MaxCount {
		cfg.Count = MaxCount
	}
	if cfg.TimeoutMs < MinTimeoutMs {
		cfg.TimeoutMs = DefaultTimeoutMs
	} else if cfg.TimeoutMs > MaxTimeoutMs {
		cfg.TimeoutMs = MaxTimeoutMs
	}
	out := make([]protocol.ProbeTarget, 0, len(cfg.Targets))
	for _, t := range cfg.Targets {
		t.ID = strings.TrimSpace(t.ID)
		t.Name = strings.TrimSpace(t.Name)
		t.Target = strings.TrimSpace(t.Target)
		t.Type = strings.ToLower(strings.TrimSpace(t.Type))
		if t.Type != "icmp" {
			t.Type = "tcp"
		}
		if t.ID == "" || t.Target == "" || !t.Enabled {
			continue
		}
		out = append(out, t)
	}
	cfg.Targets = out
	return cfg
}

// ParseTCPAddr 规范化 TCPing 目标地址：支持 host:port / [ipv6]:port；未填端口时补 :80。
func ParseTCPAddr(raw string) (host, port string, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", errors.New("目标地址为空")
	}
	if h, p, e := net.SplitHostPort(raw); e == nil {
		if h == "" || p == "" {
			return "", "", fmt.Errorf("无效 TCP 地址: %s", raw)
		}
		return h, p, nil
	}
	// 纯 IPv6 或纯域名/IPv4
	host = strings.Trim(raw, "[]")
	if host == "" {
		return "", "", fmt.Errorf("无效 TCP 地址: %s", raw)
	}
	return host, "80", nil
}

// ParseICMPHost 规范化 ICMP 目标：允许纯 IP/域名，若误带了端口则剥离端口。
func ParseICMPHost(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("目标地址为空")
	}
	if h, _, err := net.SplitHostPort(raw); err == nil && h != "" {
		return strings.Trim(h, "[]"), nil
	}
	return strings.Trim(raw, "[]"), nil
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func summarizeRTTs(rtts []float64) (minV, avgV, maxV *float64) {
	if len(rtts) == 0 {
		return nil, nil, nil
	}
	mn, mx, sum := rtts[0], rtts[0], 0.0
	for _, v := range rtts {
		if v < mn {
			mn = v
		}
		if v > mx {
			mx = v
		}
		sum += v
	}
	mn = round2(mn)
	mx = round2(mx)
	av := round2(sum / float64(len(rtts)))
	return &mn, &av, &mx
}

// ProbeOne 对单个目标执行一轮探测。
func ProbeOne(ctx context.Context, target protocol.ProbeTarget, count int, timeout time.Duration) protocol.PingResult {
	res := protocol.PingResult{
		TargetID:  target.ID,
		Timestamp: time.Now().Unix(),
		Sent:      count,
	}
	if count < MinCount {
		count = DefaultCount
		res.Sent = count
	}
	if timeout <= 0 {
		timeout = DefaultTimeoutMs * time.Millisecond
	}

	switch strings.ToLower(strings.TrimSpace(target.Type)) {
	case "icmp":
		return probeICMP(ctx, target.Target, res, count, timeout)
	default:
		return probeTCP(ctx, target.Target, res, count, timeout)
	}
}

func probeTCP(ctx context.Context, rawTarget string, res protocol.PingResult, count int, timeout time.Duration) protocol.PingResult {
	host, port, err := ParseTCPAddr(rawTarget)
	if err != nil {
		res.Err = err.Error()
		return res
	}

	// 先解析 IP，避免把 DNS 解析耗时混入 TCP 握手 RTT
	resolveCtx, cancel := context.WithTimeout(ctx, timeout)
	var dialIP string
	if ip := net.ParseIP(host); ip != nil {
		dialIP = ip.String()
	} else {
		ips, err := net.DefaultResolver.LookupIPAddr(resolveCtx, host)
		if err != nil || len(ips) == 0 {
			cancel()
			if err != nil {
				res.Err = fmt.Sprintf("DNS 解析失败: %v", err)
			} else {
				res.Err = "DNS 解析无结果"
			}
			return res
		}
		dialIP = ips[0].IP.String()
	}
	cancel()

	addr := net.JoinHostPort(dialIP, port)
	dialer := net.Dialer{}
	var rtts []float64
	var lastErr string

	for i := 0; i < count; i++ {
		if ctx.Err() != nil {
			res.Sent = i
			break
		}
		reqCtx, reqCancel := context.WithTimeout(ctx, timeout)
		start := time.Now()
		conn, err := dialer.DialContext(reqCtx, "tcp", addr)
		elapsedMs := float64(time.Since(start).Microseconds()) / 1000.0
		reqCancel()

		if err == nil {
			_ = conn.Close()
			res.Recv++
			rtts = append(rtts, elapsedMs)
		} else {
			lastErr = err.Error()
		}

		if i < count-1 {
			timer := time.NewTimer(packetSpacing)
			select {
			case <-ctx.Done():
				timer.Stop()
				res.Sent = i + 1
				goto done
			case <-timer.C:
			}
		}
	}

done:
	res.RTTMinMs, res.RTTAvgMs, res.RTTMaxMs = summarizeRTTs(rtts)
	if res.Recv == 0 && lastErr != "" {
		res.Err = lastErr
	}
	return res
}

func probeICMP(ctx context.Context, rawTarget string, res protocol.PingResult, count int, timeout time.Duration) protocol.PingResult {
	host, err := ParseICMPHost(rawTarget)
	if err != nil {
		res.Err = err.Error()
		return res
	}

	// 优先非特权 UDP ICMP（常见 Linux 发行版默认可用）；权限报错时再尝试 raw socket（root/cap_net_raw）
	stats, err := runICMP(ctx, host, count, timeout, false)
	if err != nil && isPermissionErr(err) {
		stats, err = runICMP(ctx, host, count, timeout, true)
	}
	if err != nil {
		res.Err = fmt.Sprintf("ICMP 失败: %v", err)
		return res
	}

	if stats.PacketsSent > 0 {
		res.Sent = stats.PacketsSent
	}
	res.Recv = stats.PacketsRecv
	if stats.PacketsRecv > 0 {
		mn := round2(float64(stats.MinRtt.Microseconds()) / 1000.0)
		av := round2(float64(stats.AvgRtt.Microseconds()) / 1000.0)
		mx := round2(float64(stats.MaxRtt.Microseconds()) / 1000.0)
		res.RTTMinMs, res.RTTAvgMs, res.RTTMaxMs = &mn, &av, &mx
	}
	return res
}

func runICMP(ctx context.Context, host string, count int, timeout time.Duration, privileged bool) (*probing.Statistics, error) {
	p, err := probing.NewPinger(host)
	if err != nil {
		return nil, err
	}
	p.SetPrivileged(privileged)
	p.Count = count
	p.Interval = packetSpacing
	p.Timeout = time.Duration(count)*timeout + time.Second
	if err := p.RunWithContext(ctx); err != nil {
		return nil, err
	}
	return p.Statistics(), nil
}

func isPermissionErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "permission denied") ||
		strings.Contains(msg, "operation not permitted") ||
		strings.Contains(msg, "socket")
}

// ProbeAll 并发执行所有启用的探测目标（受最大并发数保护）。
func ProbeAll(ctx context.Context, cfg protocol.ProbeConfig) []protocol.PingResult {
	cfg = NormalizeConfig(cfg)
	if !cfg.Enabled || len(cfg.Targets) == 0 {
		return nil
	}
	timeout := time.Duration(cfg.TimeoutMs) * time.Millisecond
	results := make([]protocol.PingResult, len(cfg.Targets))
	sem := make(chan struct{}, maxConcurrentProbes)
	var wg sync.WaitGroup
	for i, t := range cfg.Targets {
		wg.Add(1)
		go func(idx int, tgt protocol.ProbeTarget) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			results[idx] = ProbeOne(ctx, tgt, cfg.Count, timeout)
		}(i, t)
	}
	wg.Wait()

	out := make([]protocol.PingResult, 0, len(results))
	for _, r := range results {
		if r.TargetID != "" && r.Sent > 0 {
			out = append(out, r)
		}
	}
	return out
}

// Runner 是带随机抖动的探测调度器，供 Agent 和 Server 内置自监控共用。
type Runner struct {
	mu       sync.RWMutex
	cfg      protocol.ProbeConfig
	reloadCh chan struct{}
	onResult func([]protocol.PingResult)
}

func NewRunner(onResult func([]protocol.PingResult)) *Runner {
	return &Runner{
		reloadCh: make(chan struct{}, 1),
		onResult: onResult,
	}
}

// UpdateConfig 更新运行时探测配置并触发调度循环重新评估（线程安全、非阻塞）。
func (r *Runner) UpdateConfig(cfg protocol.ProbeConfig) {
	norm := NormalizeConfig(cfg)
	r.mu.Lock()
	r.cfg = norm
	r.mu.Unlock()
	select {
	case r.reloadCh <- struct{}{}:
	default:
	}
}

func (r *Runner) currentConfig() protocol.ProbeConfig {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.cfg
}

// Run 阻塞运行直到 ctx 取消。
// 开启探测时先加一个 1~8 秒的随机首轮抖动，避免多台节点重启或同时收到配置时齐步发包。
func (r *Runner) Run(ctx context.Context) {
	var timer *time.Timer
	stopTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer = nil
		}
	}
	defer stopTimer()

	schedule := func(d time.Duration) {
		stopTimer()
		timer = time.NewTimer(d)
	}

	firstActive := true
	for {
		cfg := r.currentConfig()
		if !cfg.Enabled || len(cfg.Targets) == 0 {
			stopTimer()
			firstActive = true
			select {
			case <-ctx.Done():
				return
			case <-r.reloadCh:
				continue
			}
		}

		if timer == nil {
			if firstActive {
				firstActive = false
				// 首轮延迟 1~8s 随机错峰
				schedule(time.Duration(1000+rand.Intn(7000)) * time.Millisecond)
			} else {
				schedule(jitterDuration(time.Duration(cfg.IntervalSec) * time.Second))
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-r.reloadCh:
			// 配置变化后重置等待，让新开关尽快生效（仍带小抖动）
			stopTimer()
			firstActive = true
			continue
		case <-timer.C:
			timer = nil
			results := ProbeAll(ctx, cfg)
			if len(results) > 0 && r.onResult != nil && ctx.Err() == nil {
				r.onResult(results)
			}
		}
	}
}

// jitterDuration 在基准周期上附加 ±10% 随机抖动，防止多节点长期同相齐发。
func jitterDuration(base time.Duration) time.Duration {
	if base <= 0 {
		return DefaultIntervalSec * time.Second
	}
	span := int64(base) / 10
	if span <= 0 {
		return base
	}
	delta := rand.Int63n(2*span+1) - span
	return base + time.Duration(delta)
}
