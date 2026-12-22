package storage

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"falconpulse/internal/protocol"

	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"
)

// LocalNodeToken 服务端内置自监控节点的哨兵 Token：它不是独立的 Agent 进程，
// 指标由 Server 直接采集，所以不参与远程升级。
const LocalNodeToken = "fp_local_self"

type User struct {
	ID             int64    `json:"id"`
	Username       string   `json:"username"`
	Role           string   `json:"role"` // admin | viewer
	AllowAllGroups bool     `json:"allow_all_groups"`
	AllowedGroups  []string `json:"allowed_groups"`
	CreatedAt      int64    `json:"created_at"`
}

// NormalizeGroupName 空分组名统一成“默认”，与 nodes 表默认值保持一致。
func NormalizeGroupName(g string) string {
	g = strings.TrimSpace(g)
	if g == "" {
		return "默认"
	}
	return g
}

// CanViewGroup 判断某用户能否查看指定分组的节点（admin 恒可见）。
func (u *User) CanViewGroup(group string) bool {
	if u == nil {
		return false
	}
	if u.Role == "admin" || u.AllowAllGroups {
		return true
	}
	return u.GroupSet()[NormalizeGroupName(group)]
}

// GroupSet 返回已授权分组集合（未授权时为空 map）。
func (u *User) GroupSet() map[string]bool {
	set := map[string]bool{}
	if u == nil {
		return set
	}
	for _, g := range u.AllowedGroups {
		set[NormalizeGroupName(g)] = true
	}
	return set
}

// VisibleGroupsFor 依据用户权限从全部分组名中挑出可见的那部分（供前端展示）。
func (u *User) VisibleGroupsFor(all []string) []string {
	if u == nil {
		return nil
	}
	if u.Role == "admin" || u.AllowAllGroups {
		return all
	}
	set := u.GroupSet()
	out := []string{}
	for _, g := range all {
		if set[NormalizeGroupName(g)] {
			out = append(out, g)
		}
	}
	return out
}

func encodeGroups(groups []string) string {
	cleaned := normalizeGroupList(groups)
	if cleaned == nil {
		cleaned = []string{}
	}
	b, err := json.Marshal(cleaned)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func decodeGroups(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return []string{}
	}
	return normalizeGroupList(out)
}

