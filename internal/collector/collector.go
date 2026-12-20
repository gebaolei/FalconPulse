package collector

import (
	"context"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"falconpulse/internal/protocol"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/load"
	"github.com/shirou/gopsutil/v4/mem"
	gnet "github.com/shirou/gopsutil/v4/net"
)

// Collector 负责跨平台采集服务器静态信息与动态指标
type Collector struct {
	prevNetTime  time.Time
	prevTx       uint64
	prevRx       uint64
	cachedPubIP  string
	pubIPTime    time.Time
	pubIPTriedAt time.Time
	probePubIP   bool
	pubIPSource  string // 自定义探测地址，空则用内置候选列表
}

func New(probePubIP bool, pubIPSource string) *Collector {
	return &Collector{probePubIP: probePubIP, pubIPSource: strings.TrimSpace(pubIPSource)}
}

// 公网 IP 探测候选源，按顺序试，先返回合法公网地址的胜出。
// 国内机器上 api.ipify.org 经常直接连不通，所以列表里必须留一个国内可达的源。
var defaultPublicIPSources = []string{
	"https://api.ipify.org",
	"https://ipv4.icanhazip.com",
	"https://ipinfo.io/ip",
	"https://myip.ipip.net",
}

const (
	publicIPProbeInterval = 6 * time.Hour           // 探测成功后的缓存时长
	publicIPRetryAfter    = 10 * time.Minute        // 全部失败后的重试间隔，避免每个采集周期白打一轮
	publicIPSourceTimeout = 2500 * time.Millisecond // 单个源的预算
	publicIPProbeBudget   = 7 * time.Second         // 整轮预算，弱网下也不会把采集循环拖死
)

// 部分源返回的是「当前 IP：1.2.3.4 来自：…」这类混合文本，先粗抠再交给 net.ParseIP 严格校
var ipv4Re = regexp.MustCompile(`\d{1,3}(?:\.\d{1,3}){3}`)

// publicIPSources 把自定义地址排到最前（填了就优先用自己的，比如内网自建 IP 服务）
func publicIPSources(custom string) []string {
	out := make([]string, 0, len(defaultPublicIPSources)+1)
	seen := make(map[string]bool, len(defaultPublicIPSources)+1)
	add := func(u string) {
		u = strings.TrimSpace(u)
		if u == "" || seen[u] {
			return
		}
		seen[u] = true
		out = append(out, u)
	}
	add(custom)
	for _, u := range defaultPublicIPSources {
		add(u)
	}
	return out
}

