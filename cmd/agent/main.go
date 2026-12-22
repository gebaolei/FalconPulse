package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"falconpulse/internal/buildinfo"
	"falconpulse/internal/collector"
	"falconpulse/internal/netprobe"
	"falconpulse/internal/protocol"
	"falconpulse/internal/selfupdate"

	"github.com/gorilla/websocket"
)

// minAgentBinaryBytes 升级下载的合理下限（Go 二进制至少几 MB），防止把错误页刷成 Agent
const minAgentBinaryBytes = 1 << 20

// upgrading 同一时刻只允许一次升级，避免重复指令互相踩踌
var upgrading atomic.Bool

func main() {
	serverURL := flag.String("server", envOrDefault("FP_SERVER", "ws://127.0.0.1:8080"), "falconPulse server base URL (http(s):// or ws(s)://)")
	token := flag.String("token", envOrDefault("FP_TOKEN", ""), "node authentication token")
	interval := flag.Duration("interval", 2*time.Second, "metrics report interval")
	probePubIP := flag.Bool("probe-public-ip", envOrDefault("FP_PROBE_PUBLIC_IP", "true") == "true", "enable public IP probing")
	publicIPURL := flag.String("public-ip-url", envOrDefault("FP_PUBLIC_IP_URL", ""), "public IP probe URL; empty means try the built-in source list (ipify / icanhazip / ipinfo / ipip) in order")
	rollback := flag.Bool("rollback", false, "用升级备份 (.bak) 恢复上一个版本的 Agent 后退出")
	printVersion := flag.Bool("print-version", false, "打印 Agent 版本信息后退出")
	flag.Parse()

	if *printVersion {
		fmt.Println(buildinfo.String())
		return
	}

	// 升级不自动、回滚也不自动：这个开关就是手动回滚的入口
	if *rollback {
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintf(os.Stderr, "定位自身可执行文件失败: %v\n", err)
			os.Exit(1)
		}
		path, err := selfupdate.Rollback(exe)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err)
			os.Exit(1)
		}
		fmt.Printf("已用备份恢复 %s；重启服务生效：systemctl restart falconpulse-agent\n", path)
		return
	}

	if *token == "" {
		log.Fatal("missing node token: pass -token or set FP_TOKEN")
	}

	wsURL, err := buildWSURL(*serverURL, *token)
	if err != nil {
		log.Fatalf("invalid server URL: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	col := collector.New(*probePubIP, *publicIPURL)
	// 预热一次网络计数器，让首条上报的速率更准确
	_ = col.Collect(ctx)

	// backoff 为 0 表示下一次立刻重连（首次断开就是这种状态）
	backoff := time.Duration(0)

	for {
		if ctx.Err() != nil {
			log.Println("agent shutting down")
			return
		}

		started := time.Now()
		err := runSession(ctx, wsURL, *serverURL, *token, *interval, col)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("connection closed: %v", err)
		}

		wait, next := reconnectPlan(backoff, time.Since(started))
		backoff = next
		if wait <= 0 {
			log.Println("reconnecting now...")
			continue
		}

		// 抖一抖，避免多台境外机器同时重连把服务端打崩
		wait += time.Duration(rand.Int63n(int64(wait / 3)))
		log.Printf("reconnecting in %v...", wait.Round(100*time.Millisecond))

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

const (
	minReconnectBackoff = 500 * time.Millisecond
	maxReconnectBackoff = 10 * time.Second
	// 一段会话撑过这么久就算链路正常，退避归零，下次断开仍然先立刻重试
	stableSession = 30 * time.Second
)

// reconnectPlan 决定这次重连等多久、以及下一次的退避基准。
// 旧实现退避封顶 30s 且永不归零：跑久了每次抖动都要等 30s（加抖动最长 45s）才重试，
// 正好把恢复时间拖过离线宽限期，于是链路只是抖了一下也会收到「离线 + 恢复」两条告警。
func reconnectPlan(backoff, sessionDur time.Duration) (wait, nextBackoff time.Duration) {
	if backoff > 0 && sessionDur < stableSession {
		next := backoff * 2
		if next > maxReconnectBackoff {
			next = maxReconnectBackoff
		}
		return next, next
	}
	return 0, minReconnectBackoff
}

func runSession(ctx context.Context, wsURL, serverBase, token string, interval time.Duration, col *collector.Collector) error {
	dialer := websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
	}
	header := http.Header{}
	header.Set("X-Agent-Token", token)

	conn, _, err := dialer.DialContext(ctx, wsURL, header)
	if err != nil {
		return err
	}
	defer conn.Close()

	log.Printf("connected to %s", sanitizeURL(wsURL))

	// 强心跳 + 读超时，防止跨境半开连接
	_ = conn.SetReadDeadline(time.Now().Add(35 * time.Second))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(35 * time.Second))
	})

	// upgradeCh 接服务端主动下发的升级指令（只有界面上点了“升级”才会有）
	upgradeCh := make(chan protocol.UpgradeCmd, 1)
	// pingOutCh 汇聚探测结果，统一由主循环串行写 WS，避免 gorilla/websocket 并发写
	pingOutCh := make(chan []protocol.PingResult, 8)
	probeCtx, cancelProbe := context.WithCancel(ctx)
	defer cancelProbe()
	probeRunner := netprobe.NewRunner(func(results []protocol.PingResult) {
		select {
		case pingOutCh <- results:
		default:
			log.Printf("探测结果上报队列已满，丢弃本轮 %d 条记录", len(results))
		}
	})
	go probeRunner.Run(probeCtx)

	readErrCh := make(chan error, 1)
	go func() {
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				readErrCh <- err
				return
			}
			_ = conn.SetReadDeadline(time.Now().Add(35 * time.Second))

			var env protocol.Envelope
			if json.Unmarshal(data, &env) != nil {
				continue
			}
			switch env.Type {
			case protocol.MsgUpgrade:
				if env.Upgrade == nil {
					log.Printf("收到升级指令但内容为空，忽略")
					break
				}
				select {
				case upgradeCh <- *env.Upgrade:
				default:
					log.Printf("升级指令己在排队，忽略重复下发")
				}
			case protocol.MsgConfig:
				if env.Config != nil {
					probeRunner.UpdateConfig(*env.Config)
					if env.Config.Enabled {
						log.Printf("探测配置已更新：启用（%d 个目标，间隔 %ds，每轮 %d 包）", len(env.Config.Targets), env.Config.IntervalSec, env.Config.Count)
					} else {
						log.Printf("探测配置已更新：关闭")
					}
				}
			default:
				// 新版服务端可能下发旧 Agent 不认的消息，记录下来便于版本错配时排查
				log.Printf("收到未处理的消息类型: %s", env.Type)
			}
		}
	}()

	// 连接建立先发一次静态主机信息（带自身版本，服务端据此判断是否可升级）
	if err := writeJSON(conn, helloEnvelope(ctx, col)); err != nil {
		return err
	}

	metricTicker := time.NewTicker(interval)
	defer metricTicker.Stop()
	pingTicker := time.NewTicker(10 * time.Second)
	defer pingTicker.Stop()
	hostTicker := time.NewTicker(10 * time.Minute)
	defer hostTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "bye"))
			return nil
		case err := <-readErrCh:
			return err
		case cmd := <-upgradeCh:
			// 手动升级：下载在独立协程里跑，采集与心跳不中断；成功后进程退出或自举
			go startUpgrade(conn, serverBase, cmd)
		case results := <-pingOutCh:
			if err := writeJSON(conn, protocol.Envelope{
				Type:        protocol.MsgPing,
				PingResults: results,
			}); err != nil {
				return err
			}
		case <-pingTicker.C:
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return err
			}
		case <-hostTicker.C:
			if err := writeJSON(conn, helloEnvelope(ctx, col)); err != nil {
				return err
			}
		case <-metricTicker.C:
			if err := writeJSON(conn, protocol.Envelope{
				Type:    protocol.MsgMetrics,
				Metrics: col.Collect(ctx),
			}); err != nil {
				return err
			}
		}
	}
}

