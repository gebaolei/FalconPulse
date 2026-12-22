package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"falconpulse/internal/alert"
	"falconpulse/internal/protocol"
	"falconpulse/internal/storage"

	"github.com/gorilla/websocket"
)

// lastSeenPersistInterval 心跳落库的最小间隔（秒）：够新以让服务端重启后的快照判断准确，
// 又不至于让 Agent 2s 一次的上报把 SQLite 写爆
const lastSeenPersistInterval = 30

type liveState struct {
	name      string
	connected bool
	lastSeen  int64
	// dbSeen 是 last_seen 上次落库的时间。库里那个字段原本只在「连接建立」时写一次，
	// 节点连续在线几小时后它就成了几小时前 —— 服务端一重启，快照拿这个过期值会把健康节点
	// 判成「已连续 559 秒未收到心跳」，顺带补发离线 + 恢复。心跳改成至少每 30s 落一次库。
	dbSeen    int64
	privateIP string
	publicIP  string
	host      *protocol.HostInfo
	metrics   *protocol.Metrics
}

// clientView 描述一个前端 WS 连接的可见范围（viewer 按分组授权）
type clientView struct {
	allowAll bool
	groups   map[string]bool
	// key 用于把相同授权范围的连接归组，同一次广播只序列化一次
	key string
}

func newClientView(allowAll bool, groups []string) clientView {
	v := clientView{allowAll: allowAll, groups: map[string]bool{}}
	if allowAll {
		v.key = "ALL"
		return v
	}
	names := make([]string, 0, len(groups))
	for _, g := range groups {
		n := storage.NormalizeGroupName(g)
		if v.groups[n] {
			continue
		}
		v.groups[n] = true
		names = append(names, n)
	}
	sort.Strings(names)
	v.key = strings.Join(names, "\x00")
	return v
}

func (v clientView) allows(group string) bool {
	if v.allowAll {
		return true
	}
	return v.groups[storage.NormalizeGroupName(group)]
}

func (v clientView) filter(snaps []protocol.NodeSnapshot) []protocol.NodeSnapshot {
	if v.allowAll {
		return snaps
	}
	out := []protocol.NodeSnapshot{}
	for _, s := range snaps {
		if v.allows(s.GroupName) {
			out = append(out, s)
		}
	}
	return out
}

// Hub 管理节点实时状态、前端 WS 广播与历史落盘/清理调度
type Hub struct {
	store  *storage.Store
	alerts *alert.Engine

	mu      sync.RWMutex
	states  map[int64]*liveState
	clients map[*websocket.Conn]clientView
	cliMu   sync.Mutex

	// Agent 连接注册表，用于服务端主动下发手动升级指令与探测配置
	agents map[int64]*agentConn
	agMu   sync.Mutex

	// 三网探测摘要缓存（避免每 2s WS 广播都查 SQLite）
	probeMu      sync.RWMutex
	probeCache   map[int64][]protocol.ProbeTargetSummary
	probeCacheAt int64

	// SuppressOffline 返回 true 时暂时不对该节点做离线判定（例如正在手动升级、进程必然重启）。
	// 由 cmd/server 注入，hub 本身不知道升级状态。
	SuppressOffline func(nodeID int64) bool
}

func New(store *storage.Store, alerts *alert.Engine) *Hub {
	return &Hub{
		store:      store,
		alerts:     alerts,
		states:     make(map[int64]*liveState),
		clients:    make(map[*websocket.Conn]clientView),
		agents:     make(map[int64]*agentConn),
		probeCache: make(map[int64][]protocol.ProbeTargetSummary),
	}
}

// agentConn 一条 Agent 的 WebSocket 连接。
// gorilla/websocket 只允许单个并发 writer，所以所有下行写入走 write 方法串行化。
type agentConn struct {
	nodeID  int64
	conn    *websocket.Conn
	mu      sync.Mutex
	version string // hello 上报的 Agent 版本
	build   string // hello 上报的构建时间（同版本重编时靠它区分）
	arch    string // linux/amd64 之类
	proto   int    // Agent 声明的协议版本
}

func (a *agentConn) write(env protocol.Envelope) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	_ = a.conn.SetWriteDeadline(time.Now().Add(8 * time.Second))
	return a.conn.WriteJSON(env)
}

// RegisterAgent 记录 Agent 连接；同一节点重连时后到的生效，旧连接注销时不会误删新的
func (h *Hub) RegisterAgent(nodeID int64, c *websocket.Conn) *agentConn {
	a := &agentConn{nodeID: nodeID, conn: c}
	h.agMu.Lock()
	h.agents[nodeID] = a
	h.agMu.Unlock()
	return a
}

