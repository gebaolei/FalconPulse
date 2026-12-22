package main

import (
	"context"
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"falconpulse/internal/alert"
	"falconpulse/internal/buildinfo"
	"falconpulse/internal/collector"
	"falconpulse/internal/hub"
	"falconpulse/internal/netprobe"
	"falconpulse/internal/notify"
	"falconpulse/internal/protocol"
	"falconpulse/internal/release"
	"falconpulse/internal/storage"

	"github.com/gorilla/websocket"
)

//go:embed all:dist
var embeddedWeb embed.FS

const sessionCookie = "fp_session"

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool { return true },
}

type Server struct {
	store    *storage.Store
	hub      *hub.Hub
	alerts   *alert.Engine
	binDir   string
	basePath string // 统一 URL 前缀，形如 /pulse；为空表示挂在根路径

	// upgrades 手动升级在途状态（只在管理员点“升级”时写入）
	upgrades *upgradeTracker

	// 本机自监控节点的三网探测调度器
	selfMu     sync.Mutex
	selfNodeID int64
	selfProbe  *netprobe.Runner
}

func main() {
	addr := flag.String("addr", envOrDefault("FP_ADDR", ":8080"), "HTTP listen address")
	dbPath := flag.String("db", envOrDefault("FP_DB", "./data/falconpulse.db"), "SQLite database path")
	adminUser := flag.String("admin-user", envOrDefault("FP_ADMIN_USER", "admin"), "initial admin username")
	adminPass := flag.String("admin-pass", envOrDefault("FP_ADMIN_PASS", "admin123"), "initial admin password")
	binDir := flag.String("bin-dir", envOrDefault("FP_BIN_DIR", "./data/bin"), "directory holding agent binaries for download")
	selfMonitor := flag.Bool("self-monitor", envOrDefault("FP_SELF_MONITOR", "true") == "true", "monitor the server host itself")
	selfName := flag.String("self-name", envOrDefault("FP_SELF_NAME", ""), "display name for the built-in self-monitoring node")
	basePathFlag := flag.String("base-path", envOrDefault("FP_BASE_PATH", "/pulse"), "unified URL prefix serving UI, API, install.sh and downloads (empty or / means root path)")
	flag.Parse()

	basePath, err := normalizeBasePath(*basePathFlag)
	if err != nil {
		log.Fatalf("invalid base path: %v", err)
	}

	store, err := storage.Open(*dbPath)
	if err != nil {
		log.Fatalf("open sqlite failed: %v", err)
	}
	defer store.Close()

	if err := store.EnsureAdminUser(*adminUser, *adminPass); err != nil {
		log.Fatalf("ensure admin failed: %v", err)
	}

	alertEngine := alert.NewEngine(store)
	h := hub.New(store, alertEngine)
	srv := &Server{
		store:    store,
		hub:      h,
		alerts:   alertEngine,
		binDir:   *binDir,
		basePath: basePath,
		upgrades: newUpgradeTracker(),
	}
	// 升级会重启 Agent 进程，这几十秒不该刷离线告警
	h.SuppressOffline = srv.upgrades.InProgress
	// 服务端自己重启时，早已离线的节点不该再被补发一对离线 / 恢复通知
	seedOfflineStates(store, alertEngine)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go h.Start(ctx)
	if *selfMonitor {
		go srv.startSelfMonitor(ctx, *selfName)
	}

	mux := http.NewServeMux()

	// 公开端点：登录、一键安装脚本、Agent 二进制下载、Agent WS 上报
	mux.HandleFunc("POST /api/auth/login", srv.handleLogin)
	mux.HandleFunc("POST /api/auth/logout", srv.handleLogout)
	mux.HandleFunc("GET /api/auth/me", srv.requireAuth(srv.handleMe))
	mux.HandleFunc("GET /install.sh", srv.handleInstallScript)
	mux.HandleFunc("GET /downloads/{file}", srv.handleDownloadBinary)
	mux.HandleFunc("GET /api/agent/ws", srv.handleAgentWS)

	// 前端实时 WS
	mux.HandleFunc("GET /api/ws", srv.requireAuth(srv.handleWebWS))

	// 节点与历史
	mux.HandleFunc("GET /api/nodes", srv.requireAuth(srv.handleListNodes))
	mux.HandleFunc("POST /api/nodes", srv.requireAdmin(srv.handleCreateNode))
	mux.HandleFunc("PUT /api/nodes/reorder", srv.requireAdmin(srv.handleReorderNodes))
	mux.HandleFunc("PUT /api/nodes/{id}", srv.requireAdmin(srv.handleUpdateNode))
	mux.HandleFunc("DELETE /api/nodes/{id}", srv.requireAdmin(srv.handleDeleteNode))
	mux.HandleFunc("GET /api/nodes/{id}/history", srv.requireAuth(srv.handleNodeHistory))
	mux.HandleFunc("GET /api/nodes/{id}/ping-history", srv.requireAuth(srv.handleNodePingHistory))

	// 手动升级 Agent（仅 Admin，服务端不做任何自动升级）
	mux.HandleFunc("POST /api/nodes/{id}/upgrade", srv.requireAdmin(srv.handleUpgradeAgent))
	mux.HandleFunc("POST /api/agent/upgrade-all", srv.requireAdmin(srv.handleUpgradeAll))

	// 告警规则与事件
	mux.HandleFunc("GET /api/alerts/rules", srv.requireAuth(srv.handleListRules))
	mux.HandleFunc("POST /api/alerts/rules", srv.requireAdmin(srv.handleSaveRule))
	mux.HandleFunc("PUT /api/alerts/rules/{id}", srv.requireAdmin(srv.handleSaveRule))
	mux.HandleFunc("DELETE /api/alerts/rules/{id}", srv.requireAdmin(srv.handleDeleteRule))
	mux.HandleFunc("GET /api/alerts/events", srv.requireAuth(srv.handleListEvents))

	// 系统设置（离线宽限期、30s/5m 保留天数、通知渠道）
	mux.HandleFunc("GET /api/settings", srv.requireAuth(srv.handleGetSettings))
	mux.HandleFunc("GET /api/agent/releases", srv.requireAuth(srv.handleAgentReleases))
	mux.HandleFunc("PUT /api/settings", srv.requireAdmin(srv.handleSaveSettings))
	// 通知渠道发送测试（可使用未保存的输入值直接测试）
	mux.HandleFunc("POST /api/notify/test", srv.requireAdmin(srv.handleNotifyTest))

	// 团队成员管理（仅 Admin）
	mux.HandleFunc("GET /api/users", srv.requireAdmin(srv.handleListUsers))
	mux.HandleFunc("POST /api/users", srv.requireAdmin(srv.handleCreateUser))
	mux.HandleFunc("DELETE /api/users/{id}", srv.requireAdmin(srv.handleDeleteUser))
	// 账号自助修改 + 管理员改他人（Go 路由中静态路径 me 优先于 {id}）
	mux.HandleFunc("PUT /api/users/me", srv.requireAuth(srv.handleUpdateMe))
	mux.HandleFunc("PUT /api/users/{id}", srv.requireAdmin(srv.handleUpdateUser))

	// 内嵌 Vue 3 SPA 静态资源托管
	subFS, err := fs.Sub(embeddedWeb, "dist")
	if err != nil {
		log.Fatalf("embed dist failed: %v", err)
	}
	// 预渲染入口 HTML：注入统一前缀的 <base> 与 window.__FP_BASE__
	rawIndex, err := fs.ReadFile(subFS, "index.html")
	if err != nil {
		log.Fatalf("frontend assets missing (run \"make build\" first): %v", err)
	}
	indexHTML := injectBaseTag(rawIndex, basePath)

	fileServer := http.FileServer(http.FS(subFS))
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p != "" {
			if _, err := fs.Stat(subFS, p); err == nil {
				fileServer.ServeHTTP(w, r)
				return
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(indexHTML)
	})

	httpSrv := &http.Server{
		Addr:              *addr,
		Handler:           mountUnderBase(mux, basePath),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
	}()

	log.Printf("falconPulse server %s listening on %s (db: %s, base path: %s)", buildinfo.String(), *addr, *dbPath, basePathLabel(basePath))
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("server failed: %v", err)
	}
}