// extractPublicIP 从响应体里取第一个合法公网地址；拒绝私网 / 回环 / 链路本地地址，
// 否则在内网里某些源会把 192.168.x.x 当成“公网 IP”填回来。
func extractPublicIP(body []byte) string {
	for _, m := range ipv4Re.FindAll(body, 8) {
		if ip := net.ParseIP(string(m)); ip != nil && ip.IsGlobalUnicast() && !ip.IsPrivate() {
			return ip.String()
		}
	}
	// 纯 IPv6 源：整个响应体就是一个地址
	if s := strings.TrimSpace(string(body)); len(s) <= 64 {
		if ip := net.ParseIP(s); ip != nil && ip.IsGlobalUnicast() && !ip.IsPrivate() {
			return ip.String()
		}
	}
	return ""
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func bytesToGB(b uint64) float64 {
	return round2(float64(b) / (1024 * 1024 * 1024))
}

// HostInfo 采集主机静态信息
func (c *Collector) HostInfo(ctx context.Context) *protocol.HostInfo {
	hi, _ := host.InfoWithContext(ctx)
	ci, _ := cpu.InfoWithContext(ctx)
	cores, _ := cpu.CountsWithContext(ctx, true)
	vm, _ := mem.VirtualMemoryWithContext(ctx)

	info := &protocol.HostInfo{
		Arch:      runtime.GOARCH,
		OS:        runtime.GOOS,
		CPUCores:  cores,
		PrivateIP: getPrivateIP(),
		PublicIP:  c.getPublicIP(ctx),
		Disks:     collectDisks(ctx),
	}
	if hi != nil {
		info.Hostname = hi.Hostname
		info.Platform = strings.TrimSpace(hi.Platform + " " + hi.PlatformVersion)
		info.Kernel = hi.KernelVersion
		if hi.OS != "" {
			info.OS = hi.OS
		}
	}
	if len(ci) > 0 {
		info.CPUModel = strings.TrimSpace(ci[0].ModelName)
	}
	if vm != nil {
		info.MemTotalGB = bytesToGB(vm.Total)
	}
	return info
}

// Collect 采集一次实时动态指标
func (c *Collector) Collect(ctx context.Context) *protocol.Metrics {
	now := time.Now()
	m := &protocol.Metrics{
		Timestamp: now.Unix(),
		Disks:     collectDisks(ctx),
	}

	if pcts, err := cpu.PercentWithContext(ctx, 0, false); err == nil && len(pcts) > 0 {
		m.CPUPct = round1(pcts[0])
	}
	if lv, err := load.AvgWithContext(ctx); err == nil && lv != nil {
		m.Load1 = round2(lv.Load1)
		m.Load5 = round2(lv.Load5)
		m.Load15 = round2(lv.Load15)
	}
	if vm, err := mem.VirtualMemoryWithContext(ctx); err == nil && vm != nil {
		m.MemPct = round1(vm.UsedPercent)
		m.MemUsedGB = bytesToGB(vm.Used)
	}
	if sw, err := mem.SwapMemoryWithContext(ctx); err == nil && sw != nil {
		m.SwapPct = round1(sw.UsedPercent)
	}
	if up, err := host.UptimeWithContext(ctx); err == nil {
		m.UptimeSec = up
	}

	if ioStats, err := gnet.IOCountersWithContext(ctx, false); err == nil && len(ioStats) > 0 {
		tx := ioStats[0].BytesSent
		rx := ioStats[0].BytesRecv
		m.NetTxTot = tx
		m.NetRxTot = rx
		if !c.prevNetTime.IsZero() {
			dt := now.Sub(c.prevNetTime).Seconds()
			if dt > 0 {
				if tx >= c.prevTx {
					m.NetUpBPS = round1(float64(tx-c.prevTx) / dt)
				}
				if rx >= c.prevRx {
					m.NetDnBPS = round1(float64(rx-c.prevRx) / dt)
				}
			}
		}
		c.prevNetTime = now
		c.prevTx = tx
		c.prevRx = rx
	}

	return m
}

// collectDisks 采集所有真实物理挂载点（去重并过滤虚拟文件系统）
func collectDisks(ctx context.Context) []protocol.DiskMount {
	parts, err := disk.PartitionsWithContext(ctx, false)
	if err != nil {
		return nil
	}

	seenDev := make(map[string]bool)
	var out []protocol.DiskMount
	for _, p := range parts {
		if isIgnoredMount(p.Mountpoint, p.Fstype, p.Device) {
			continue
		}
		if p.Device != "" && seenDev[p.Device] {
			continue
		}
		usage, err := disk.UsageWithContext(ctx, p.Mountpoint)
		if err != nil || usage == nil || usage.Total == 0 {
			continue
		}
		// 过滤小于 1GB 的微小虚拟挂载
		if usage.Total < 1024*1024*1024 {
			continue
		}
		if p.Device != "" {
			seenDev[p.Device] = true
		}
		out = append(out, protocol.DiskMount{
			Mount:   p.Mountpoint,
			Device:  p.Device,
			FSType:  p.Fstype,
			UsedGB:  bytesToGB(usage.Used),
			TotalGB: bytesToGB(usage.Total),
			Pct:     round1(usage.UsedPercent),
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Mount == "/" {
			return true
		}
		if out[j].Mount == "/" {
			return false
		}
		return out[i].Mount < out[j].Mount
	})
	return out
}

func isIgnoredMount(mount, fstype, device string) bool {
	// 1. 过滤 loop 回环设备（Ubuntu snap、挂载镜像等）
	dev := strings.ToLower(device)
	if strings.HasPrefix(dev, "/dev/loop") || dev == "none" || dev == "udev" || dev == "shm" {
		return true
	}

	// 2. 过滤虚拟、伪文件系统及沙盒系统
	fs := strings.ToLower(fstype)
	switch fs {
	case "tmpfs", "devtmpfs", "squashfs", "overlay", "proc", "sysfs",
		"cgroup", "cgroup2", "devfs", "autofs", "efivarfs", "pstore",
		"bpf", "configfs", "debugfs", "tracefs", "securityfs", "fusectl",
		"hugetlbfs", "mqueue", "ramfs", "rpc_pipefs", "nsfs", "iso9660",
		"udf", "fuse.snapfuse", "nullfs", "fdescfs":
		return true
	}

	// 3. 过滤系统内部引导分区（常年满载但无需报警，如 EFI 固件分区）
	if mount == "/boot/efi" || mount == "/efi" {
		return true
	}

	// 4. 过滤系统内置与容器底层路径前缀
	prefixes := []string{
		"/proc", "/sys", "/dev", "/run",
		"/snap", "/var/lib/snapd", "/var/lib/flatpak",
		"/var/lib/docker", "/var/lib/containerd", "/var/lib/kubelet",
		"/media", "/mnt/cdrom",
		"/private/var/", "/System/Volumes/VM", "/System/Volumes/Preboot",
		"/System/Volumes/Update", "/System/Volumes/xarts",
		"/System/Volumes/iSCPreboot", "/System/Volumes/Hardware",
	}
	for _, pref := range prefixes {
		if strings.HasPrefix(mount, pref) {
			return true
		}
	}
	return false
}

// getPrivateIP 获取首选非虚拟网卡的私网 IPv4 地址
func getPrivateIP() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	var fallback string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		name := strings.ToLower(iface.Name)
		if strings.HasPrefix(name, "docker") || strings.HasPrefix(name, "veth") ||
			strings.HasPrefix(name, "br-") || strings.HasPrefix(name, "virbr") ||
			strings.HasPrefix(name, "utun") || strings.HasPrefix(name, "tun") {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok || ipNet.IP == nil {
				continue
			}
			ip := ipNet.IP.To4()
			if ip == nil || ip.IsLoopback() {
				continue
			}
			if ip.IsPrivate() {
				return ip.String()
			}
			if fallback == "" {
				fallback = ip.String()
			}
		}
	}
	return fallback
}