// UnregisterAgent 注销连接（只删自己那份，避免重连竞态把新连接删掉）
func (h *Hub) UnregisterAgent(nodeID int64, a *agentConn) {
	h.agMu.Lock()
	if cur, ok := h.agents[nodeID]; ok && (a == nil || cur == a) {
		delete(h.agents, nodeID)
	}
	h.agMu.Unlock()
}

// SetAgentBuild 记录 hello 上报的版本 / 构建时间 / 架构 / 协议版本
func (h *Hub) SetAgentBuild(nodeID int64, host *protocol.HostInfo) {
	if host == nil {
		return
	}
	h.agMu.Lock()
	if a, ok := h.agents[nodeID]; ok {
		a.version = host.AgentVersion
		a.build = host.AgentBuildTime
		a.arch = host.AgentArch
		a.proto = host.AgentProtocol
	}
	h.agMu.Unlock()
}

// AgentBuildInfo 当前连接上报的 Agent 构建信息
type AgentBuildInfo struct {
	Version string
	Build   string
	Arch    string
	Proto   int
	Online  bool
}

// AgentBuild 返回当前连接上报的 Agent 构建信息；Online 为 false 时其余值不可用
func (h *Hub) AgentBuild(nodeID int64) AgentBuildInfo {
	h.agMu.Lock()
	defer h.agMu.Unlock()
	a, ok := h.agents[nodeID]
	if !ok {
		return AgentBuildInfo{}
	}
	return AgentBuildInfo{Version: a.version, Build: a.build, Arch: a.arch, Proto: a.proto, Online: true}
}

// SendToAgent 向指定节点下发一条消息；没连接时返回面向用户的中文错误
func (h *Hub) SendToAgent(nodeID int64, env protocol.Envelope) error {
	h.agMu.Lock()
	a := h.agents[nodeID]
	h.agMu.Unlock()
	if a == nil {
		return errors.New("该节点的 Agent 当前未连接，无法远程下发；可复制一键安装命令手动升级")
	}
	if err := a.write(env); err != nil {
		return fmt.Errorf("下发指令失败：%v", err)
	}
	return nil
}

// OnlineAgentIDs 返回当前已连接的所有远程 Agent 节点 ID 快照。
func (h *Hub) OnlineAgentIDs() []int64 {
	h.agMu.Lock()
	defer h.agMu.Unlock()
	ids := make([]int64, 0, len(h.agents))
	for id := range h.agents {
		ids = append(ids, id)
	}
	return ids
}

// RecordPingResults 写入一轮探测结果并刷新该节点的看板摘要缓存。
func (h *Hub) RecordPingResults(nodeID int64, results []protocol.PingResult) {
	if len(results) == 0 {
		return
	}
	if err := h.store.InsertPingResults(nodeID, results); err != nil {
		log.Printf("insert ping results for node %d failed: %v", nodeID, err)
		return
	}
	h.RefreshProbeCache()
}

// RefreshProbeCache 从 SQLite 重新计算所有开启探测节点的摘要（24h 丢包率 + Sparkline）。
func (h *Hub) RefreshProbeCache() {
	cfg, err := h.store.GetSettings()
	if err != nil {
		return
	}
	sums, err := h.store.QueryNodeProbeSummaries(cfg.ProbeTargets, 60)
	if err != nil {
		log.Printf("refresh probe cache failed: %v", err)
		return
	}
	h.probeMu.Lock()
	h.probeCache = sums
	h.probeCacheAt = time.Now().Unix()
	h.probeMu.Unlock()
}

func (h *Hub) SetConnected(nodeID int64, connected bool, remotePubIP string) {
	now := time.Now().Unix()
	h.mu.Lock()
	st := h.getOrCreateLocked(nodeID)
	st.connected = connected
	if connected {
		st.lastSeen = now
		if remotePubIP != "" {
			st.publicIP = remotePubIP
		}
	}
	if connected {
		st.dbSeen = now
	}
	h.mu.Unlock()
	if connected {
		_ = h.store.UpdateNodeLastSeen(nodeID, now)
	}
}

func (h *Hub) UpdateHost(nodeID int64, host *protocol.HostInfo, remotePubIP string) {
	if host == nil {
		return
	}
	now := time.Now().Unix()
	pubIP := remotePubIP
	if pubIP == "" {
		pubIP = host.PublicIP
	}
	host.PublicIP = pubIP

	h.mu.Lock()
	st := h.getOrCreateLocked(nodeID)
	st.connected = true
	st.lastSeen = now
	st.host = host
	if host.PrivateIP != "" {
		st.privateIP = host.PrivateIP
	}
	if pubIP != "" {
		st.publicIP = pubIP
	}
	priv := st.privateIP
	pub := st.publicIP
	h.mu.Unlock()

	_ = h.store.UpdateNodeHost(nodeID, priv, pub, host, now)
	h.SetAgentBuild(nodeID, host)
}