// --- Auth 中间件 ---

type authedHandler func(w http.ResponseWriter, r *http.Request, user *storage.User)

func (s *Server) currentUser(r *http.Request) *storage.User {
	var tok string
	if c, err := r.Cookie(sessionCookie); err == nil {
		tok = c.Value
	}
	if tok == "" {
		auth := r.Header.Get("Authorization")
		if strings.HasPrefix(auth, "Bearer ") {
			tok = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		}
	}
	if tok == "" {
		return nil
	}
	u, err := s.store.GetSessionUser(tok)
	if err != nil {
		return nil
	}
	return u
}

func (s *Server) requireAuth(next authedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u := s.currentUser(r)
		if u == nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "未登录或登录已过期"})
			return
		}
		next(w, r, u)
	}
}

func (s *Server) requireAdmin(next authedHandler) http.HandlerFunc {
	return s.requireAuth(func(w http.ResponseWriter, r *http.Request, u *storage.User) {
		if u.Role != "admin" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "需要管理员权限"})
			return
		}
		next(w, r, u)
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式错误"})
		return
	}
	u, err := s.store.VerifyUser(strings.TrimSpace(body.Username), body.Password)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
		return
	}
	tok, err := s.store.CreateSession(u.ID, 7*24*time.Hour)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "创建会话失败"})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    tok,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   7 * 24 * 3600,
	})
	writeJSON(w, http.StatusOK, map[string]any{"user": u, "token": tok})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" {
		_ = s.store.DeleteSession(c.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request, u *storage.User) {
	writeJSON(w, http.StatusOK, map[string]any{"user": u})
}