func writeJSON(conn *websocket.Conn, v any) error {
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return conn.WriteJSON(v)
}

// helloEnvelope 组装静态信息上报；升级后新进程重连会带着新版本号，
// 服务端就是靠这个变化判定手动升级是否成功。
func helloEnvelope(ctx context.Context, col *collector.Collector) protocol.Envelope {
	return protocol.Envelope{
		Type:  protocol.MsgHello,
		Proto: protocol.ProtocolVersion,
		Host:  buildinfo.Stamp(col.HostInfo(ctx)),
	}
}

func buildWSURL(raw, token string) (string, error) {
	u, err := url.Parse(strings.TrimRight(raw, "/"))
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		u.Scheme = "ws"
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/api/agent/ws"
	q := u.Query()
	q.Set("token", token)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// startUpgrade 执行服务端下发的手动升级：下载 → 校验 sha256 → 同目录替换 → 重启。
// 下载期间采集与心跳照常；失败不会打断进程，旧版本继续跑。成功后交给 systemd 拉起
// （或 exec 自举），重连时 hello 会带上新版本号，服务端据此判定升级完成。
func startUpgrade(conn *websocket.Conn, serverBase string, cmd protocol.UpgradeCmd) {
	if !upgrading.CompareAndSwap(false, true) {
		log.Printf("已有一次升级在进行中，忽略 v%s 的指令", cmd.Version)
		return
	}
	defer upgrading.Store(false)

	// 架构对不上就不刷机：服务端应该按上报架构选包，错配时宁可不做
	if want := strings.TrimSpace(cmd.Arch); want != "" && want != buildinfo.AgentArch() {
		log.Printf("升级指令架构为 %s，本机是 %s，已中止", want, buildinfo.AgentArch())
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), selfupdate.DefaultTimeout+30*time.Second)
	defer cancel()

	// 下载来源按“先自己服务器、再 GitHub、最后服务器不设熔断”的顺序试：
	// 境内机器拉自己服务器是 MB/s，拉 GitHub 可能几十 KB/s 甚至卡死；境外正好反过来
	// （实测跨境拉国内 Server 只有 2~8KB/s，6.8MB 要跑 4~7 分钟）。每个候选带自己的
	// 低速熔断，跑不动就换下一个；sha256 始终按服务端清单校验，对不上就换来源。
	// 三段时长 2+4+20 分钟，加起来仍在服务端 30 分钟确认窗口以内。
	srvURL, err := selfupdate.DownloadURL(serverBase, cmd.Path)
	if err != nil {
		log.Printf("升级中止: %v（继续使用 %s 运行）", err, buildinfo.Version)
		return
	}
	mirrors := []selfupdate.Mirror{
		{URL: srvURL, MinSpeed: 50_000, Window: 20 * time.Second, MaxTime: 2 * time.Minute},
	}
	if u := strings.TrimSpace(cmd.GitHubURL); u != "" {
		mirrors = append(mirrors, selfupdate.Mirror{URL: u, MinSpeed: 30_000, Window: 8 * time.Second, MaxTime: 4 * time.Minute})
	}
	// 前两个都被熔断掐掉时（比如服务器 40KB/s、GitHub 不通），最后慢也认，别把能装的机会丢掉
	mirrors = append(mirrors, selfupdate.Mirror{URL: srvURL, MaxTime: 20 * time.Minute})

	log.Printf("开始升级到 v%s (%s)：主源 %s，共 %d 个候选来源", cmd.Version, cmd.Arch, cmd.Path, len(mirrors))

	res, err := selfupdate.Run(ctx, selfupdate.Options{
		Mirrors: mirrors,
		SHA256:  cmd.SHA256,
		Size:    cmd.Size,
		Version: cmd.Version,
		MinSize: minAgentBinaryBytes,
		Logf:    log.Printf,
	})
	if err != nil {
		log.Printf("升级失败: %v（继续使用 %s 运行）", err, buildinfo.Version)
		return
	}

	log.Printf("二进制已替换 (%d 字节，备份 %s)，准备重启进程", res.Size, res.BackupPath)
	_ = conn.Close() // 让服务端尽快感知断连，重连后上报新的版本号

	if selfupdate.RunningUnderSystemd() {
		log.Printf("由 systemd 托管，退出进程等待自动拉起")
		os.Exit(0)
	}
	// 必须用替换后的路径自举：旧文件已被改名成 .bak，/proc/self/exe 会跟着旧 inode 跑
	if err := selfupdate.ExecSelf(res.NewPath); err != nil {
		// 自举失败不退出：文件已是新版，进程仍是旧版，重启服务后生效，采集不断
		log.Printf("自举重启失败: %v（二进制已更新，重启进程即生效）", err)
	}
}

func sanitizeURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	q := u.Query()
	if q.Has("token") {
		q.Set("token", "***")
		u.RawQuery = q.Encode()
	}
	return u.String()
}

func envOrDefault(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}
