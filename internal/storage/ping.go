package storage

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"math"
	"strings"
	"time"

	"falconpulse/internal/protocol"
)

// DefaultProbeTargets 初始化数据库时预置的三网 TCPing 示例目标。
// 用户可在「系统设置 → 采集与网络」中随时修改地址、切换协议或增删目标。
func DefaultProbeTargets() []protocol.ProbeTarget {
	return []protocol.ProbeTarget{
		{ID: "ct", Name: "电信", Type: "tcp", Target: "sh-ct-v4.ip.zstaticcdn.com:80", Enabled: true},
		{ID: "cu", Name: "联通", Type: "tcp", Target: "sh-cu-v4.ip.zstaticcdn.com:80", Enabled: true},
		{ID: "cm", Name: "移动", Type: "tcp", Target: "sh-cm-v4.ip.zstaticcdn.com:80", Enabled: true},
	}
}

func defaultProbeTargetsJSON() string {
	b, _ := json.Marshal(DefaultProbeTargets())
	return string(b)
}

func normalizeProbeTargets(raw []protocol.ProbeTarget) []protocol.ProbeTarget {
	out := make([]protocol.ProbeTarget, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, t := range raw {
		t.Name = strings.TrimSpace(t.Name)
		t.Target = strings.TrimSpace(t.Target)
		if t.Target == "" {
			continue
		}
		if t.Name == "" {
			t.Name = t.Target
		}
		t.Type = strings.ToLower(strings.TrimSpace(t.Type))
		if t.Type != "icmp" {
			t.Type = "tcp"
		}
		id := strings.TrimSpace(t.ID)
		if id == "" || seen[id] {
			buf := make([]byte, 4)
			_, _ = rand.Read(buf)
			id = "t_" + hex.EncodeToString(buf)
		}
		t.ID = id
		seen[id] = true
		out = append(out, t)
	}
	return out
}

func encodeProbeTargets(targets []protocol.ProbeTarget) string {
	clean := normalizeProbeTargets(targets)
	b, err := json.Marshal(clean)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func decodeProbeTargets(raw string) []protocol.ProbeTarget {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return []protocol.ProbeTarget{}
	}
	var out []protocol.ProbeTarget
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return DefaultProbeTargets()
	}
	return normalizeProbeTargets(out)
}

func nullableFloat(p *float64) any {
	if p == nil || math.IsNaN(*p) || math.IsInf(*p, 0) {
		return nil
	}
	return *p
}

func ptrFromNullFloat(nf sql.NullFloat64) *float64 {
	if !nf.Valid || math.IsNaN(nf.Float64) || math.IsInf(nf.Float64, 0) {
		return nil
	}
	v := math.Round(nf.Float64*100) / 100
	return &v
}

// SetNodeProbeEnabled 更新单个节点是否开启三网探测。
func (s *Store) SetNodeProbeEnabled(id int64, enabled bool) error {
	_, err := s.db.Exec(`UPDATE nodes SET probe_enabled = ? WHERE id = ?`, boolToInt(enabled), id)
	return err
}