// --- WebSocket：Agent 上报 ---

func (s *Server) handleAgentWS(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(r.Header.Get("X-Agent-Token"))
	if token == "" {
		token = strings.TrimSpace(r.URL.Query().Get("token"))
	}
	if token == "" {
		http.Error(w, "missing token", http.StatusUnauthorized)
		return
	}
	node, err := s.store.GetNodeByToken(token)
	if err != nil {
		http.Error(w, "invalid token", http.StatusUnauthorized)
		return
	}

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	remotePubIP := extractPublicIP(r)
	s.hub.SetConnected(node.ID, true, remotePubIP)
	defer s.hub.SetConnected(node.ID, false, "")
	// 注册连接，服务端才能主动下发手动升级指令与探测配置
	agent := s.hub.RegisterAgent(node.ID, conn)
	defer s.hub.UnregisterAgent(node.ID, agent)

	// 连接建立后立即下发最新探测配置
	s.pushProbeConfig(node.ID)

	// 强心跳读超时（跨境半开连接防护）
	_ = conn.SetReadDeadline(time.Now().Add(35 * time.Second))
	conn.SetPingHandler(func(appData string) error {
		_ = conn.SetReadDeadline(time.Now().Add(35 * time.Second))
		return conn.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(5*time.Second))
	})

	for {
		var env protocol.Envelope
		if err := conn.ReadJSON(&env); err != nil {
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(35 * time.Second))
		switch env.Type {
		case protocol.MsgHello:
			s.hub.UpdateHost(node.ID, env.Host, remotePubIP)
			s.pushProbeConfig(node.ID)
		case protocol.MsgMetrics:
			s.hub.UpdateMetrics(node.ID, node.Name, env.Metrics)
		case protocol.MsgPing:
			go s.hub.RecordPingResults(node.ID, env.PingResults)
		}
	}
}

// --- WebSocket：前端实时订阅 ---

func (s *Server) handleWebWS(w http.ResponseWriter, r *http.Request, u *storage.User) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	// 按登录用户的分组授权下发，避免 viewer 通过 WS 拿到全量节点
	s.hub.AddClient(conn, seesAllGroups(u), u.AllowedGroups)
	defer s.hub.RemoveClient(conn)

	// 连接立即推送一次快照
	if err := s.hub.WriteInitialSnapshot(conn, seesAllGroups(u), u.AllowedGroups); err != nil {
		return
	}
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
	}
}

// seesAllGroups admin 或未收窄授权范围的 viewer 可看到全部分组。
func seesAllGroups(u *storage.User) bool {
	return u != nil && (u.Role == "admin" || u.AllowAllGroups)
}

// filterSnapsForUser 服务端按分组授权过滤实时快照。
func filterSnapsForUser(snaps []protocol.NodeSnapshot, u *storage.User) []protocol.NodeSnapshot {
	if seesAllGroups(u) {
		return snaps
	}
	out := []protocol.NodeSnapshot{}
	for _, sn := range snaps {
		if u.CanViewGroup(sn.GroupName) {
			out = append(out, sn)
		}
	}
	return out
}

// --- 节点 API ---

func (s *Server) handleListNodes(w http.ResponseWriter, r *http.Request, u *storage.User) {
	snaps, err := s.hub.Snapshots(u.Role == "admin")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"nodes": filterSnapsForUser(snaps, u)})
}