func (h *Hub) SetNodeName(nodeID int64, name string) {
	h.mu.Lock()
	st := h.getOrCreateLocked(nodeID)
	st.name = name
	h.mu.Unlock()
}

func (h *Hub) UpdateMetrics(nodeID int64, nodeName string, m *protocol.Metrics) {
	if m == nil {
		return
	}
	now := time.Now().Unix()
	h.mu.Lock()
	st := h.getOrCreateLocked(nodeID)
	st.connected = true
	st.lastSeen = now
	st.metrics = m
	if st.name != "" {
		nodeName = st.name
	} else if nodeName != "" {
		st.name = nodeName
	}
	h.mu.Unlock()

	go h.alerts.EvaluateMetrics(nodeID, nodeName, m)
}

func (h *Hub) getOrCreateLocked(nodeID int64) *liveState {
	st, ok := h.states[nodeID]
	if !ok {
		st = &liveState{}
		h.states[nodeID] = st
	}
	return st
}

// Snapshots 生成当前所有节点的实时视图快照
func (h *Hub) Snapshots(includeToken bool) ([]protocol.NodeSnapshot, error) {
	records, err := h.store.ListNodes()
	if err != nil {
		return nil, err
	}
	cfg, _ := h.store.GetSettings()
	grace := int64(cfg.OfflineGraceSec)
	if grace < 10 {
		grace = 60
	}
	now := time.Now().Unix()

	h.mu.RLock()
	defer h.mu.RUnlock()
	h.probeMu.RLock()
	defer h.probeMu.RUnlock()

	out := make([]protocol.NodeSnapshot, 0, len(records))
	for _, r := range records {
		snap := protocol.NodeSnapshot{
			ID:           r.ID,
			Name:         r.Name,
			GroupName:    r.GroupName,
			LastSeen:     r.LastSeen,
			PrivateIP:    r.PrivateIP,
			PublicIP:     r.PublicIP,
			SortOrder:    r.SortOrder,
			ProbeEnabled: r.ProbeEnabled,
			Host:         r.Host,
			Status:       protocol.StatusOffline,
		}
		if r.ProbeEnabled {
			if pts := h.probeCache[r.ID]; len(pts) > 0 {
				snap.ProbeTargets = pts
			}
		}
		if includeToken {
			snap.Token = r.Token
		}
		if st, ok := h.states[r.ID]; ok {
			if st.lastSeen > snap.LastSeen {
				snap.LastSeen = st.lastSeen
			}
			if st.privateIP != "" {
				snap.PrivateIP = st.privateIP
			}
			if st.publicIP != "" {
				snap.PublicIP = st.publicIP
			}
			if st.host != nil {
				snap.Host = st.host
			}
			snap.Metrics = st.metrics
			if st.connected && now-st.lastSeen <= 20 {
				snap.Status = protocol.StatusOnline
			} else if snap.LastSeen > 0 && now-snap.LastSeen < grace {
				snap.Status = protocol.StatusUnstable
			}
		} else if snap.LastSeen > 0 && now-snap.LastSeen < grace {
			snap.Status = protocol.StatusUnstable
		}
		out = append(out, snap)
	}
	return out, nil
}

// AddClient 注册前端 WS 连接，并记录该用户的分组可见范围
func (h *Hub) AddClient(c *websocket.Conn, allowAll bool, groups []string) {
	h.cliMu.Lock()
	h.clients[c] = newClientView(allowAll, groups)
	h.cliMu.Unlock()
}

// WriteInitialSnapshot 建立连接时先下发一份按权限过滤的完整快照
func (h *Hub) WriteInitialSnapshot(c *websocket.Conn, allowAll bool, groups []string) error {
	v := newClientView(allowAll, groups)
	snaps, err := h.Snapshots(false)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{"type": "nodes", "nodes": v.filter(snaps)})
	if err != nil {
		return err
	}
	_ = c.SetWriteDeadline(time.Now().Add(3 * time.Second))
	return c.WriteMessage(websocket.TextMessage, payload)
}

func (h *Hub) RemoveClient(c *websocket.Conn) {
	h.cliMu.Lock()
	delete(h.clients, c)
	h.cliMu.Unlock()
}

func (h *Hub) BroadcastNow() {
	go h.broadcast()
}