// getPublicIP 低频（默认 6 小时）可选探测公网 IP：候选源逐个试，命中即缓存。
// 全部失败时静默返回旧值 —— 探测不该影响采集主循环，跨境机器上常常一个源都不通。
func (c *Collector) getPublicIP(ctx context.Context) string {
	if !c.probePubIP {
		return ""
	}
	if c.cachedPubIP != "" && time.Since(c.pubIPTime) < publicIPProbeInterval {
		return c.cachedPubIP
	}
	// 一次都没探通时也不能每个采集周期都重试，否则会变成每 2s 白打一轮
	if c.cachedPubIP == "" && !c.pubIPTriedAt.IsZero() && time.Since(c.pubIPTriedAt) < publicIPRetryAfter {
		return ""
	}
	c.pubIPTriedAt = time.Now()

	ctx, cancel := context.WithTimeout(ctx, publicIPProbeBudget)
	defer cancel()
	for _, u := range publicIPSources(c.pubIPSource) {
		reqCtx, cancelReq := context.WithTimeout(ctx, publicIPSourceTimeout)
		ip, err := fetchPublicIP(reqCtx, u)
		cancelReq()
		if err == nil && ip != "" {
			c.cachedPubIP = ip
			c.pubIPTime = time.Now()
			return c.cachedPubIP
		}
		if ctx.Err() != nil {
			break // 整轮预算用完了，不再试后面的源
		}
	}
	return c.cachedPubIP
}

// fetchPublicIP 单次探测；256 字节足够装下一个地址和源站自带的一行说明文字
func fetchPublicIP(ctx context.Context, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 256))
	if err != nil {
		return "", err
	}
	ip := extractPublicIP(b)
	if ip == "" {
		return "", fmt.Errorf("响应里没有合法公网地址: %q", strings.TrimSpace(string(b)))
	}
	return ip, nil
}