func (s *Server) handleCreateNode(w http.ResponseWriter, r *http.Request, u *storage.User) {
	var body struct {
		Name      string `json:"name"`
		GroupName string `json:"group_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Name) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "节点名称不能为空"})
		return
	}
	node, err := s.store.CreateNode(strings.TrimSpace(body.Name), strings.TrimSpace(body.GroupName))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	baseURL := s.externalBaseURL(r)
	writeJSON(w, http.StatusCreated, map[string]any{
		"node":            node,
		"install_command": "curl -fsSL " + baseURL + "/install.sh | sudo bash -s -- " + node.Token,
	})
}

func (s *Server) handleReorderNodes(w http.ResponseWriter, r *http.Request, u *storage.User) {
	var body struct {
		IDs []int64 `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式错误"})
		return
	}
	if len(body.IDs) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "节点 ID 列表不能为空"})
		return
	}
	if err := s.store.ReorderNodes(body.IDs); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.hub.BroadcastNow()
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleUpdateNode(w http.ResponseWriter, r *http.Request, u *storage.User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid id"})
		return
	}
	var body struct {
		Name         string `json:"name"`
		GroupName    string `json:"group_name"`
		ProbeEnabled *bool  `json:"probe_enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Name) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "节点名称不能为空"})
		return
	}
	name := strings.TrimSpace(body.Name)
	group := strings.TrimSpace(body.GroupName)
	if group == "" {
		group = "默认"
	}
	if err := s.store.UpdateNodeMeta(id, name, group); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if body.ProbeEnabled != nil {
		if err := s.store.SetNodeProbeEnabled(id, *body.ProbeEnabled); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		s.pushProbeConfig(id)
		go s.hub.RefreshProbeCache()
	}
	s.hub.SetNodeName(id, name)
	s.hub.BroadcastNow()
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleDeleteNode(w http.ResponseWriter, r *http.Request, u *storage.User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid id"})
		return
	}
	if err := s.store.DeleteNode(id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleNodeHistory(w http.ResponseWriter, r *http.Request, u *storage.User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid id"})
		return
	}
	if s.denyIfNoAccess(w, u, id) {
		return
	}
	rangeStr := r.URL.Query().Get("range")
	var since int64 = 24 * 3600
	switch rangeStr {
	case "1h":
		since = 3600
	case "6h":
		since = 6 * 3600
	case "24h":
		since = 24 * 3600
	case "7d":
		since = 7 * 24 * 3600
	case "30d":
		since = 30 * 24 * 3600
	case "90d":
		since = 90 * 24 * 3600
	}
	pts, source, err := s.store.QueryHistory(id, since)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"points": pts, "source": source})
}

func (s *Server) handleNodePingHistory(w http.ResponseWriter, r *http.Request, u *storage.User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid id"})
		return
	}
	if s.denyIfNoAccess(w, u, id) {
		return
	}
	node, err := s.store.GetNodeByID(id)
	if err != nil || node == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "节点不存在"})
		return
	}
	var since int64 = 24 * 3600
	switch r.URL.Query().Get("range") {
	case "1h":
		since = 3600
	case "6h":
		since = 6 * 3600
	case "24h":
		since = 24 * 3600
	case "7d":
		since = 7 * 24 * 3600
	case "30d":
		since = 30 * 24 * 3600
	case "90d":
		since = 90 * 24 * 3600
	}
	pts, source, err := s.store.QueryPingHistory(id, since)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	cfg, _ := s.store.GetSettings()
	targets := make([]protocol.ProbeTarget, 0, len(cfg.ProbeTargets))
	for _, t := range cfg.ProbeTargets {
		if t.Enabled {
			targets = append(targets, t)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"probe_enabled": node.ProbeEnabled,
		"targets":       targets,
		"points":        pts,
		"source":        source,
	})
}

func buildProbeConfig(enabled bool, cfg protocol.SystemSettings) protocol.ProbeConfig {
	return netprobe.NormalizeConfig(protocol.ProbeConfig{
		Enabled:     enabled,
		IntervalSec: cfg.ProbeIntervalSec,
		Count:       cfg.ProbeCount,
		TimeoutMs:   cfg.ProbeTimeoutMs,
		Targets:     cfg.ProbeTargets,
	})
}

func (s *Server) pushProbeConfig(nodeID int64) {
	node, err := s.store.GetNodeByID(nodeID)
	if err != nil || node == nil {
		return
	}
	cfg, err := s.store.GetSettings()
	if err != nil {
		return
	}
	pc := buildProbeConfig(node.ProbeEnabled, cfg)

	s.selfMu.Lock()
	isSelf := s.selfNodeID == nodeID && s.selfProbe != nil
	runner := s.selfProbe
	s.selfMu.Unlock()
	if isSelf {
		runner.UpdateConfig(pc)
		return
	}

	_ = s.hub.SendToAgent(nodeID, protocol.Envelope{
		Type:   protocol.MsgConfig,
		Config: &pc,
	})
}

func (s *Server) pushAllProbeConfigs() {
	cfg, err := s.store.GetSettings()
	if err != nil {
		return
	}
	nodes, err := s.store.ListNodes()
	if err != nil {
		return
	}
	enabledByID := make(map[int64]bool, len(nodes))
	for _, n := range nodes {
		enabledByID[n.ID] = n.ProbeEnabled
	}

	s.selfMu.Lock()
	selfID, runner := s.selfNodeID, s.selfProbe
	s.selfMu.Unlock()
	if runner != nil && selfID > 0 {
		runner.UpdateConfig(buildProbeConfig(enabledByID[selfID], cfg))
	}

	for _, id := range s.hub.OnlineAgentIDs() {
		pc := buildProbeConfig(enabledByID[id], cfg)
		_ = s.hub.SendToAgent(id, protocol.Envelope{
			Type:   protocol.MsgConfig,
			Config: &pc,
		})
	}
}

// nodeGroupOf 用于服务端鉴权：找不到节点时返回 false。
func (s *Server) nodeGroupOf(id int64) (string, bool) {
	node, err := s.store.GetNodeByID(id)
	if err != nil || node == nil {
		return "", false
	}
	return node.GroupName, true
}

// denyIfNoAccess 检查当前用户是否有权查看该节点，无权时写回 403。
func (s *Server) denyIfNoAccess(w http.ResponseWriter, u *storage.User, nodeID int64) bool {
	if seesAllGroups(u) {
		return false
	}
	group, ok := s.nodeGroupOf(nodeID)
	if !ok {
		http.Error(w, "节点不存在", http.StatusNotFound)
		return true
	}
	if !u.CanViewGroup(group) {
		http.Error(w, "无权查看该节点（未授权分组）", http.StatusForbidden)
		return true
	}
	return false
}

// seedOfflineStates 把超过离线宽限期的节点标成「已告警」，只影响内存里的告警状态位，
// 面板上它们照样显示离线，节点回来时仍会正常推一条「已恢复上线」。
func seedOfflineStates(st *storage.Store, eng *alert.Engine) {
	cfg, err := st.GetSettings()
	if err != nil {
		return
	}
	nodes, err := st.ListNodes()
	if err != nil {
		return
	}
	now := time.Now().Unix()
	var stale []int64
	for _, n := range nodes {
		if n.LastSeen > 0 && now-n.LastSeen > int64(cfg.OfflineGraceSec) {
			stale = append(stale, n.ID)
		}
	}
	if len(stale) > 0 {
		eng.SeedOfflineStates(stale)
		log.Printf("seeded %d node(s) as already offline; restart will not re-alert them", len(stale))
	}
}

// notifyFormatName 告诉前端本次实际用的报文格式，免得“设了 markdown 但微信里看不到”查不清
func notifyFormatName(cfg notify.Config, channel string) string {
	switch channel {
	case notify.ChannelWecomApp:
		return notify.ConfigFormat(cfg)
	case notify.ChannelFeishu:
		if cfg.RichText {
			return "post"
		}
		return "text"
	case notify.ChannelTelegram:
		if cfg.RichText {
			return "HTML"
		}
		return "text"
	case notify.ChannelWecom:
		return "text"
	}
	return "json"
}

// handleNotifyTest 向单个渠道发一条测试文本，直接把 code / errmsg 回显给前端。
// body 里的 url / secret / token / chat_id 会覆盖已保存配置（传空字符串表示清空），
// 因此填完输入框就能直接测，不必须先保存。
func (s *Server) handleNotifyTest(w http.ResponseWriter, r *http.Request, u *storage.User) {
	var body struct {
		Channel    string  `json:"channel"`
		URL        *string `json:"url"`
		Secret     *string `json:"secret"`
		Token      *string `json:"token"`
		ChatID     *string `json:"chat_id"`
		CorpID     *string `json:"corp_id"`
		CorpSecret *string `json:"corp_secret"`
		AgentID    *string `json:"agent_id"`
		ToUser     *string `json:"to_user"`
		APIBase    *string `json:"api_base"`  // 可选：改企业微信 API 域名（私有化代理 / 联调用）
		RichText   *bool   `json:"rich_text"` // 可选：本次测试用富文本还是纯文本（不传就用已保存设置）
		Format     *string `json:"format"`    // 可选：企业微信应用消息类型 text / markdown / news
		PanelURL   *string `json:"panel_url"` // 可选：面板外链前缀，非空时测试消息也带面板链接
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式错误"})
		return
	}
	channel := strings.TrimSpace(body.Channel)
	switch channel {
	case notify.ChannelFeishu, notify.ChannelWecom, notify.ChannelWecomApp, notify.ChannelWebhook, notify.ChannelTelegram:
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "channel 只能是 feishu / wecom / wecom_app / webhook / telegram"})
		return
	}

	cfg, err := s.store.GetSettings()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	notifier := notify.FromSettings(cfg)
	if body.URL != nil {
		switch channel {
		case notify.ChannelFeishu:
			notifier.FeishuWebhook = strings.TrimSpace(*body.URL)
		case notify.ChannelWecom:
			notifier.WecomWebhook = strings.TrimSpace(*body.URL)
		case notify.ChannelWebhook:
			notifier.WebhookURL = strings.TrimSpace(*body.URL)
		}
	}
	if body.Secret != nil {
		notifier.FeishuSecret = strings.TrimSpace(*body.Secret)
	}
	if body.Token != nil {
		notifier.TGBotToken = strings.TrimSpace(*body.Token)
	}
	if body.ChatID != nil {
		notifier.TGChatID = strings.TrimSpace(*body.ChatID)
	}
	if body.CorpID != nil {
		notifier.WecomAppCorpID = strings.TrimSpace(*body.CorpID)
	}
	if body.CorpSecret != nil {
		notifier.WecomAppCorpSecret = strings.TrimSpace(*body.CorpSecret)
	}
	if body.AgentID != nil {
		notifier.WecomAppAgentID = strings.TrimSpace(*body.AgentID)
	}
	if body.ToUser != nil {
		notifier.WecomAppToUser = strings.TrimSpace(*body.ToUser)
	}
	if body.APIBase != nil && channel == notify.ChannelWecomApp {
		notifier.WecomAPIBase = strings.TrimSpace(*body.APIBase)
	}
	if body.RichText != nil {
		notifier.RichText = *body.RichText
	}
	if body.Format != nil && channel == notify.ChannelWecomApp {
		notifier.WecomAppFormat = strings.ToLower(strings.TrimSpace(*body.Format))
	}
	if body.PanelURL != nil {
		notifier.PanelURL = strings.TrimSpace(*body.PanelURL)
	}

	host, _ := os.Hostname()
	if host == "" {
		host = "falconpulse"
	}
	title := "[falconPulse] 通知测试"
	msg := notify.Message{
		Title:    title,
		Body:     "这是一条 falconPulse 告警通道测试消息，收到即表示配置生效。",
		NodeName: host, // 逐行排版里会带出「👤 节点: 主机名」，一眼看出是哪台机器发的
		Text:     fmt.Sprintf("%s\n这是一条 falconPulse 告警通道测试消息，收到即表示配置生效。\n来源主机: %s\n时间: %s", title, host, time.Now().Format("2006-01-02 15:04:05")),
		Kind:     "test",
		Severity: "info",
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	res := notify.NewWithClient(notifier, &http.Client{Timeout: 12 * time.Second}).Send(ctx, channel, msg)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           res.OK,
		"channel":      res.Channel,
		"channel_name": notify.ChannelName(res.Channel),
		"code":         res.Code,
		"detail":       res.Detail,
		"enabled":      notifier.Enabled(channel),
		"rich_text":    notifier.RichText && channel != notify.ChannelWecom, // 群机器人始终纯文本
		"format":       notifyFormatName(notifier, channel),
	})
}

// --- 告警 API ---

func (s *Server) handleListRules(w http.ResponseWriter, r *http.Request, u *storage.User) {
	rules, err := s.store.ListAlertRules()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": rules})
}

func (s *Server) handleSaveRule(w http.ResponseWriter, r *http.Request, u *storage.User) {
	var rule storage.AlertRule
	if err := json.NewDecoder(r.Body).Decode(&rule); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式错误"})
		return
	}
	if idStr := r.PathValue("id"); idStr != "" {
		if id, err := strconv.ParseInt(idStr, 10, 64); err == nil {
			rule.ID = id
		}
	}
	if err := s.store.SaveAlertRule(&rule); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rule": rule})
}

func (s *Server) handleDeleteRule(w http.ResponseWriter, r *http.Request, u *storage.User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid id"})
		return
	}
	if err := s.store.DeleteAlertRule(id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleListEvents(w http.ResponseWriter, r *http.Request, u *storage.User) {
	events, err := s.store.ListAlertEvents(100)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if !seesAllGroups(u) {
		// 告警事件按所属节点的分组过滤；节点已删除时事件对受限账号不可见
		nodes, _ := s.store.ListNodes()
		groupOf := map[int64]string{}
		for _, n := range nodes {
			groupOf[n.ID] = n.GroupName
		}
		filtered := []storage.AlertEvent{}
		for _, ev := range events {
			// node_id == 0 是平台级事件（如通知渠道推送失败），不按分组过滤
			group, ok := groupOf[ev.NodeID]
			if ev.NodeID == 0 || (ok && u.CanViewGroup(group)) {
				filtered = append(filtered, ev)
			}
		}
		events = filtered
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events})
}

// --- 系统设置 API ---

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request, u *storage.User) {
	cfg, err := s.store.GetSettings()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	// 非管理员隐藏敏感通知密钥
	if u.Role != "admin" {
		cfg.WebhookURL = ""
		cfg.FeishuWebhook = ""
		cfg.FeishuSecret = ""
		cfg.WecomWebhook = ""
		cfg.WecomAppCorpSecret = ""
		cfg.TGBotToken = ""
		cfg.TGChatID = ""
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": cfg})
}

func (s *Server) handleSaveSettings(w http.ResponseWriter, r *http.Request, u *storage.User) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求读取失败"})
		return
	}
	cur, err := s.store.GetSettings()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	// 只覆盖本次请求里出现的字段：避免旧版页面保存时把不认识的设置项清空
	cfg, err := mergeSettingsRequest(raw, cur)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := s.store.SaveSettings(cfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	// 改了企业 ID / Secret 后不能让旧的 access_token 缓存继续生效
	notify.ClearWecomTokenCache()
	// 探测目标或开关可能已调整，立即刷新缓存并下发给本机及所有在线 Agent
	go func() {
		s.pushAllProbeConfigs()
		s.hub.RefreshProbeCache()
		s.hub.BroadcastNow()
	}()
	// 保存后立即应用一次过期清理，避免等待定时周期
	go func() {
		_ = s.store.CleanupExpired(cfg.RawRetainDays, cfg.AggRetainDays)
	}()
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// --- 团队成员 API ---

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request, u *storage.User) {
	users, err := s.store.ListUsers()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": users})
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request, u *storage.User) {
	var body struct {
		Username       string    `json:"username"`
		Password       string    `json:"password"`
		Role           string    `json:"role"`
		AllowAllGroups *bool     `json:"allow_all_groups"`
		AllowedGroups  *[]string `json:"allowed_groups"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式错误"})
		return
	}
	username := strings.TrimSpace(body.Username)
	if msg := validateUsername(username); msg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return
	}
	if len(body.Password) < 6 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "密码至少 6 位"})
		return
	}
	if body.Role != "admin" && body.Role != "viewer" {
		body.Role = "viewer"
	}
	taken, err := s.store.UsernameTaken(username, 0)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if taken {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "用户名已存在"})
		return
	}
	nu, err := s.store.CreateUser(username, body.Password, body.Role)
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "用户名已存在或创建失败"})
		return
	}
	// 新建用户默认全部可见，只有显式收窄时才写入分组列表
	if body.AllowAllGroups != nil && !*body.AllowAllGroups {
		groups := []string{}
		if body.AllowedGroups != nil {
			groups = *body.AllowedGroups
		}
		if err := s.store.SetUserGroupGrants(nu.ID, false, groups); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if nu, err = s.store.GetUserByID(nu.ID); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}
	writeJSON(w, http.StatusCreated, map[string]any{"user": nu})
}