func normalizeGroupList(groups []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, g := range groups {
		n := NormalizeGroupName(g)
		if seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	return out
}

type NodeRecord struct {
	ID           int64              `json:"id"`
	Name         string             `json:"name"`
	GroupName    string             `json:"group_name"`
	Token        string             `json:"token"`
	PrivateIP    string             `json:"private_ip"`
	PublicIP     string             `json:"public_ip"`
	SortOrder    int                `json:"sort_order"`
	ProbeEnabled bool               `json:"probe_enabled"`
	Host         *protocol.HostInfo `json:"host,omitempty"`
	LastSeen     int64              `json:"last_seen"`
	CreatedAt    int64              `json:"created_at"`
}

type AlertRule struct {
	ID          int64   `json:"id"`
	Name        string  `json:"name"`
	Metric      string  `json:"metric"` // cpu | mem | disk
	Threshold   float64 `json:"threshold"`
	Consecutive int     `json:"consecutive"`
	Enabled     bool    `json:"enabled"`
}

type AlertEvent struct {
	ID        int64  `json:"id"`
	NodeID    int64  `json:"node_id"`
	NodeName  string `json:"node_name"`
	Kind      string `json:"kind"`
	Severity  string `json:"severity"` // error | warning | info
	Message   string `json:"message"`
	CreatedAt int64  `json:"created_at"`
}

type Store struct {
	db *sql.DB
}

func Open(dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite 单写连接避免并发锁争用

	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) migrate() error {
	stmts := []string{
		`PRAGMA journal_mode=WAL;`,
		`PRAGMA busy_timeout=5000;`,
		`PRAGMA foreign_keys=ON;`,
		`CREATE TABLE IF NOT EXISTS users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT UNIQUE NOT NULL,
			password_hash TEXT NOT NULL,
			role TEXT NOT NULL DEFAULT 'viewer',
			created_at INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS sessions (
			token TEXT PRIMARY KEY,
			user_id INTEGER NOT NULL,
			expires_at INTEGER NOT NULL,
			FOREIGN KEY(user_id) REFERENCES users(id) ON DELETE CASCADE
		);`,
		`CREATE TABLE IF NOT EXISTS nodes (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			group_name TEXT NOT NULL DEFAULT '默认',
			token TEXT UNIQUE NOT NULL,
			private_ip TEXT NOT NULL DEFAULT '',
			public_ip TEXT NOT NULL DEFAULT '',
			host_json TEXT NOT NULL DEFAULT '',
			last_seen INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS metrics_raw (
			node_id INTEGER NOT NULL,
			ts INTEGER NOT NULL,
			cpu_pct REAL NOT NULL,
			mem_pct REAL NOT NULL,
			load1 REAL NOT NULL,
			net_up_bps REAL NOT NULL,
			net_dn_bps REAL NOT NULL,
			disk_max_pct REAL NOT NULL,
			disk_mounts_json TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (node_id, ts)
		);`,
		`CREATE TABLE IF NOT EXISTS metrics_5m (
			node_id INTEGER NOT NULL,
			ts INTEGER NOT NULL,
			cpu_pct REAL NOT NULL,
			mem_pct REAL NOT NULL,
			load1 REAL NOT NULL,
			net_up_bps REAL NOT NULL,
			net_dn_bps REAL NOT NULL,
			disk_max_pct REAL NOT NULL,
			disk_mounts_json TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (node_id, ts)
		);`,
		`CREATE TABLE IF NOT EXISTS alert_rules (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			metric TEXT NOT NULL,
			threshold REAL NOT NULL,
			consecutive INTEGER NOT NULL DEFAULT 3,
			enabled INTEGER NOT NULL DEFAULT 1
		);`,
		`CREATE TABLE IF NOT EXISTS alert_events (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			node_id INTEGER NOT NULL,
			node_name TEXT NOT NULL,
			kind TEXT NOT NULL,
			severity TEXT NOT NULL,
			message TEXT NOT NULL,
			created_at INTEGER NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_alert_events_created ON alert_events(created_at DESC);`,
		`CREATE TABLE IF NOT EXISTS settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS ping_raw (
			node_id INTEGER NOT NULL,
			target_id TEXT NOT NULL,
			ts INTEGER NOT NULL,
			sent INTEGER NOT NULL,
			recv INTEGER NOT NULL,
			rtt_avg_ms REAL,
			rtt_min_ms REAL,
			rtt_max_ms REAL,
			err TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (node_id, target_id, ts)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_ping_raw_node_ts ON ping_raw(node_id, ts);`,
		`CREATE TABLE IF NOT EXISTS ping_5m (
			node_id INTEGER NOT NULL,
			target_id TEXT NOT NULL,
			ts INTEGER NOT NULL,
			sent INTEGER NOT NULL,
			recv INTEGER NOT NULL,
			rtt_avg_ms REAL,
			rtt_min_ms REAL,
			rtt_max_ms REAL,
			PRIMARY KEY (node_id, target_id, ts)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_ping_5m_node_ts ON ping_5m(node_id, ts);`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("migrate failed: %w", err)
		}
	}

	// 兼容旧版数据库平滑添加多挂载点字段
	for _, tbl := range []string{"metrics_raw", "metrics_5m"} {
		if err := s.ensureColumn(tbl, "disk_mounts_json", "TEXT NOT NULL DEFAULT ''"); err != nil {
			return fmt.Errorf("migrate column failed: %w", err)
		}
	}

	// 分组查看授权（viewer 按分组粒度授权；默认全部可见，保证升级后行为不变）
	if err := s.ensureColumn("users", "allow_all_groups", "INTEGER NOT NULL DEFAULT 1"); err != nil {
		return fmt.Errorf("migrate column failed: %w", err)
	}
	if err := s.ensureColumn("users", "allowed_groups", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return fmt.Errorf("migrate column failed: %w", err)
	}
	// 节点级三网探测开关（默认关闭，升级后不产生额外探测流量）
	if err := s.ensureColumn("nodes", "probe_enabled", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("migrate column failed: %w", err)
	}
	// 节点自定义排序序号（默认 0，按 sort_order ASC, group_name ASC, name ASC 返回）
	if err := s.ensureColumn("nodes", "sort_order", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("migrate column failed: %w", err)
	}

	// 默认系统配置
	defaults := map[string]string{
		"offline_grace_sec":     "60",
		"raw_retain_days":       "7",
		"agg_retain_days":       "90",
		"webhook_url":           "",
		"feishu_webhook":        "",
		"feishu_secret":         "",
		"wecom_webhook":         "",
		"wecom_app_corp_id":     "",
		"wecom_app_corp_secret": "",
		"wecom_app_agent_id":    "",
		"wecom_app_to_user":     "@all",
		"wecom_app_format":      "text",
		"notify_rich_text":      "true",
		"notify_panel_url":      "",
		"tg_bot_token":          "",
		"tg_chat_id":            "",
		"public_ip_probe":       "true",
		"public_ip_source":      "",
		"agent_github_repo":     defaultAgentGitHubRepo,
		"probe_interval_sec":    "300",
		"probe_count":           "4",
		"probe_timeout_ms":      "2000",
		"probe_targets_json":    defaultProbeTargetsJSON(),
	}
	for k, v := range defaults {
		_, _ = s.db.Exec(`INSERT OR IGNORE INTO settings (key, value) VALUES (?, ?)`, k, v)
	}

	// 默认告警规则（仅在表为空时初始化）
	var ruleCount int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM alert_rules`).Scan(&ruleCount); err == nil && ruleCount == 0 {
		_, _ = s.db.Exec(`INSERT INTO alert_rules (name, metric, threshold, consecutive, enabled) VALUES
			('CPU 持续过高', 'cpu', 85, 3, 1),
			('内存不足', 'mem', 90, 3, 1),
			('磁盘容量预警', 'disk', 85, 1, 1)`)
	}
	return nil
}

func (s *Store) ensureColumn(table, column, colDef string) error {
	rows, err := s.db.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	_, err = s.db.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, column, colDef))
	return err
}

// --- 用户与 Session ---

func (s *Store) EnsureAdminUser(username, password string) error {
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM users`).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	_, err := s.CreateUser(username, password, "admin")
	return err
}

