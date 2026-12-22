package protocol

// ProtocolVersion Server 与 Agent 的协议版本：
//
//	1 = 只有 hello / metrics（不上报版本，也听不懂下行指令）
//	2 = hello 带自身版本，且支持服务端下发 upgrade 手动升级指令
//	3 = 支持服务端下发 config 探测配置，Agent 定时上报 ping 结果
//
// 旧版 Agent 不会带 proto 字段（服务端收到 0），按“旧版”处理而不是断连，
// 避免升级服务端就把现有 Agent 锁死在外面。
const ProtocolVersion = 3

// MessageType 定义 Server 与 Agent 之间 WebSocket 消息类型
type MessageType string

const (
	MsgHello   MessageType = "hello"   // Agent 连接建立时上报静态信息
	MsgMetrics MessageType = "metrics" // Agent 每 2s 上报动态指标
	MsgConfig  MessageType = "config"  // Server 下发运行时配置（如三网探测目标与开关）
	MsgUpgrade MessageType = "upgrade" // Server 下发手动升级指令（用户在界面上点击触发）
	MsgPing    MessageType = "ping"    // Agent 上报一轮三网延迟与丢包结果
)

// DiskMount 单块挂载磁盘的容量信息
type DiskMount struct {
	Mount   string  `json:"mount"`
	Device  string  `json:"device"`
	FSType  string  `json:"fs_type"`
	UsedGB  float64 `json:"used_gb"`
	TotalGB float64 `json:"total_gb"`
	Pct     float64 `json:"pct"`
}

// HostInfo 节点静态主机信息
type HostInfo struct {
	Hostname   string      `json:"hostname"`
	OS         string      `json:"os"`
	Platform   string      `json:"platform"`
	Kernel     string      `json:"kernel"`
	Arch       string      `json:"arch"`
	CPUModel   string      `json:"cpu_model"`
	CPUCores   int         `json:"cpu_cores"`
	MemTotalGB float64     `json:"mem_total_gb"`
	PrivateIP  string      `json:"private_ip"`
	PublicIP   string      `json:"public_ip"`
	Disks      []DiskMount `json:"disks"`

	// Agent 自身构建信息（hello 时写入；旧版 Agent 为空，界面显示为“旧版”）
	AgentVersion   string `json:"agent_version,omitempty"`
	AgentBuildTime string `json:"agent_build_time,omitempty"`
	AgentArch      string `json:"agent_arch,omitempty"`     // 形如 linux/amd64
	AgentProtocol  int    `json:"agent_protocol,omitempty"` // 0 表示旧版未上报
}

// Metrics 节点实时动态指标
type Metrics struct {
	Timestamp int64       `json:"ts"`
	CPUPct    float64     `json:"cpu_pct"`
	Load1     float64     `json:"load1"`
	Load5     float64     `json:"load5"`
	Load15    float64     `json:"load15"`
	MemPct    float64     `json:"mem_pct"`
	MemUsedGB float64     `json:"mem_used_gb"`
	SwapPct   float64     `json:"swap_pct"`
	NetUpBPS  float64     `json:"net_up_bps"`
	NetDnBPS  float64     `json:"net_dn_bps"`
	NetTxTot  uint64      `json:"net_tx_tot"`
	NetRxTot  uint64      `json:"net_rx_tot"`
	UptimeSec uint64      `json:"uptime_sec"`
	Disks     []DiskMount `json:"disks"`
}

// Envelope WebSocket 传输信封
type Envelope struct {
	Type        MessageType  `json:"type"`
	Proto       int          `json:"proto,omitempty"` // Agent 声明的协议版本，旧版不带
	Host        *HostInfo    `json:"host,omitempty"`
	Metrics     *Metrics     `json:"metrics,omitempty"`
	Upgrade     *UpgradeCmd  `json:"upgrade,omitempty"`      // 服务端 → Agent：手动升级指令
	Config      *ProbeConfig `json:"config,omitempty"`       // 服务端 → Agent：三网探测运行时配置
	PingResults []PingResult `json:"ping_results,omitempty"` // Agent → 服务端：一轮探测结果批次
}