// validateUsername 返回非空字符串时作为错误提示返回 400。
func validateUsername(name string) string {
	if name == "" {
		return "用户名不能为空"
	}
	runes := []rune(name)
	if len(runes) > 32 {
		return "用户名最多 32 个字符"
	}
	for _, c := range runes {
		if unicode.IsSpace(c) || unicode.IsControl(c) {
			return "用户名不能包含空格或控制字符"
		}
	}
	return ""
}

// handleUpdateMe 所有登录用户可修改自己的用户名和密码（改密码需原密码）。
func (s *Server) handleUpdateMe(w http.ResponseWriter, r *http.Request, u *storage.User) {
	var body struct {
		Username    string `json:"username"`
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式错误"})
		return
	}
	username := strings.TrimSpace(body.Username)
	if msg := validateUsername(username); msg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return
	}
	updated := map[string]bool{}

	if username != u.Username {
		taken, err := s.store.UsernameTaken(username, u.ID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if taken {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "用户名已被占用"})
			return
		}
		if err := s.store.UpdateUserUsername(u.ID, username); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		updated["username"] = true
	}

	if body.NewPassword != "" {
		if len(body.NewPassword) < 6 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "新密码至少 6 位"})
			return
		}
		if body.OldPassword == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "修改密码请输入原密码"})
			return
		}
		if _, err := s.store.VerifyUserID(u.ID, body.OldPassword); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "原密码不正确"})
			return
		}
		// 保留当前会话，避免改完密码把自己踢下线
		if err := s.store.UpdateUserPassword(u.ID, body.NewPassword); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		updated["password"] = true
	}

	if len(updated) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "没有需要保存的修改"})
		return
	}
	fresh, err := s.store.GetUserByID(u.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": fresh, "updated": updated})
}