func (s *Store) CreateUser(username, password, role string) (*User, error) {
	if role != "admin" {
		role = "viewer"
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	res, err := s.db.Exec(`INSERT INTO users (username, password_hash, role, created_at) VALUES (?, ?, ?, ?)`, username, string(hash), role, now)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &User{ID: id, Username: username, Role: role, AllowAllGroups: true, AllowedGroups: []string{}, CreatedAt: now}, nil
}

// userCols 与 scanUser 保持统一列序，新增字段时只需改一处。
const userCols = `id, username, role, allow_all_groups, allowed_groups, created_at`

func scanUser(scan func(dest ...any) error) (User, error) {
	var (
		u      User
		all    int
		groups string
	)
	if err := scan(&u.ID, &u.Username, &u.Role, &all, &groups, &u.CreatedAt); err != nil {
		return u, err
	}
	u.AllowAllGroups = all != 0
	u.AllowedGroups = decodeGroups(groups)
	return u, nil
}

func (s *Store) VerifyUser(username, password string) (*User, error) {
	var (
		u      User
		hash   string
		all    int
		groups string
	)
	err := s.db.QueryRow(`SELECT id, username, password_hash, role, allow_all_groups, allowed_groups, created_at FROM users WHERE username = ?`, username).
		Scan(&u.ID, &u.Username, &hash, &u.Role, &all, &groups, &u.CreatedAt)
	if err != nil {
		return nil, errors.New("用户名或密码错误")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)); err != nil {
		return nil, errors.New("用户名或密码错误")
	}
	u.AllowAllGroups = all != 0
	u.AllowedGroups = decodeGroups(groups)
	return &u, nil
}

// VerifyUserID 用于修改密码时校验原密码。
func (s *Store) VerifyUserID(id int64, password string) (*User, error) {
	var (
		u      User
		hash   string
		all    int
		groups string
	)
	err := s.db.QueryRow(`SELECT id, username, password_hash, role, allow_all_groups, allowed_groups, created_at FROM users WHERE id = ?`, id).
		Scan(&u.ID, &u.Username, &hash, &u.Role, &all, &groups, &u.CreatedAt)
	if err != nil {
		return nil, errors.New("用户不存在")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)); err != nil {
		return nil, errors.New("原密码不正确")
	}
	u.AllowAllGroups = all != 0
	u.AllowedGroups = decodeGroups(groups)
	return &u, nil
}

func (s *Store) GetUserByID(id int64) (*User, error) {
	row := s.db.QueryRow(`SELECT `+userCols+` FROM users WHERE id = ?`, id)
	u, err := scanUser(row.Scan)
	if err != nil {
		return nil, errors.New("用户不存在")
	}
	return &u, nil
}

func (s *Store) UsernameTaken(username string, exceptID int64) (bool, error) {
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM users WHERE username = ? AND id <> ?`, username, exceptID).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

// UpdateUserUsername 仅改用户名（调用方需先做唯一性与合法性校验）。
func (s *Store) UpdateUserUsername(id int64, username string) error {
	if _, err := s.db.Exec(`UPDATE users SET username = ? WHERE id = ?`, username, id); err != nil {
		return err
	}
	return nil
}

// UpdateUserPassword 重置密码（bcrypt 重新哈希）。
func (s *Store) UpdateUserPassword(id int64, password string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, string(hash), id); err != nil {
		return err
	}
	return nil
}

func (s *Store) UpdateUserRole(id int64, role string) error {
	if role != "admin" {
		role = "viewer"
	}
	if _, err := s.db.Exec(`UPDATE users SET role = ? WHERE id = ?`, role, id); err != nil {
		return err
	}
	return nil
}

// SetUserGroupGrants 保存“按分组查看”授权：allowAll 为真时清空显式列表。
func (s *Store) SetUserGroupGrants(id int64, allowAll bool, groups []string) error {
	if allowAll {
		groups = nil
	}
	if _, err := s.db.Exec(`UPDATE users SET allow_all_groups = ?, allowed_groups = ? WHERE id = ?`, boolToInt(allowAll), encodeGroups(groups), id); err != nil {
		return err
	}
	return nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (s *Store) ListUsers() ([]User, error) {
	rows, err := s.db.Query(`SELECT ` + userCols + ` FROM users ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []User
	for rows.Next() {
		u, err := scanUser(rows.Scan)
		if err != nil {
			return nil, err
		}
		list = append(list, u)
	}
	return list, nil
}

func (s *Store) DeleteUser(id int64) error {
	_, err := s.db.Exec(`DELETE FROM users WHERE id = ?`, id)
	return err
}

func (s *Store) CreateSession(userID int64, ttl time.Duration) (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	tok := hex.EncodeToString(buf)
	exp := time.Now().Add(ttl).Unix()
	if _, err := s.db.Exec(`INSERT INTO sessions (token, user_id, expires_at) VALUES (?, ?, ?)`, tok, userID, exp); err != nil {
		return "", err
	}
	return tok, nil
}

