// 手动升级 Agent：服务端不做任何自动升级，只有管理员在界面上点了“升级”才会下发指令。
// 结果确认靠“节点重连后 hello 里的版本号变成目标版本”，超时只记一条待确认事件，绝不自动重试。
package main

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"falconpulse/internal/hub"
	"falconpulse/internal/protocol"
	"falconpulse/internal/release"
	"falconpulse/internal/storage"
)

const (
	// upgradeConfirmWindow 升级确认窗口。跨境弱网实测只有 2~8KB/s，6~7MB 可能要几十分钟，
	// 加上 systemd 拉起与重连，给 30 分钟（与 Agent 侧下载超时对齐）；超时不代表失败，只是没能确认，交给运维看事件流水处理。
	upgradeConfirmWindow = 30 * time.Minute
	// upgradePollInterval 轮询节点上报版本的间隔
	upgradePollInterval = 2 * time.Second
	// upgradeAllStagger 批量升级时每个节点之间的间隔，避免同时下载打爆出口带宽
	upgradeAllStagger = 5 * time.Second
)

// upgradeState 一次进行中的手动升级
type upgradeState struct {
	nodeID   int64
	nodeName string
	version  string
	started  time.Time
}

// upgradeTracker 记录正在进行的升级，兼当离线判定的抑制开关
type upgradeTracker struct {
	mu      sync.Mutex
	pending map[int64]*upgradeState
}

func newUpgradeTracker() *upgradeTracker {
	return &upgradeTracker{pending: map[int64]*upgradeState{}}
}

// InProgress 升级必然重启 Agent 进程，这段时间不该刷离线告警（由 hub 调用）
func (t *upgradeTracker) InProgress(nodeID int64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	_, ok := t.pending[nodeID]
	return ok
}

// begin 登记一次升级；同一节点重复点击会被拒绝，避免指令互相踩
func (t *upgradeTracker) begin(nodeID int64, name, version string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if cur, ok := t.pending[nodeID]; ok {
		return fmt.Errorf("该节点已有一次升级在进行中（目标 v%s，已等待 %s），请等它结束再操作",
			cur.version, time.Since(cur.started).Round(time.Second))
	}
	t.pending[nodeID] = &upgradeState{nodeID: nodeID, nodeName: name, version: version, started: time.Now()}
	return nil
}

// finish 结束一次升级并解除离线抑制
func (t *upgradeTracker) finish(nodeID int64) {
	t.mu.Lock()
	delete(t.pending, nodeID)
	t.mu.Unlock()
}

// Pending 返回当前在途的升级（给界面显示“升级中”，也用于批量升级跳过忙节点）
func (t *upgradeTracker) Pending() map[int64]string {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make(map[int64]string, len(t.pending))
	for id, st := range t.pending {
		out[id] = st.version
	}
	return out
}

// upgradePlanResult 单个节点的升级判定结果（字段直接给界面用）
type upgradePlanResult struct {
	NodeID     int64            `json:"node_id"`
	NodeName   string           `json:"node_name"`
	Target     string           `json:"target_version"`
	TargetTime string           `json:"target_build_time,omitempty"`
	From       string           `json:"from_version"`
	FromTime   string           `json:"from_build_time,omitempty"`
	Arch       string           `json:"arch"`
	File       release.FileMeta `json:"file,omitempty"`
}

// upgradePlan 判断某个节点要不要升级、能不能升级，并给出可下载的文件信息。
// 返回的 error 是面向用户的中文提示，HTTP 层直接原样返回。
func (s *Server) upgradePlan(nodeID int64, name string) (upgradePlanResult, error) {
	var p upgradePlanResult
	p.NodeID, p.NodeName = nodeID, name

	rel := s.currentRelease()
	if rel.Empty() {
		return p, fmt.Errorf("服务器上没有可下发的 Agent 二进制，请先在构建机上执行 make build-agents")
	}
	p.Target = strings.TrimSpace(rel.Version)
	p.TargetTime = strings.TrimSpace(rel.BuildTime)

	info := s.hub.AgentBuild(nodeID)
	p.From = strings.TrimSpace(info.Version)
	p.FromTime = strings.TrimSpace(info.Build)
	if !info.Online {
		return p, fmt.Errorf("该节点的 Agent 当前未连接，无法远程下发；可复制一键安装命令手动升级")
	}
	p.Arch = strings.TrimSpace(info.Arch)
	if p.Arch == "" {
		return p, fmt.Errorf("该节点的 Agent 未上报版本信息（旧版本），请先用一键安装命令重装一次，重装后才能远程升级")
	}
	if ok, why := upgradeEligible(p.From, p.FromTime, p.Target, p.TargetTime); !ok {
		return p, errors.New(why)
	}
	f, ok := rel.For(p.Arch)
	if !ok {
		return p, fmt.Errorf("服务器上没有 %s 的 Agent 二进制，现有：%v", p.Arch, rel.Arches())
	}
	p.File = f
	return p, nil
}