// handleUpdateUser 管理员修改他人：角色 / 重置密码 / 分组查看授权。
func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request, u *storage.User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid id"})
		return
	}
	target, err := s.store.GetUserByID(id)
	if err != nil {
		http.Error(w, "用户不存在", http.StatusNotFound)
		return
	}
	var body struct {
		Role           *string   `json:"role"`
		Password       *string   `json:"password"`
		AllowAllGroups *bool     `json:"allow_all_groups"`
		AllowedGroups  *[]string `json:"allowed_groups"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式错误"})
		return
	}

	if body.Role != nil {
		role := strings.TrimSpace(*body.Role)
		if role != "admin" && role != "viewer" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "角色只能是 admin 或 viewer"})
			return
		}
		if role != "admin" && id == u.ID {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "不能修改自己的管理员角色，请由另一个管理员操作"})
			return
		}
		if role != target.Role {
			if err := s.store.UpdateUserRole(id, role); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
		}
	}

	if body.Password != nil && *body.Password != "" {
		if len(*body.Password) < 6 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "密码至少 6 位"})
			return
		}
		if err := s.store.UpdateUserPassword(id, *body.Password); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if id != u.ID {
			// 重置他人密码后清除其会话，迫使用新密码重新登录
			_ = s.store.DeleteSessionsByUser(id)
		}
	}

	switch {
	case body.AllowAllGroups != nil:
		groups := []string{}
		if body.AllowedGroups != nil {
			groups = *body.AllowedGroups
		}
		if err := s.store.SetUserGroupGrants(id, *body.AllowAllGroups, groups); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	case body.AllowedGroups != nil && !target.AllowAllGroups:
		// 已是“按分组”模式时，允许只更新勾选的分组列表
		if err := s.store.SetUserGroupGrants(id, false, *body.AllowedGroups); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}

	fresh, err := s.store.GetUserByID(id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": fresh})
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request, u *storage.User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid id"})
		return
	}
	if id == u.ID {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "不能删除当前登录账号"})
		return
	}
	if err := s.store.DeleteUser(id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// --- 安装脚本与二进制分发 ---

func (s *Server) handleInstallScript(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	_, _ = w.Write([]byte(renderInstallScript(s.externalBaseURL(r))))
}

func (s *Server) handleDownloadBinary(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(r.PathValue("file"))
	if name == "" || name == "." || strings.Contains(name, "..") {
		http.NotFound(w, r)
		return
	}
	full := filepath.Join(s.binDir, name)
	if _, err := os.Stat(full); err != nil {
		// 备用查找路径：如果尚未运行 make build-agents，尝试在 ./bin 或 ./data/bin 查找通用 Agent 二进制
		fallbacks := []string{
			filepath.Join("./bin", "falconpulse-agent"),
			filepath.Join("./data/bin", name),
		}
		found := false
		for _, fb := range fallbacks {
			if _, e := os.Stat(fb); e == nil {
				full = fb
				found = true
				break
			}
		}
		if !found {
			http.Error(w, fmt.Sprintf("Agent binary %q not found. Please run 'make build-agents' on the server.", name), http.StatusNotFound)
			return
		}
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeFile(w, r, full)
}

// GET /api/agent/releases —— 服务器上发布的 Agent 版本与各架构 sha256，界面据此判断“可升级”
func (s *Server) handleAgentReleases(w http.ResponseWriter, r *http.Request, u *storage.User) {
	writeJSON(w, http.StatusOK, map[string]any{"release": s.currentRelease()})
}

// currentRelease 扫描目录得到可下发的 Agent 清单（回退顺序与下载路由一致）
func (s *Server) currentRelease() *release.Manifest {
	return release.Load(s.binDir, "./bin")
}

// --- 工具函数 ---

func extractPublicIP(r *http.Request) string {
	for _, h := range []string{"CF-Connecting-IP", "X-Real-IP", "X-Forwarded-For"} {
		if v := strings.TrimSpace(r.Header.Get(h)); v != "" {
			first := strings.TrimSpace(strings.Split(v, ",")[0])
			if ip := net.ParseIP(first); ip != nil && !ip.IsPrivate() && !ip.IsLoopback() {
				return ip.String()
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil && !ip.IsPrivate() && !ip.IsLoopback() {
		return ip.String()
	}
	return ""
}

func requestBaseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// externalBaseURL 在 scheme://host 后拼上统一 URL 前缀，用于生成 install.sh 与下载链接。
func (s *Server) externalBaseURL(r *http.Request) string {
	return requestBaseURL(r) + s.basePath
}

func basePathLabel(basePath string) string {
	if basePath == "" {
		return "/ (root)"
	}
	return basePath + "/"
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func envOrDefault(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

// startSelfMonitor 复用 collector 直接在服务端进程内采集本机指标，无需额外运行 Agent
func (s *Server) startSelfMonitor(ctx context.Context, name string) {
	if name == "" {
		if hn, err := os.Hostname(); err == nil && hn != "" {
			name = hn
		} else {
			name = "server-local"
		}
	}
	node, err := s.store.EnsureLocalNode(name, "服务端")
	if err != nil {
		log.Printf("self-monitor init failed: %v", err)
		return
	}
	cfg, _ := s.store.GetSettings()
	col := collector.New(cfg.PublicIPProbe, cfg.PublicIPSource)
	_ = col.Collect(ctx) // 预热网络速率计数器

	hi := buildinfo.Stamp(col.HostInfo(ctx))
	s.hub.UpdateHost(node.ID, hi, "")
	log.Printf("self-monitor started for node %q (id=%d)", node.Name, node.ID)

	// 本机自监控节点同样支持开启三网探测
	runner := netprobe.NewRunner(func(results []protocol.PingResult) {
		s.hub.RecordPingResults(node.ID, results)
	})
	runner.UpdateConfig(buildProbeConfig(node.ProbeEnabled, cfg))
	s.selfMu.Lock()
	s.selfNodeID = node.ID
	s.selfProbe = runner
	s.selfMu.Unlock()
	go runner.Run(ctx)

	metricTicker := time.NewTicker(2 * time.Second)
	hostTicker := time.NewTicker(10 * time.Minute)
	defer metricTicker.Stop()
	defer hostTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-hostTicker.C:
			s.hub.UpdateHost(node.ID, buildinfo.Stamp(col.HostInfo(ctx)), "")
		case <-metricTicker.C:
			s.hub.UpdateMetrics(node.ID, node.Name, col.Collect(ctx))
		}
	}
}
