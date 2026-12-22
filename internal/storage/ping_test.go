package storage

import (
	"path/filepath"
	"testing"
	"time"

	"falconpulse/internal/protocol"
)

func TestPingStorageAggregateAndSummary(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "fp.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()

	node, err := st.CreateNode("hk-1", "境外")
	if err != nil {
		t.Fatalf("create node: %v", err)
	}
	if node.ProbeEnabled {
		t.Fatalf("new node should default probe_enabled=false")
	}
	if err := st.SetNodeProbeEnabled(node.ID, true); err != nil {
		t.Fatalf("enable probe: %v", err)
	}

	now := time.Now().Unix()
	bucketStart := (now/300)*300 - 300
	rtt1 := 40.0
	rtt2 := 60.0
	fakeBad := -1.0

	if err := st.InsertPingResults(node.ID, []protocol.PingResult{
		{
			TargetID:  "ct",
			Timestamp: bucketStart + 30,
			Sent:      4,
			Recv:      4,
			RTTAvgMs:  &rtt1,
			RTTMinMs:  &rtt1,
			RTTMaxMs:  &rtt1,
		},
		{
			TargetID:  "ct",
			Timestamp: bucketStart + 90,
			Sent:      4,
			Recv:      2,
			RTTAvgMs:  &rtt2,
			RTTMinMs:  &rtt2,
			RTTMaxMs:  &rtt2,
		},
		// 全丢包：即便调用方误传 -1，入库也必须转为 NULL
		{
			TargetID:  "ct",
			Timestamp: bucketStart + 150,
			Sent:      4,
			Recv:      0,
			RTTAvgMs:  &fakeBad,
			RTTMinMs:  &fakeBad,
			RTTMaxMs:  &fakeBad,
			Err:       "timeout",
		},
	}); err != nil {
		t.Fatalf("insert ping: %v", err)
	}

	// 验证原始历史里全丢包点 RTT 为 nil，而非 -1
	rawPts, src, err := st.QueryPingHistory(node.ID, 3600)
	if err != nil || src != "raw" {
		t.Fatalf("query raw: %v src=%s", err, src)
	}
	if len(rawPts) != 3 {
		t.Fatalf("expected 3 raw points, got %d", len(rawPts))
	}
	if rawPts[2].RTTAvgMs != nil || rawPts[2].LossPct != 100 {
		t.Fatalf("expected nil RTT and 100%% loss on full loss point, got %+v", rawPts[2])
	}

	// 验证 5m 加权平均延迟：(40*4 + 60*2) / (4+2) = 280/6 ≈ 46.67，绝不被全丢包拉低
	if err := st.AggregatePing5mRange(bucketStart, bucketStart+300); err != nil {
		t.Fatalf("agg 5m: %v", err)
	}
	aggPts, src, err := st.QueryPingHistory(node.ID, 30*24*3600)
	if err != nil || src != "5m" {
		t.Fatalf("query 5m: %v src=%s", err, src)
	}
	if len(aggPts) != 1 {
		t.Fatalf("expected 1 agg point, got %d", len(aggPts))
	}
	if aggPts[0].Sent != 12 || aggPts[0].Recv != 6 || aggPts[0].LossPct != 50 {
		t.Fatalf("unexpected agg counts: %+v", aggPts[0])
	}
	if aggPts[0].RTTAvgMs == nil || *aggPts[0].RTTAvgMs != 46.67 {
		t.Fatalf("expected weighted avg 46.67, got %v", aggPts[0].RTTAvgMs)
	}

	// 验证看板摘要：近 24h 丢包率 50%，Sparkline 长度 3 且末点为 nil
	cfg, err := st.GetSettings()
	if err != nil {
		t.Fatalf("get settings: %v", err)
	}
	sums, err := st.QueryNodeProbeSummaries(cfg.ProbeTargets, 60)
	if err != nil {
		t.Fatalf("summaries: %v", err)
	}
	nodeSums := sums[node.ID]
	if len(nodeSums) != 3 {
		t.Fatalf("expected 3 target summaries, got %d", len(nodeSums))
	}
	ct := nodeSums[0]
	if ct.TargetID != "ct" || ct.Loss24hPct == nil || *ct.Loss24hPct != 50 {
		t.Fatalf("unexpected ct summary: %+v", ct)
	}
	if len(ct.Sparkline) != 3 || ct.Sparkline[2] != nil || ct.Sparkline[0] == nil || *ct.Sparkline[0] != 40 {
		t.Fatalf("unexpected sparkline: %+v", ct.Sparkline)
	}
}

func TestSettingsProbeTargetsRoundTrip(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "fp.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()

	cfg, err := st.GetSettings()
	if err != nil {
		t.Fatalf("get defaults: %v", err)
	}
	if len(cfg.ProbeTargets) != 3 {
		t.Fatalf("expected 3 default probe targets, got %d", len(cfg.ProbeTargets))
	}

	cfg.ProbeIntervalSec = 30
	cfg.ProbeCount = 5
	cfg.ProbeTimeoutMs = 1500
	cfg.ProbeTargets = []protocol.ProbeTarget{
		{ID: "", Name: "北京电信", Type: "TCP", Target: "bj-ct-v4.ip.zstaticcdn.com:80", Enabled: true},
		{ID: "dup", Name: "自定义ICMP", Type: "icmp", Target: "1.1.1.1", Enabled: true},
		{ID: "dup", Name: "重复ID自动重建", Type: "tcp", Target: "2.2.2.2:443", Enabled: false},
	}
	if err := st.SaveSettings(cfg); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := st.GetSettings()
	if err != nil {
		t.Fatalf("get saved: %v", err)
	}
	if got.ProbeIntervalSec != 30 || got.ProbeCount != 5 || got.ProbeTimeoutMs != 1500 {
		t.Fatalf("unexpected probe params: %+v", got)
	}
	if len(got.ProbeTargets) != 3 || got.ProbeTargets[0].ID == "" || got.ProbeTargets[1].ID == got.ProbeTargets[2].ID {
		t.Fatalf("unexpected normalized targets: %+v", got.ProbeTargets)
	}
}