// ProbeTarget 单个网络质量探测目标（如 电信 / 联通 / 移动）
type ProbeTarget struct {
	ID      string `json:"id"`      // 稳定短标识（如 ct / cu / cm 或自定义 ID）
	Name    string `json:"name"`    // 展示名称（如 电信）
	Type    string `json:"type"`    // tcp | icmp
	Target  string `json:"target"`  // tcp 为 host:port；icmp 为 host 或 IP
	Enabled bool   `json:"enabled"` // 是否启用该目标
}

// ProbeConfig 服务端下发给单个节点的探测运行时配置
type ProbeConfig struct {
	Enabled     bool          `json:"enabled"`      // 该节点是否开启探测
	IntervalSec int           `json:"interval_sec"` // 探测周期（秒）
	Count       int           `json:"count"`        // 每轮发包数
	TimeoutMs   int           `json:"timeout_ms"`   // 单包超时（毫秒）
	Targets     []ProbeTarget `json:"targets"`      // 全局启用的探测目标列表
}

// PingResult 单次探测一个目标的统计结果。
// 全部丢包（Recv == 0）时 RTT*Ms 为 nil，绝不使用 -1，避免污染均值聚合。
type PingResult struct {
	TargetID  string   `json:"target_id"`
	Timestamp int64    `json:"ts"`
	Sent      int      `json:"sent"`
	Recv      int      `json:"recv"`
	RTTAvgMs  *float64 `json:"rtt_avg_ms,omitempty"`
	RTTMinMs  *float64 `json:"rtt_min_ms,omitempty"`
	RTTMaxMs  *float64 `json:"rtt_max_ms,omitempty"`
	Err       string   `json:"err,omitempty"`
}

// ProbeTargetSummary 面向看板卡片/表格的单个目标实时摘要
type ProbeTargetSummary struct {
	TargetID   string     `json:"target_id"`
	Name       string     `json:"name"`
	Type       string     `json:"type"`
	LastTS     int64      `json:"last_ts,omitempty"`
	LastRTTMs  *float64   `json:"last_rtt_ms,omitempty"`
	LastErr    string     `json:"last_err,omitempty"`
	Loss24hPct *float64   `json:"loss_24h_pct,omitempty"`
	Sparkline  []*float64 `json:"sparkline,omitempty"` // 最近 N 个采样点延迟（全丢包为 null）
}

// PingHistoryPoint 节点详情页三网历史趋势数据点
type PingHistoryPoint struct {
	Timestamp int64    `json:"ts"`
	TargetID  string   `json:"target_id"`
	Sent      int      `json:"sent"`
	Recv      int      `json:"recv"`
	LossPct   float64  `json:"loss_pct"`
	RTTAvgMs  *float64 `json:"rtt_avg_ms,omitempty"`
	RTTMinMs  *float64 `json:"rtt_min_ms,omitempty"`
	RTTMaxMs  *float64 `json:"rtt_max_ms,omitempty"`
}

// UpgradeCmd 手动升级指令。服务端故意只给不带统一前缀的站内路径，
// Agent 用自己的 -server 基址解析，这样“内网直连”和“走反代域名”两种部署都不会拼错。
type UpgradeCmd struct {
	Version string `json:"version"`
	Arch    string `json:"arch"`   // linux/amd64，Agent 会核对与本机是否一致
	Path    string `json:"path"`   // 例如 /downloads/falconpulse-agent-linux-amd64
	SHA256  string `json:"sha256"` // 服务端实时计算，防弱网截断与中间人换包
	Size    int64  `json:"size"`
	// GitHubURL 可选兜底：同一份二进制在 GitHub Release 上的地址。
	// 境外机器拉国内 Server 只有几 KB/s，走 GitHub CDN 是 MB/s；sha256 仍然按服务端清单校验，
	// 对不上（比如 data/bin 是本地编译的）就自动换回服务端，不会装错包。
	GitHubURL string `json:"github_url,omitempty"`
}

// HistoryPoint 历史趋势图数据点
type HistoryPoint struct {
	Timestamp  int64              `json:"ts"`
	CPUPct     float64            `json:"cpu_pct"`
	MemPct     float64            `json:"mem_pct"`
	Load1      float64            `json:"load1"`
	NetUpBPS   float64            `json:"net_up_bps"`
	NetDnBPS   float64            `json:"net_dn_bps"`
	DiskMax    float64            `json:"disk_max_pct"`
	DiskMounts map[string]float64 `json:"disk_mounts,omitempty"`
}