// upgradeEligible 决定要不要升级：版本落后要升；版本号相同但服务器上的二进制是更新编译的也升
// （平时改代码没 bump 版本号时，只有构建时间能分辨新旧）。第二个返回值是不升时的中文说明。
func upgradeEligible(current, currentBuild, target, targetBuild string) (bool, string) {
	if placeholderVersion(target) {
		return false, "服务器上的 Agent 没注入版本号（直接 go build 的产物），请用一键安装命令"
	}
	if placeholderVersion(current) {
		return true, "" // 上报了架构却没版本（或跑的是 dev 编译），允许刷一次正式版
	}
	if current != target {
		if compareVersions(current, target) >= 0 {
			return false, fmt.Sprintf("该节点上的 v%s 比服务器发布的 v%s 更新，不做降级", current, target)
		}
		return true, ""
	}
	// 版本号相同，比构建时间
	cmp, ok := compareBuildTimes(currentBuild, targetBuild)
	if !ok {
		return false, fmt.Sprintf("该节点已是 v%s", target)
	}
	switch {
	case cmp < 0:
		return true, ""
	case cmp == 0:
		return false, fmt.Sprintf("该节点已是 v%s（构建于 %s）", target, targetBuild)
	default:
		return false, fmt.Sprintf("该节点上的构建（%s）比服务器发布的（%s）更新，不做重复刷写", currentBuild, targetBuild)
	}
}

// placeholderVersion 版本号是不是没注入时的占位值（直接 go build 的产物会是 dev / unknown）
func placeholderVersion(v string) bool {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if v == "" || v == "unknown" || v == "dev" {
		return true
	}
	c := v[0]
	return c < '0' || c > '9'
}

// parseBuildTime 解析注入的 RFC3339 构建时间；缺失或 "unknown" 时不可用
func parseBuildTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" || strings.EqualFold(s, "unknown") {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// compareBuildTimes 比较两个构建时间；任一不可用时 ok=false（宁可什么都不做，也不乱刷）
func compareBuildTimes(a, b string) (int, bool) {
	ta, oka := parseBuildTime(a)
	tb, okb := parseBuildTime(b)
	if !oka || !okb {
		return 0, false
	}
	switch {
	case ta.Before(tb):
		return -1, true
	case ta.After(tb):
		return 1, true
	default:
		return 0, true
	}
}

// upgradeConfirmed 判断升级是否到位：版本必须等于目标；能比构建时间时要求一致，
// 对不上但确实换了构建（同版本重刷、清单与二进制时间戳不同步）也算到位。
func upgradeConfirmed(info hub.AgentBuildInfo, p upgradePlanResult) bool {
	if !info.Online || strings.TrimSpace(info.Version) != p.Target {
		return false
	}
	if cmp, ok := compareBuildTimes(info.Build, p.TargetTime); ok && cmp == 0 {
		return true
	}
	b := strings.TrimSpace(info.Build)
	return b != "" && b != p.FromTime
}

// compareVersions 简易语义化版本比较，非数字段按字符串兜底
func compareVersions(a, b string) int {
	pa, pb := splitVersion(a), splitVersion(b)
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var sa, sb string
		if i < len(pa) {
			sa = pa[i]
		}
		if i < len(pb) {
			sb = pb[i]
		}
		if sa == sb {
			continue
		}
		na, nb := atoiOr(sa, -1), atoiOr(sb, -1)
		if na >= 0 && nb >= 0 {
			if na < nb {
				return -1
			}
			return 1
		}
		if sa < sb {
			return -1
		}
		return 1
	}
	return 0
}