// Start 启动后台定时任务：WS 广播、30s 原始落盘、5m 聚合、离线告警检查、过期清理
func (h *Hub) Start(ctx context.Context) {
	broadcastTicker := time.NewTicker(2 * time.Second)
	rawTicker := time.NewTicker(30 * time.Second)
	aggTicker := time.NewTicker(5 * time.Minute)
	cleanupTicker := time.NewTicker(1 * time.Hour)
	offlineTicker := time.NewTicker(5 * time.Second)

	defer broadcastTicker.Stop()
	defer rawTicker.Stop()
	defer aggTicker.Stop()
	defer cleanupTicker.Stop()
	defer offlineTicker.Stop()

	// 启动时预热一次三网摘要缓存
	h.RefreshProbeCache()

	for {
		select {
		case <-ctx.Done():
			return
		case <-broadcastTicker.C:
			h.broadcast()
		case <-offlineTicker.C:
			h.checkOfflineNodes()
		case <-rawTicker.C:
			h.flushRawMetrics()
			h.RefreshProbeCache()
		case <-aggTicker.C:
			if err := h.store.Aggregate5m(); err != nil {
				log.Printf("aggregate 5m failed: %v", err)
			}
			if err := h.store.AggregatePing5m(); err != nil {
				log.Printf("aggregate ping 5m failed: %v", err)
			}
		case <-cleanupTicker.C:
			if cfg, err := h.store.GetSettings(); err == nil {
				if err := h.store.CleanupExpired(cfg.RawRetainDays, cfg.AggRetainDays); err != nil {
					log.Printf("cleanup failed: %v", err)
				}
			}
		}
	}
}

func (h *Hub) broadcast() {
	h.cliMu.Lock()
	if len(h.clients) == 0 {
		h.cliMu.Unlock()
		return
	}
	// 按授权范围归组，相同权限的连接共用一份序列化结果
	views := make(map[string]clientView)
	connsByView := make(map[string][]*websocket.Conn, len(h.clients))
	for c, v := range h.clients {
		views[v.key] = v
		connsByView[v.key] = append(connsByView[v.key], c)
	}
	h.cliMu.Unlock()

	snaps, err := h.Snapshots(false)
	if err != nil {
		return
	}

	for key, conns := range connsByView {
		payload, err := json.Marshal(map[string]any{
			"type":  "nodes",
			"nodes": views[key].filter(snaps),
		})
		if err != nil {
			continue
		}
		for _, c := range conns {
			_ = c.SetWriteDeadline(time.Now().Add(3 * time.Second))
			if err := c.WriteMessage(websocket.TextMessage, payload); err != nil {
				_ = c.Close()
				h.RemoveClient(c)
			}
		}
	}
}

func (h *Hub) checkOfflineNodes() {
	cfg, err := h.store.GetSettings()
	if err != nil {
		return
	}
	snaps, err := h.Snapshots(false)
	if err != nil {
		return
	}
	now := time.Now().Unix()
	for _, s := range snaps {
		if s.LastSeen == 0 {
			continue // 从未上过线的节点不触发离线告警
		}
		if h.SuppressOffline != nil && h.SuppressOffline(s.ID) {
			continue // 正在手动升级，进程必然重启几十秒，不要把离线刷屏
		}
		offlineSec := now - s.LastSeen
		h.alerts.CheckOffline(s.ID, s.Name, s.Status, offlineSec, cfg.OfflineGraceSec)
	}
}

func (h *Hub) flushRawMetrics() {
	now := time.Now().Unix()
	ts := (now / 30) * 30

	// 这里要写 st.dbSeen，所以用写锁而不是读锁
	h.mu.Lock()
	type item struct {
		nodeID int64
		pt     protocol.HistoryPoint
	}
	type nodeSeen struct {
		nodeID int64
		ts     int64
	}
	var batch []item
	var beats []nodeSeen
	for nodeID, st := range h.states {
		if st.metrics == nil || now-st.lastSeen > 30 {
			continue
		}
		if now-st.dbSeen >= lastSeenPersistInterval {
			beats = append(beats, nodeSeen{nodeID: nodeID, ts: st.lastSeen})
			st.dbSeen = now // 先推进，写库失败也只会让库里的值晚一个周期
		}
		var diskMounts map[string]float64
		if len(st.metrics.Disks) > 0 {
			diskMounts = make(map[string]float64, len(st.metrics.Disks))
			for _, d := range st.metrics.Disks {
				diskMounts[d.Mount] = d.Pct
			}
		}
		batch = append(batch, item{
			nodeID: nodeID,
			pt: protocol.HistoryPoint{
				Timestamp:  ts,
				CPUPct:     st.metrics.CPUPct,
				MemPct:     st.metrics.MemPct,
				Load1:      st.metrics.Load1,
				NetUpBPS:   st.metrics.NetUpBPS,
				NetDnBPS:   st.metrics.NetDnBPS,
				DiskMax:    alert.MaxDiskPct(st.metrics.Disks),
				DiskMounts: diskMounts,
			},
		})
	}
	h.mu.Unlock()

	for _, it := range batch {
		_ = h.store.InsertRawMetric(it.nodeID, it.pt)
	}
	for _, b := range beats {
		if err := h.store.UpdateNodeLastSeen(b.nodeID, b.ts); err != nil {
			log.Printf("persist last_seen for node %d failed: %v", b.nodeID, err)
		}
	}
}