// NodeStatus 节点状态枚举
type NodeStatus string

const (
	StatusOnline   NodeStatus = "online"
	StatusUnstable NodeStatus = "unstable" // 断线但尚未超过离线宽限期
	StatusOffline  NodeStatus = "offline"
)

// NodeSnapshot 面向前端展示的节点完整实时快照
type NodeSnapshot struct {
	ID           int64                `json:"id"`
	Name         string               `json:"name"`
	GroupName    string               `json:"group_name"`
	Status       NodeStatus           `json:"status"`
	LastSeen     int64                `json:"last_seen"`
	PrivateIP    string               `json:"private_ip"`
	PublicIP     string               `json:"public_ip"`
	RTTMs        int64                `json:"rtt_ms"`
	SortOrder    int                  `json:"sort_order"`
	ProbeEnabled bool                 `json:"probe_enabled"`
	ProbeTargets []ProbeTargetSummary `json:"probe_targets,omitempty"`
	Host         *HostInfo            `json:"host,omitempty"`
	Metrics      *Metrics             `json:"metrics,omitempty"`
	Token        string               `json:"token,omitempty"` // 仅 Admin 查看/生成安装命令时返回
}

// SystemSettings 系统全局可配置项
type SystemSettings struct {
	OfflineGraceSec int    `json:"offline_grace_sec"` // 离线告警默认宽限期（秒），默认 60
	RawRetainDays   int    `json:"raw_retain_days"`   // 30s 原始表保留天数，默认 7
	AggRetainDays   int    `json:"agg_retain_days"`   // 5m 聚合表保留天数，默认 90
	WebhookURL      string `json:"webhook_url"`       // 通用 Webhook 地址（自建 / 其他系统）
	FeishuWebhook   string `json:"feishu_webhook"`    // 飞书自定义机器人 Webhook
	FeishuSecret    string `json:"feishu_secret"`     // 飞书安全设置「签名校验」密钥，未开启加签则留空
	WecomWebhook    string `json:"wecom_webhook"`     // 企业微信群机器人 Webhook（key 在 URL 里）

	// 企业微信自建应用消息（参考 cgi-bin/gettoken + cgi-bin/message/send）
	WecomAppCorpID     string        `json:"wecom_app_corp_id"`     // 企业 ID（我的企业页面查看）
	WecomAppCorpSecret string        `json:"wecom_app_corp_secret"` // 自建应用 Secret
	WecomAppAgentID    string        `json:"wecom_app_agent_id"`    // 自建应用 AgentId（数字）
	WecomAppToUser     string        `json:"wecom_app_to_user"`     // 接收成员 userid，多个用 | 分隔；@all 表示全员
	WecomAppFormat     string        `json:"wecom_app_format"`      // 消息类型：text / markdown / news（图文）；微信端只认 text 与 news
	TGBotToken         string        `json:"tg_bot_token"`          // Telegram Bot Token（可选）
	TGChatID           string        `json:"tg_chat_id"`            // Telegram Chat ID（可选）
	NotifyRichText     bool          `json:"notify_rich_text"`      // 富文本排版：企微应用消息 markdown / 飞书 post / Telegram HTML（企微群机器人固定纯文本，要 @ 人）
	NotifyPanelURL     string        `json:"notify_panel_url"`      // 面板外链前缀，非空时消息末尾带「打开监控面板」链接
	PublicIPProbe      bool          `json:"public_ip_probe"`       // 纯内网兜底公网 IP 探测开关
	PublicIPSource     string        `json:"public_ip_source"`      // 公网 IP 探测地址；留空 = 按内置候选列表逐个试（改动重启生效）
	AgentGitHubRepo    string        `json:"agent_github_repo"`     // Agent 升级的 GitHub 兜底仓库（owner/repo）；留空 = 只从自己服务器下载
	ProbeIntervalSec   int           `json:"probe_interval_sec"`    // 三网探测间隔（秒），默认 300（5 分钟）
	ProbeCount         int           `json:"probe_count"`           // 每轮探测发包数，默认 4
	ProbeTimeoutMs     int           `json:"probe_timeout_ms"`      // 单包超时（毫秒），默认 2000
	ProbeTargets       []ProbeTarget `json:"probe_targets"`         // 全局三网探测目标列表
}