func splitVersion(v string) []string {
	v = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(v), "v"))
	if v == "" {
		return nil
	}
	return strings.FieldsFunc(v, func(r rune) bool { return r == '.' || r == '-' || r == '+' })
}

func atoiOr(s string, def int) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

// POST /api/nodes/{id}/upgrade —— 管理员手动升级单个节点的 Agent
func (s *Server) handleUpgradeAgent(w http.ResponseWriter, r *http.Request, u *storage.User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid id"})
		return
	}
	node, err := s.store.GetNodeByID(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "节点不存在"})
		return
	}

	plan, err := s.upgradePlan(id, node.Name)
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}

	// 先登记再下发：Agent 可能几秒内就重启重连，别让确认逻辑漏掉这次变化
	if err := s.upgrades.begin(id, node.Name, plan.Target); err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	if err := s.sendUpgrade(id, plan.File, plan.Target, plan.Arch); err != nil {
		s.upgrades.finish(id)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}

	go s.waitUpgrade(id, node.Name, plan)
	log.Printf("manual upgrade dispatched: node=%d(%s) %s/%s -> v%s/%s (%s)", id, node.Name,
		orUnknown(plan.From), orUnknownTime(plan.FromTime), plan.Target, orUnknownTime(plan.TargetTime), plan.Arch)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"node_id":           id,
		"node_name":         node.Name,
		"from_version":      plan.From,
		"from_build_time":   plan.FromTime,
		"target_version":    plan.Target,
		"target_build_time": plan.TargetTime,
		"arch":              plan.Arch,
		"size":              plan.File.Size,
		"note":              "指令已下发，节点会自行下载校验并重启（跨境弱网可能要几分钟到几十分钟），结果会写入告警中心",
	})
}

// sendUpgrade 通过节点的 WS 连接下发升级指令
func (s *Server) sendUpgrade(nodeID int64, file release.FileMeta, target, arch string) error {
	repo := ""
	if st, err := s.store.GetSettings(); err == nil {
		repo = st.AgentGitHubRepo
	}
	return s.hub.SendToAgent(nodeID, protocol.Envelope{
		Type: protocol.MsgUpgrade,
		Upgrade: &protocol.UpgradeCmd{
			Version: target,
			Arch:    arch,
			Path:    file.Path, // 不带统一前缀，Agent 用自己的回连基址解析
			SHA256:  file.SHA256,
			Size:    file.Size,
			// 境外机器拉国内服务器只有几 KB/s，同一个 Release 资产走 GitHub CDN 是 MB/s。
			// sha256 仍按服务端清单校验，对不上 Agent 会自己换回服务端。
			GitHubURL: githubAssetURL(repo, target, path.Base(file.Path)),
		},
	})
}

// githubAssetURL 拼 GitHub Release 的下载地址；仓库 / 版本 / 文件名缺任何一项就不给兜底
func githubAssetURL(repo, version, file string) string {
	repo, version, file = strings.TrimSpace(repo), strings.TrimSpace(version), strings.TrimSpace(file)
	if repo == "" || version == "" || file == "" || !strings.Contains(repo, "/") {
		return ""
	}
	return "https://github.com/" + repo + "/releases/download/v" + version + "/" + file
}

