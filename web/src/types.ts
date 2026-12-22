export interface DiskMount {
  mount: string
  device: string
  fs_type: string
  used_gb: number
  total_gb: number
  pct: number
}

export interface HostInfo {
  hostname: string
  os: string
  platform: string
  kernel: string
  arch: string
  cpu_model: string
  cpu_cores: number
  mem_total_gb: number
  private_ip: string
  public_ip: string
  disks: DiskMount[]
  // Agent 自身构建信息（旧版 Agent 不上报，字段缺失）
  agent_version?: string
  agent_build_time?: string
  agent_arch?: string
  agent_protocol?: number
}

// 服务器上发布的 Agent 版本清单（GET /api/agent/releases）
export interface AgentReleaseFile {
  sha256: string
  size: number
  path: string
}

export interface AgentRelease {
  version: string
  build_time: string
  protocol: number
  files: Record<string, AgentReleaseFile>
}

export interface Metrics {
  ts: number
  cpu_pct: number
  load1: number
  load5: number
  load15: number
  mem_pct: number
  mem_used_gb: number
  swap_pct: number
  net_up_bps: number
  net_dn_bps: number
  net_tx_tot: number
  net_rx_tot: number
  uptime_sec: number
  disks: DiskMount[]
}

export interface ProbeTarget {
  id: string
  name: string
  type: 'tcp' | 'icmp'
  target: string
  enabled: boolean
}

export interface ProbeTargetSummary {
  target_id: string
  name: string
  type: 'tcp' | 'icmp'
  last_ts?: number
  last_rtt_ms?: number | null
  last_err?: string
  loss_24h_pct?: number | null
  sparkline?: (number | null)[]
}

export interface PingHistoryPoint {
  ts: number
  target_id: string
  sent: number
  recv: number
  loss_pct: number
  rtt_avg_ms?: number | null
  rtt_min_ms?: number | null
  rtt_max_ms?: number | null
}

export interface NodeSnapshot {
  id: number
  name: string
  group_name: string
  status: 'online' | 'unstable' | 'offline'
  last_seen: number
  private_ip: string
  public_ip: string
  rtt_ms: number
  sort_order?: number
  probe_enabled?: boolean
  probe_targets?: ProbeTargetSummary[]
  host?: HostInfo
  metrics?: Metrics
  token?: string
}

export interface HistoryPoint {
  ts: number
  cpu_pct: number
  mem_pct: number
  load1: number
  net_up_bps: number
  net_dn_bps: number
  disk_max_pct: number
  disk_mounts?: Record<string, number>
}

export interface AlertRule {
  id: number
  name: string
  metric: 'cpu' | 'mem' | 'disk'
  threshold: number
  consecutive: number
  enabled: boolean
}

export interface AlertEvent {
  id: number
  node_id: number
  node_name: string
  kind: string
  severity: string
  message: string
  created_at: number
}

export interface SystemSettings {
  offline_grace_sec: number
  raw_retain_days: number
  agg_retain_days: number
  webhook_url: string
  feishu_webhook: string
  feishu_secret: string
  wecom_webhook: string
  wecom_app_corp_id: string
  wecom_app_corp_secret: string
  wecom_app_agent_id: string
  wecom_app_to_user: string
  wecom_app_format: string
  tg_bot_token: string
  tg_chat_id: string
  notify_rich_text: boolean
  notify_panel_url: string
  public_ip_probe: boolean
  public_ip_source: string
  agent_github_repo: string
  probe_interval_sec: number
  probe_count: number
  probe_timeout_ms: number
  probe_targets: ProbeTarget[]
}

export interface User {
  id: number
  username: string
  role: 'admin' | 'viewer'
  /** true = 可查看全部分组；false = 仅可见 allowed_groups 中的分组 */
  allow_all_groups: boolean
  allowed_groups: string[]
  created_at: number
}