// InsertPingResults 批量写入一轮探测结果；全部丢包时 RTT 字段写 NULL，绝不写 -1。
func (s *Store) InsertPingResults(nodeID int64, results []protocol.PingResult) error {
	if len(results) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.Prepare(`
		INSERT OR REPLACE INTO ping_raw
			(node_id, target_id, ts, sent, recv, rtt_avg_ms, rtt_min_ms, rtt_max_ms, err)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	now := time.Now().Unix()
	for _, r := range results {
		tid := strings.TrimSpace(r.TargetID)
		if tid == "" || r.Sent <= 0 {
			continue
		}
		ts := r.Timestamp
		if ts <= 0 {
			ts = now
		}
		recv := r.Recv
		if recv < 0 {
			recv = 0
		}
		if recv > r.Sent {
			recv = r.Sent
		}
		avg, minV, maxV := r.RTTAvgMs, r.RTTMinMs, r.RTTMaxMs
		if recv == 0 {
			avg, minV, maxV = nil, nil, nil
		}
		errMsg := strings.TrimSpace(r.Err)
		if len(errMsg) > 200 {
			errMsg = errMsg[:200]
		}
		if _, err := stmt.Exec(
			nodeID, tid, ts, r.Sent, recv,
			nullableFloat(avg), nullableFloat(minV), nullableFloat(maxV), errMsg,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// AggregatePing5m 将上一个 5 分钟窗口内的 ping_raw 聚合写入 ping_5m。
// 延迟只对成功包（rtt_avg_ms IS NOT NULL 且 recv > 0）按 recv 加权平均，绝不被丢包污染。
func (s *Store) AggregatePing5m() error {
	bucketEnd := (time.Now().Unix() / 300) * 300
	bucketStart := bucketEnd - 300
	return s.AggregatePing5mRange(bucketStart, bucketEnd)
}

// AggregatePing5mRange 聚合指定时间窗口 [start, end) 内的 ping_raw 到 ping_5m（ts 取 start）。
func (s *Store) AggregatePing5mRange(bucketStart, bucketEnd int64) error {
	rows, err := s.db.Query(`
		SELECT node_id, target_id,
			SUM(sent) AS sent_sum,
			SUM(recv) AS recv_sum,
			SUM(CASE WHEN rtt_avg_ms IS NOT NULL AND recv > 0 THEN rtt_avg_ms * recv ELSE 0 END) AS rtt_weighted,
			SUM(CASE WHEN rtt_avg_ms IS NOT NULL AND recv > 0 THEN recv ELSE 0 END) AS rtt_weight,
			MIN(rtt_min_ms) AS rtt_min,
			MAX(rtt_max_ms) AS rtt_max
		FROM ping_raw
		WHERE ts >= ? AND ts < ?
		GROUP BY node_id, target_id`, bucketStart, bucketEnd)
	if err != nil {
		return err
	}
	defer rows.Close()

	type aggRow struct {
		nodeID      int64
		targetID    string
		sent        int
		recv        int
		rttWeighted float64
		rttWeight   int
		rttMin      sql.NullFloat64
		rttMax      sql.NullFloat64
	}
	var list []aggRow
	for rows.Next() {
		var r aggRow
		if err := rows.Scan(&r.nodeID, &r.targetID, &r.sent, &r.recv, &r.rttWeighted, &r.rttWeight, &r.rttMin, &r.rttMax); err != nil {
			return err
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(list) == 0 {
		return nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.Prepare(`
		INSERT OR REPLACE INTO ping_5m
			(node_id, target_id, ts, sent, recv, rtt_avg_ms, rtt_min_ms, rtt_max_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, r := range list {
		var avg any
		if r.rttWeight > 0 {
			v := math.Round((r.rttWeighted/float64(r.rttWeight))*100) / 100
			avg = v
		}
		var minV, maxV any
		if r.rttMin.Valid {
			minV = math.Round(r.rttMin.Float64*100) / 100
		}
		if r.rttMax.Valid {
			maxV = math.Round(r.rttMax.Float64*100) / 100
		}
		if _, err := stmt.Exec(r.nodeID, r.targetID, bucketStart, r.sent, r.recv, avg, minV, maxV); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// QueryPingHistory 按时间范围自动选择 ping_raw (<=7d) 或 ping_5m (>7d)。
func (s *Store) QueryPingHistory(nodeID int64, sinceSec int64) ([]protocol.PingHistoryPoint, string, error) {
	now := time.Now().Unix()
	from := now - sinceSec
	table := "ping_raw"
	source := "raw"
	if sinceSec > 7*24*3600 {
		table = "ping_5m"
		source = "5m"
	}
	query := `SELECT ts, target_id, sent, recv, rtt_avg_ms, rtt_min_ms, rtt_max_ms FROM ` + table + ` WHERE node_id = ? AND ts >= ? ORDER BY ts ASC`
	rows, err := s.db.Query(query, nodeID, from)
	if err != nil {
		return nil, source, err
	}
	defer rows.Close()

	out := []protocol.PingHistoryPoint{}
	for rows.Next() {
		var p protocol.PingHistoryPoint
		var avg, minV, maxV sql.NullFloat64
		if err := rows.Scan(&p.Timestamp, &p.TargetID, &p.Sent, &p.Recv, &avg, &minV, &maxV); err != nil {
			return nil, source, err
		}
		if p.Sent > 0 {
			p.LossPct = math.Round((float64(p.Sent-p.Recv)/float64(p.Sent))*1000) / 10
		}
		p.RTTAvgMs = ptrFromNullFloat(avg)
		p.RTTMinMs = ptrFromNullFloat(minV)
		p.RTTMaxMs = ptrFromNullFloat(maxV)
		out = append(out, p)
	}
	return out, source, nil
}

// QueryNodeProbeSummaries 计算指定节点列表中各个启用目标的：
// 最新延迟、24h 丢包率、以及最近 sparkPoints 个延迟采样点（用于看板迷你折线图）。
func (s *Store) QueryNodeProbeSummaries(targets []protocol.ProbeTarget, sparkPoints int) (map[int64][]protocol.ProbeTargetSummary, error) {
	if sparkPoints <= 0 {
		sparkPoints = 60
	}
	activeTargets := make([]protocol.ProbeTarget, 0, len(targets))
	for _, t := range targets {
		if t.Enabled && t.ID != "" {
			activeTargets = append(activeTargets, t)
		}
	}
	out := make(map[int64][]protocol.ProbeTargetSummary)
	if len(activeTargets) == 0 {
		return out, nil
	}

	cutoff24h := time.Now().Unix() - 24*3600

	// 1. 一次查询拿到近 24h 的所有 (node_id, target_id) 丢包率
	type lossKey struct {
		nodeID   int64
		targetID string
	}
	lossMap := make(map[lossKey]float64)
	lossRows, err := s.db.Query(`
		SELECT node_id, target_id, SUM(sent), SUM(recv)
		FROM ping_raw
		WHERE ts >= ?
		GROUP BY node_id, target_id`, cutoff24h)
	if err != nil {
		return nil, err
	}
	for lossRows.Next() {
		var nid int64
		var tid string
		var sent, recv int
		if err := lossRows.Scan(&nid, &tid, &sent, &recv); err != nil {
			_ = lossRows.Close()
			return nil, err
		}
		if sent > 0 {
			lossMap[lossKey{nid, tid}] = math.Round((float64(sent-recv)/float64(sent))*1000) / 10
		}
	}
	_ = lossRows.Close()

	// 2. 查出开启探测的节点集合
	nodeRows, err := s.db.Query(`SELECT id FROM nodes WHERE probe_enabled = 1`)
	if err != nil {
		return nil, err
	}
	var nodeIDs []int64
	for nodeRows.Next() {
		var id int64
		if err := nodeRows.Scan(&id); err != nil {
			_ = nodeRows.Close()
			return nil, err
		}
		nodeIDs = append(nodeIDs, id)
	}
	_ = nodeRows.Close()
	if len(nodeIDs) == 0 {
		return out, nil
	}

	// 3. 按节点+目标拉取最近 sparkPoints 条采样（团队规模 ~10 台 × 3 目标，总查询极轻）
	for _, nid := range nodeIDs {
		summaries := make([]protocol.ProbeTargetSummary, 0, len(activeTargets))
		for _, t := range activeTargets {
			sum := protocol.ProbeTargetSummary{
				TargetID: t.ID,
				Name:     t.Name,
				Type:     t.Type,
			}
			if lp, ok := lossMap[lossKey{nid, t.ID}]; ok {
				v := lp
				sum.Loss24hPct = &v
			}

			rows, err := s.db.Query(`
				SELECT ts, rtt_avg_ms, err
				FROM ping_raw
				WHERE node_id = ? AND target_id = ?
				ORDER BY ts DESC
				LIMIT ?`, nid, t.ID, sparkPoints)
			if err != nil {
				return nil, err
			}
			var rev []*float64
			first := true
			for rows.Next() {
				var ts int64
				var rtt sql.NullFloat64
				var errMsg string
				if err := rows.Scan(&ts, &rtt, &errMsg); err != nil {
					_ = rows.Close()
					return nil, err
				}
				val := ptrFromNullFloat(rtt)
				if first {
					first = false
					sum.LastTS = ts
					sum.LastRTTMs = val
					sum.LastErr = errMsg
				}
				rev = append(rev, val)
			}
			_ = rows.Close()

			if len(rev) > 0 {
				spark := make([]*float64, len(rev))
				for i := range rev {
					spark[i] = rev[len(rev)-1-i]
				}
				sum.Sparkline = spark
			}
			summaries = append(summaries, sum)
		}
		out[nid] = summaries
	}
	return out, nil
}