// waitUpgrade 等节点带着新构建回来。下载期间旧进程照常上报，所以只看“重连后上报的版本与构建时间”
// 是否等于目标；不做第二次下发，也不自动回滚。
func (s *Server) waitUpgrade(nodeID int64, nodeName string, p upgradePlanResult) {
	defer s.upgrades.finish(nodeID)

	ticker := time.NewTicker(upgradePollInterval)
	defer ticker.Stop()
	deadline := time.NewTimer(upgradeConfirmWindow)
	defer deadline.Stop()

	for {
		select {
		case <-deadline.C:
			msg := fmt.Sprintf(
				"已下发 v%s（构建于 %s）的升级指令（原版本 %s，构建于 %s），%s 内未确认成功。可能是下载失败、sha256 不符或进程未重启；"+
					"节点上可执行 falconpulse-agent -print-version 核对，必要时用 -rollback 回滚或一键安装命令重装",
				p.Target, orUnknownTime(p.TargetTime), orUnknown(p.From), orUnknownTime(p.FromTime), upgradeConfirmWindow)
			s.alerts.AddEvent(nodeID, nodeName, "agent", "warning", msg, true)
			log.Printf("manual upgrade unconfirmed: node=%d(%s) target=v%s/%s", nodeID, nodeName, p.Target, orUnknownTime(p.TargetTime))
			return
		case <-ticker.C:
			if upgradeConfirmed(s.hub.AgentBuild(nodeID), p) {
				s.alerts.AddEvent(nodeID, nodeName, "agent", "info",
					fmt.Sprintf("Agent 已更新到 v%s（构建于 %s），原版本 %s（构建于 %s）",
						p.Target, orUnknownTime(p.TargetTime), orUnknown(p.From), orUnknownTime(p.FromTime)), false)
				log.Printf("manual upgrade done: node=%d(%s) -> v%s/%s", nodeID, nodeName, p.Target, orUnknownTime(p.TargetTime))
				return
			}
		}
	}
}

// POST /api/agent/upgrade-all —— 管理员一键升级所有落后的节点（仍是人工触发）。
// 检查与登记在请求内完成，下发逐个错开几秒，避免所有节点同时拉二进制打爆出口带宽。
func (s *Server) handleUpgradeAll(w http.ResponseWriter, r *http.Request, u *storage.User) {
	rel := s.currentRelease()
	if rel.Empty() {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "服务器上没有可下发的 Agent 二进制，请先执行 make build-agents"})
		return
	}

	snaps, err := s.hub.Snapshots(true)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	pending := s.upgrades.Pending()

	type skipped struct {
		NodeID int64  `json:"node_id"`
		Reason string `json:"reason"`
	}
	var queue []upgradePlanResult
	var skips []skipped

	for _, n := range snaps {
		if n.Token == storage.LocalNodeToken {
			continue // 内置自监控不是独立 Agent，无需升级
		}
		if v, busy := pending[n.ID]; busy {
			skips = append(skips, skipped{n.ID, fmt.Sprintf("已有升级在途（目标 v%s）", v)})
			continue
		}
		pl, err := s.upgradePlan(n.ID, n.Name)
		if err != nil {
			skips = append(skips, skipped{n.ID, err.Error()})
			continue
		}
		// 先登记再下发：一来防重复点，二来让离线判定从下发前就开始抑制
		if err := s.upgrades.begin(n.ID, n.Name, pl.Target); err != nil {
			skips = append(skips, skipped{n.ID, err.Error()})
			continue
		}
		queue = append(queue, pl)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"target_version": rel.Version,
		"dispatched":     queue,
		"skipped":        skips,
		"note":           fmt.Sprintf("指令逐个下发（间隔 %s），每个节点自行下载校验并重启，结果写入告警中心", upgradeAllStagger),
	})

	go func() {
		for i, p := range queue {
			if i > 0 {
				time.Sleep(upgradeAllStagger)
			}
			if err := s.sendUpgrade(p.NodeID, p.File, p.Target, p.Arch); err != nil {
				s.upgrades.finish(p.NodeID)
				s.alerts.AddEvent(p.NodeID, p.NodeName, "agent", "warning",
					fmt.Sprintf("批量升级下发失败：%v", err), true)
				log.Printf("batch upgrade dispatch failed: node=%d: %v", p.NodeID, err)
				continue
			}
			go s.waitUpgrade(p.NodeID, p.NodeName, p)
			log.Printf("manual upgrade dispatched (batch): node=%d(%s) %s/%s -> v%s/%s (%s)",
				p.NodeID, p.NodeName, orUnknown(p.From), orUnknownTime(p.FromTime), p.Target, orUnknownTime(p.TargetTime), p.Arch)
		}
	}()
}

func orUnknown(v string) string {
	if strings.TrimSpace(v) == "" {
		return "未知（旧版）"
	}
	return "v" + strings.TrimPrefix(v, "v")
}

func orUnknownTime(v string) string {
	t := strings.TrimSpace(v)
	if t == "" || strings.EqualFold(t, "unknown") {
		return "未知"
	}
	return t
}
