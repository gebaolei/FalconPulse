package hub

import (
	"path/filepath"
	"testing"
	"time"

	"falconpulse/internal/alert"
	"falconpulse/internal/protocol"
	"falconpulse/internal/storage"
)

// last_seen 必须随心跳更新，不能只在「连接建立」时写一次：
// 否则节点连续在线几小时后库里那个值严重过期，服务端一重启就会把健康节点
// 判成「已连续 559 秒未收到心跳」，并补发一对离线 / 恢复通知。
func TestFlushRawMetricsPersistsHeartbeat(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "hub-test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	node, err := st.CreateNode("probe", "默认")
	if err != nil {
		t.Fatalf("create node: %v", err)
	}
	h := New(st, alert.NewEngine(st))

	h.SetConnected(node.ID, true, "10.0.0.5")
	h.UpdateMetrics(node.ID, "probe", &protocol.Metrics{CPUPct: 12.5, MemPct: 40, Load1: 0.2})

	// 模拟「连接是一小时前建立的」：库里只剩一小时前的时间戳
	stale := time.Now().Unix() - 3600
	if err := st.UpdateNodeLastSeen(node.ID, stale); err != nil {
		t.Fatalf("simulate stale connect timestamp: %v", err)
	}
	h.mu.Lock()
	if st2, ok := h.states[node.ID]; ok {
		st2.dbSeen = 0 // 让这一拍一定要落库
	}
	h.mu.Unlock()

	h.flushRawMetrics()

	got, err := st.GetNodeByID(node.ID)
	if err != nil {
		t.Fatalf("get node: %v", err)
	}
	if got.LastSeen <= stale+60 {
		t.Fatalf("心跳没有落库：last_seen 仍是 %d（应为 %d 附近）", got.LastSeen, time.Now().Unix())
	}

	// 同一拍内重复 flush 不该反复写库（dbSeen 已推进）
	h.flushRawMetrics()
	again, err := st.GetNodeByID(node.ID)
	if err != nil {
		t.Fatalf("get node again: %v", err)
	}
	if again.LastSeen != got.LastSeen {
		t.Fatalf("30s 窗口内不该重复落库: %d -> %d", got.LastSeen, again.LastSeen)
	}
}