func (s *Store) GetSessionUser(token string) (*User, error) {
	var (
		u      User
		all    int
		groups string
		exp    int64
	)
	err := s.db.QueryRow(`
		SELECT u.id, u.username, u.role, u.allow_all_groups, u.allowed_groups, u.created_at, s.expires_at
		FROM sessions s JOIN users u ON s.user_id = u.id
		WHERE s.token = ?`, token).Scan(&u.ID, &u.Username, &u.Role, &all, &groups, &u.CreatedAt, &exp)
	if err != nil {
		return nil, err
	}
	if time.Now().Unix() > exp {
		_ = s.DeleteSession(token)
		return nil, errors.New("session expired")
	}
	u.AllowAllGroups = all != 0
	u.AllowedGroups = decodeGroups(groups)
	return &u, nil
}

func (s *Store) DeleteSession(token string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE token = ?`, token)
	return err
}

// DeleteSessionsByUser 用于 admin 重置他人密码后强制其重新登录。
func (s *Store) DeleteSessionsByUser(userID int64) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE user_id = ?`, userID)
	return err
}

// --- 节点管理 ---

func randomToken(prefix string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

func (s *Store) CreateNode(name, group string) (*NodeRecord, error) {
	if group == "" {
		group = "默认"
	}
	tok := randomToken("fp_")
	now := time.Now().Unix()
	var nextOrder int
	_ = s.db.QueryRow(`SELECT COALESCE(MAX(sort_order), 0) + 1 FROM nodes`).Scan(&nextOrder)
	res, err := s.db.Exec(`INSERT INTO nodes (name, group_name, token, sort_order, created_at) VALUES (?, ?, ?, ?, ?)`, name, group, tok, nextOrder, now)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &NodeRecord{
		ID:        id,
		Name:      name,
		GroupName: group,
		Token:     tok,
		SortOrder: nextOrder,
		CreatedAt: now,
	}, nil
}

func (s *Store) ListNodes() ([]NodeRecord, error) {
	rows, err := s.db.Query(`SELECT id, name, group_name, token, private_ip, public_ip, sort_order, probe_enabled, host_json, last_seen, created_at FROM nodes ORDER BY sort_order ASC, group_name ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []NodeRecord
	for rows.Next() {
		var n NodeRecord
		var probeEn int
		var hostJSON string
		if err := rows.Scan(&n.ID, &n.Name, &n.GroupName, &n.Token, &n.PrivateIP, &n.PublicIP, &n.SortOrder, &probeEn, &hostJSON, &n.LastSeen, &n.CreatedAt); err != nil {
			return nil, err
		}
		n.ProbeEnabled = probeEn != 0
		if hostJSON != "" {
			var h protocol.HostInfo
			if json.Unmarshal([]byte(hostJSON), &h) == nil {
				n.Host = &h
			}
		}
		list = append(list, n)
	}
	return list, nil
}

// ReorderNodes 持久化节点自定义显示顺序。
// 传入的 ID 按顺序写入 sort_order = 1..N；未包含的节点按原顺序顺延到末尾。
func (s *Store) ReorderNodes(ids []int64) error {
	existing, err := s.ListNodes()
	if err != nil {
		return err
	}
	exists := make(map[int64]bool, len(existing))
	for _, n := range existing {
		exists[n.ID] = true
	}

	seen := make(map[int64]bool, len(existing))
	ordered := make([]int64, 0, len(existing))
	for _, id := range ids {
		if !exists[id] || seen[id] {
			continue
		}
		seen[id] = true
		ordered = append(ordered, id)
	}
	for _, n := range existing {
		if !seen[n.ID] {
			ordered = append(ordered, n.ID)
		}
	}
	if len(ordered) == 0 {
		return nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.Prepare(`UPDATE nodes SET sort_order = ? WHERE id = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for i, id := range ordered {
		if _, err := stmt.Exec(i+1, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// EnsureLocalNode 确保服务端内置自监控节点存在（已存在则保留用户修改过的名称和分组）
func (s *Store) EnsureLocalNode(name, group string) (*NodeRecord, error) {
	const localToken = LocalNodeToken
	if existing, err := s.GetNodeByToken(localToken); err == nil {
		return existing, nil
	}
	if name == "" {
		name = "server-local"
	}
	if group == "" {
		group = "服务端"
	}
	now := time.Now().Unix()
	res, err := s.db.Exec(`INSERT INTO nodes (name, group_name, token, created_at) VALUES (?, ?, ?, ?)`, name, group, localToken, now)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &NodeRecord{
		ID:        id,
		Name:      name,
		GroupName: group,
		Token:     localToken,
		CreatedAt: now,
	}, nil
}

func (s *Store) GetNodeByToken(token string) (*NodeRecord, error) {
	var n NodeRecord
	var probeEn int
	var hostJSON string
	err := s.db.QueryRow(`SELECT id, name, group_name, token, private_ip, public_ip, sort_order, probe_enabled, host_json, last_seen, created_at FROM nodes WHERE token = ?`, token).
		Scan(&n.ID, &n.Name, &n.GroupName, &n.Token, &n.PrivateIP, &n.PublicIP, &n.SortOrder, &probeEn, &hostJSON, &n.LastSeen, &n.CreatedAt)
	if err != nil {
		return nil, err
	}
	n.ProbeEnabled = probeEn != 0
	if hostJSON != "" {
		var h protocol.HostInfo
		if json.Unmarshal([]byte(hostJSON), &h) == nil {
			n.Host = &h
		}
	}
	return &n, nil
}

// GetNodeByID 按 ID 读取节点（用于分组查看权限的服务端校验）。
func (s *Store) GetNodeByID(id int64) (*NodeRecord, error) {
	var n NodeRecord
	var probeEn int
	var hostJSON string
	err := s.db.QueryRow(`SELECT id, name, group_name, token, private_ip, public_ip, sort_order, probe_enabled, host_json, last_seen, created_at FROM nodes WHERE id = ?`, id).
		Scan(&n.ID, &n.Name, &n.GroupName, &n.Token, &n.PrivateIP, &n.PublicIP, &n.SortOrder, &probeEn, &hostJSON, &n.LastSeen, &n.CreatedAt)
	if err != nil {
		return nil, err
	}
	n.ProbeEnabled = probeEn != 0
	if hostJSON != "" {
		var h protocol.HostInfo
		if json.Unmarshal([]byte(hostJSON), &h) == nil {
			n.Host = &h
		}
	}
	return &n, nil
}

func (s *Store) UpdateNodeHost(id int64, privateIP, publicIP string, host *protocol.HostInfo, lastSeen int64) error {
	var hostJSON string
	if host != nil {
		if b, err := json.Marshal(host); err == nil {
			hostJSON = string(b)
		}
	}
	_, err := s.db.Exec(`UPDATE nodes SET private_ip = ?, public_ip = ?, host_json = ?, last_seen = ? WHERE id = ?`,
		privateIP, publicIP, hostJSON, lastSeen, id)
	return err
}

func (s *Store) UpdateNodeLastSeen(id int64, lastSeen int64) error {
	_, err := s.db.Exec(`UPDATE nodes SET last_seen = ? WHERE id = ?`, lastSeen, id)
	return err
}

func (s *Store) UpdateNodeMeta(id int64, name, group string) error {
	_, err := s.db.Exec(`UPDATE nodes SET name = ?, group_name = ? WHERE id = ?`, name, group, id)
	return err
}

func (s *Store) DeleteNode(id int64) error {
	_, _ = s.db.Exec(`DELETE FROM metrics_raw WHERE node_id = ?`, id)
	_, _ = s.db.Exec(`DELETE FROM metrics_5m WHERE node_id = ?`, id)
	_, _ = s.db.Exec(`DELETE FROM ping_raw WHERE node_id = ?`, id)
	_, _ = s.db.Exec(`DELETE FROM ping_5m WHERE node_id = ?`, id)
	_, err := s.db.Exec(`DELETE FROM nodes WHERE id = ?`, id)
	return err
}

// --- 历史指标（30s 原始表 + 5m 聚合表） ---

func marshalDiskMounts(m map[string]float64) string {
	if len(m) == 0 {
		return ""
	}
	b, err := json.Marshal(m)
	if err != nil {
		return ""
	}
	return string(b)
}

func (s *Store) InsertRawMetric(nodeID int64, p protocol.HistoryPoint) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO metrics_raw (node_id, ts, cpu_pct, mem_pct, load1, net_up_bps, net_dn_bps, disk_max_pct, disk_mounts_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		nodeID, p.Timestamp, p.CPUPct, p.MemPct, p.Load1, p.NetUpBPS, p.NetDnBPS, p.DiskMax, marshalDiskMounts(p.DiskMounts))
	return err
}

func (s *Store) InsertAggMetric(nodeID int64, p protocol.HistoryPoint) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO metrics_5m (node_id, ts, cpu_pct, mem_pct, load1, net_up_bps, net_dn_bps, disk_max_pct, disk_mounts_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		nodeID, p.Timestamp, p.CPUPct, p.MemPct, p.Load1, p.NetUpBPS, p.NetDnBPS, p.DiskMax, marshalDiskMounts(p.DiskMounts))
	return err
}

// QueryHistory 根据时间范围自动选择 metrics_raw (<=7d) 或 metrics_5m (>7d)
func (s *Store) QueryHistory(nodeID int64, sinceSec int64) ([]protocol.HistoryPoint, string, error) {
	now := time.Now().Unix()
	from := now - sinceSec
	table := "metrics_raw"
	source := "30s"
	if sinceSec > 7*24*3600 {
		table = "metrics_5m"
		source = "5m"
	}
	query := fmt.Sprintf(`SELECT ts, cpu_pct, mem_pct, load1, net_up_bps, net_dn_bps, disk_max_pct, disk_mounts_json FROM %s WHERE node_id = ? AND ts >= ? ORDER BY ts ASC`, table)
	rows, err := s.db.Query(query, nodeID, from)
	if err != nil {
		return nil, source, err
	}
	defer rows.Close()
	var pts []protocol.HistoryPoint
	for rows.Next() {
		var p protocol.HistoryPoint
		var mountsJSON string
		if err := rows.Scan(&p.Timestamp, &p.CPUPct, &p.MemPct, &p.Load1, &p.NetUpBPS, &p.NetDnBPS, &p.DiskMax, &mountsJSON); err != nil {
			return nil, source, err
		}
		if mountsJSON != "" {
			var m map[string]float64
			if json.Unmarshal([]byte(mountsJSON), &m) == nil && len(m) > 0 {
				p.DiskMounts = m
			}
		}
		pts = append(pts, p)
	}
	return pts, source, nil
}

// Aggregate5m 将上一个 5 分钟窗口内的 metrics_raw 聚合写入 metrics_5m（含多磁盘各挂载点峰值）
func (s *Store) Aggregate5m() error {
	bucketEnd := (time.Now().Unix() / 300) * 300
	bucketStart := bucketEnd - 300

	rows, err := s.db.Query(`
		SELECT node_id, cpu_pct, mem_pct, load1, net_up_bps, net_dn_bps, disk_max_pct, disk_mounts_json
		FROM metrics_raw
		WHERE ts >= ? AND ts < ?`, bucketStart, bucketEnd)
	if err != nil {
		return err
	}
	defer rows.Close()

	type aggAcc struct {
		count      int
		cpuSum     float64
		memSum     float64
		load1Sum   float64
		upSum      float64
		dnSum      float64
		diskMax    float64
		diskMounts map[string]float64
	}
	byNode := make(map[int64]*aggAcc)
	for rows.Next() {
		var nodeID int64
		var cpu, mem, load1, up, dn, dmax float64
		var mountsJSON string
		if err := rows.Scan(&nodeID, &cpu, &mem, &load1, &up, &dn, &dmax, &mountsJSON); err != nil {
			return err
		}
		acc := byNode[nodeID]
		if acc == nil {
			acc = &aggAcc{diskMounts: make(map[string]float64)}
			byNode[nodeID] = acc
		}
		acc.count++
		acc.cpuSum += cpu
		acc.memSum += mem
		acc.load1Sum += load1
		acc.upSum += up
		acc.dnSum += dn
		if dmax > acc.diskMax {
			acc.diskMax = dmax
		}
		if mountsJSON != "" {
			var m map[string]float64
			if json.Unmarshal([]byte(mountsJSON), &m) == nil {
				for k, v := range m {
					if cur, ok := acc.diskMounts[k]; !ok || v > cur {
						acc.diskMounts[k] = math.Round(v*10) / 10
					}
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(byNode) == 0 {
		return nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.Prepare(`INSERT OR REPLACE INTO metrics_5m (node_id, ts, cpu_pct, mem_pct, load1, net_up_bps, net_dn_bps, disk_max_pct, disk_mounts_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for nodeID, acc := range byNode {
		n := float64(acc.count)
		_, err := stmt.Exec(
			nodeID,
			bucketStart,
			math.Round((acc.cpuSum/n)*10)/10,
			math.Round((acc.memSum/n)*10)/10,
			math.Round((acc.load1Sum/n)*100)/100,
			math.Round((acc.upSum/n)*10)/10,
			math.Round((acc.dnSum/n)*10)/10,
			math.Round(acc.diskMax*10)/10,
			marshalDiskMounts(acc.diskMounts),
		)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CleanupExpired 按配置的保留天数清理过期数据与过期 Session
func (s *Store) CleanupExpired(rawRetainDays, aggRetainDays int) error {
	if rawRetainDays < 1 {
		rawRetainDays = 1
	}
	if aggRetainDays < 1 {
		aggRetainDays = 7
	}
	now := time.Now().Unix()
	rawCutoff := now - int64(rawRetainDays)*86400
	aggCutoff := now - int64(aggRetainDays)*86400
	if _, err := s.db.Exec(`DELETE FROM metrics_raw WHERE ts < ?`, rawCutoff); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM metrics_5m WHERE ts < ?`, aggCutoff); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM ping_raw WHERE ts < ?`, rawCutoff); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM ping_5m WHERE ts < ?`, aggCutoff); err != nil {
		return err
	}
	_, _ = s.db.Exec(`DELETE FROM sessions WHERE expires_at < ?`, now)
	_, _ = s.db.Exec(`DELETE FROM alert_events WHERE created_at < ?`, now-30*86400)
	return nil
}

// --- 告警规则与事件 ---

func (s *Store) ListAlertRules() ([]AlertRule, error) {
	rows, err := s.db.Query(`SELECT id, name, metric, threshold, consecutive, enabled FROM alert_rules ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []AlertRule
	for rows.Next() {
		var r AlertRule
		var en int
		if err := rows.Scan(&r.ID, &r.Name, &r.Metric, &r.Threshold, &r.Consecutive, &en); err != nil {
			return nil, err
		}
		r.Enabled = en == 1
		list = append(list, r)
	}
	return list, nil
}

func (s *Store) SaveAlertRule(r *AlertRule) error {
	en := 0
	if r.Enabled {
		en = 1
	}
	if r.Consecutive < 1 {
		r.Consecutive = 1
	}
	if r.ID == 0 {
		res, err := s.db.Exec(`INSERT INTO alert_rules (name, metric, threshold, consecutive, enabled) VALUES (?, ?, ?, ?, ?)`,
			r.Name, r.Metric, r.Threshold, r.Consecutive, en)
		if err != nil {
			return err
		}
		r.ID, _ = res.LastInsertId()
		return nil
	}
	_, err := s.db.Exec(`UPDATE alert_rules SET name = ?, metric = ?, threshold = ?, consecutive = ?, enabled = ? WHERE id = ?`,
		r.Name, r.Metric, r.Threshold, r.Consecutive, en, r.ID)
	return err
}

func (s *Store) DeleteAlertRule(id int64) error {
	_, err := s.db.Exec(`DELETE FROM alert_rules WHERE id = ?`, id)
	return err
}

func (s *Store) AddAlertEvent(ev AlertEvent) error {
	if ev.CreatedAt == 0 {
		ev.CreatedAt = time.Now().Unix()
	}
	_, err := s.db.Exec(`INSERT INTO alert_events (node_id, node_name, kind, severity, message, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		ev.NodeID, ev.NodeName, ev.Kind, ev.Severity, ev.Message, ev.CreatedAt)
	return err
}

func (s *Store) ListAlertEvents(limit int) ([]AlertEvent, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT id, node_id, node_name, kind, severity, message, created_at FROM alert_events ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []AlertEvent
	for rows.Next() {
		var e AlertEvent
		if err := rows.Scan(&e.ID, &e.NodeID, &e.NodeName, &e.Kind, &e.Severity, &e.Message, &e.CreatedAt); err != nil {
			return nil, err
		}
		list = append(list, e)
	}
	return list, nil
}

// defaultAgentGitHubRepo 是 Agent 升级的 GitHub 兜底仓库；fork 之后在「系统设置」里改成
// 自己的 owner/repo，或者留空，表示只从自己的服务器下载。
const defaultAgentGitHubRepo = "gebaolei/FalconPulse"

// normalizeGitHubRepo 接受 “owner/repo”，也接受直接粘一个仓库主页地址，统一成 owner/repo。
// 不洗的话拼出来的下载地址会变成 https://github.com/https://github.com/... 这种废地址。
func normalizeGitHubRepo(v string) string {
	r := strings.TrimSpace(v)
	if r == "" {
		return ""
	}
	for _, pre := range []string{"https://", "http://"} {
		r = strings.TrimPrefix(r, pre)
	}
	r = strings.TrimPrefix(r, "github.com/")
	r = strings.TrimPrefix(r, "www.github.com/")
	// 粘来的地址常带首尾斜杠，洗掉再说；剩下的必须形如 owner/repo
	r = strings.Trim(r, "/")
	if !strings.Contains(r, "/") {
		return ""
	}
	return r
}

// --- 系统设置 ---

func (s *Store) GetSettings() (protocol.SystemSettings, error) {
	out := protocol.SystemSettings{
		OfflineGraceSec:  60,
		RawRetainDays:    7,
		AggRetainDays:    90,
		PublicIPProbe:    true,
		WecomAppToUser:   "@all",
		ProbeIntervalSec: 300,
		ProbeCount:       4,
		ProbeTimeoutMs:   2000,
		ProbeTargets:     DefaultProbeTargets(),
	}
	rows, err := s.db.Query(`SELECT key, value FROM settings`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			continue
		}
		switch k {
		case "offline_grace_sec":
			if n, err := strconv.Atoi(v); err == nil && n >= 10 {
				out.OfflineGraceSec = n
			}
		case "raw_retain_days":
			if n, err := strconv.Atoi(v); err == nil && n >= 1 {
				out.RawRetainDays = n
			}
		case "agg_retain_days":
			if n, err := strconv.Atoi(v); err == nil && n >= 1 {
				out.AggRetainDays = n
			}
		case "webhook_url":
			out.WebhookURL = v
		case "feishu_webhook":
			out.FeishuWebhook = v
		case "feishu_secret":
			out.FeishuSecret = v
		case "wecom_webhook":
			out.WecomWebhook = v
		case "wecom_app_corp_id":
			out.WecomAppCorpID = v
		case "wecom_app_corp_secret":
			out.WecomAppCorpSecret = v
		case "wecom_app_agent_id":
			out.WecomAppAgentID = v
		case "wecom_app_to_user":
			if strings.TrimSpace(v) != "" {
				out.WecomAppToUser = strings.TrimSpace(v)
			}
		case "tg_bot_token":
			out.TGBotToken = v
		case "tg_chat_id":
			out.TGChatID = v
		case "wecom_app_format":
			out.WecomAppFormat = strings.ToLower(strings.TrimSpace(v))
		case "notify_rich_text":
			out.NotifyRichText = v == "true" || v == "1"
		case "notify_panel_url":
			// 多余的尾部斜杠会拼出 //nodes/1，入库前归一化
			out.NotifyPanelURL = strings.TrimRight(strings.TrimSpace(v), "/")
		case "public_ip_probe":
			out.PublicIPProbe = v != "false"
		case "public_ip_source":
			out.PublicIPSource = strings.TrimSpace(v)
		case "agent_github_repo":
			out.AgentGitHubRepo = normalizeGitHubRepo(v)
		case "probe_interval_sec":
			if n, err := strconv.Atoi(v); err == nil && n >= 15 {
				out.ProbeIntervalSec = n
			}
		case "probe_count":
			if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 10 {
				out.ProbeCount = n
			}
		case "probe_timeout_ms":
			if n, err := strconv.Atoi(v); err == nil && n >= 200 && n <= 10000 {
				out.ProbeTimeoutMs = n
			}
		case "probe_targets_json":
			out.ProbeTargets = decodeProbeTargets(v)
		}
	}
	return out, nil
}

func (s *Store) SaveSettings(cfg protocol.SystemSettings) error {
	if cfg.OfflineGraceSec < 10 {
		cfg.OfflineGraceSec = 10
	}
	if cfg.RawRetainDays < 1 {
		cfg.RawRetainDays = 1
	}
	if cfg.AggRetainDays < 1 {
		cfg.AggRetainDays = 7
	}
	if cfg.ProbeIntervalSec < 15 {
		cfg.ProbeIntervalSec = 300
	} else if cfg.ProbeIntervalSec > 3600 {
		cfg.ProbeIntervalSec = 3600
	}
	if cfg.ProbeCount < 1 {
		cfg.ProbeCount = 4
	} else if cfg.ProbeCount > 10 {
		cfg.ProbeCount = 10
	}
	if cfg.ProbeTimeoutMs < 200 {
		cfg.ProbeTimeoutMs = 2000
	} else if cfg.ProbeTimeoutMs > 10000 {
		cfg.ProbeTimeoutMs = 10000
	}
	cfg.ProbeTargets = normalizeProbeTargets(cfg.ProbeTargets)
	// webhook / 密钥经常是粘贴进来的，带尾部空格会让签名和请求体默默出错
	cfg.WebhookURL = strings.TrimSpace(cfg.WebhookURL)
	cfg.FeishuWebhook = strings.TrimSpace(cfg.FeishuWebhook)
	cfg.FeishuSecret = strings.TrimSpace(cfg.FeishuSecret)
	cfg.WecomWebhook = strings.TrimSpace(cfg.WecomWebhook)
	cfg.WecomAppCorpID = strings.TrimSpace(cfg.WecomAppCorpID)
	cfg.WecomAppCorpSecret = strings.TrimSpace(cfg.WecomAppCorpSecret)
	cfg.WecomAppAgentID = strings.TrimSpace(cfg.WecomAppAgentID)
	cfg.WecomAppToUser = strings.TrimSpace(cfg.WecomAppToUser)
	cfg.WecomAppFormat = strings.ToLower(strings.TrimSpace(cfg.WecomAppFormat))
	if cfg.WecomAppToUser == "" {
		cfg.WecomAppToUser = "@all"
	}
	cfg.TGBotToken = strings.TrimSpace(cfg.TGBotToken)
	cfg.TGChatID = strings.TrimSpace(cfg.TGChatID)
	cfg.NotifyPanelURL = strings.TrimRight(strings.TrimSpace(cfg.NotifyPanelURL), "/")
	pairs := map[string]string{
		"offline_grace_sec":     strconv.Itoa(cfg.OfflineGraceSec),
		"raw_retain_days":       strconv.Itoa(cfg.RawRetainDays),
		"agg_retain_days":       strconv.Itoa(cfg.AggRetainDays),
		"webhook_url":           cfg.WebhookURL,
		"feishu_webhook":        cfg.FeishuWebhook,
		"feishu_secret":         cfg.FeishuSecret,
		"wecom_webhook":         cfg.WecomWebhook,
		"wecom_app_corp_id":     cfg.WecomAppCorpID,
		"wecom_app_corp_secret": cfg.WecomAppCorpSecret,
		"wecom_app_agent_id":    cfg.WecomAppAgentID,
		"wecom_app_to_user":     cfg.WecomAppToUser,
		"wecom_app_format":      cfg.WecomAppFormat,
		"tg_bot_token":          cfg.TGBotToken,
		"tg_chat_id":            cfg.TGChatID,
		"public_ip_probe":       strconv.FormatBool(cfg.PublicIPProbe),
		"public_ip_source":      strings.TrimSpace(cfg.PublicIPSource),
		"agent_github_repo":     normalizeGitHubRepo(cfg.AgentGitHubRepo),
		"notify_rich_text":      strconv.FormatBool(cfg.NotifyRichText),
		"notify_panel_url":      cfg.NotifyPanelURL,
		"probe_interval_sec":    strconv.Itoa(cfg.ProbeIntervalSec),
		"probe_count":           strconv.Itoa(cfg.ProbeCount),
		"probe_timeout_ms":      strconv.Itoa(cfg.ProbeTimeoutMs),
		"probe_targets_json":    encodeProbeTargets(cfg.ProbeTargets),
	}
	for k, v := range pairs {
		if _, err := s.db.Exec(`INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, k, v); err != nil {
			return err
		}
	}
	return nil
}
