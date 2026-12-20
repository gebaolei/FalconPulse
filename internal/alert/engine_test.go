package alert

import (
	"path/filepath"
	"testing"
	"time"

	"falconpulse/internal/protocol"
	"falconpulse/internal/storage"
)

// 服务端重启不应该让「本来就离线」的节点再刷一对离线 / 恢复通知。
// offlineFired 是内存状态，重启会清零，所以启动时要按 last_seen 把它补齐。
func TestSeedOfflineStatesSkipsRestartNoise(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "alert-test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	stale, err := st.CreateNode("stale", "默认")
	if err != nil {
		t.Fatalf("create stale node: %v", err)
	}
	fresh, err := st.CreateNode("fresh", "默认")
	if err != nil {
		t.Fatalf("create fresh node: %v", err)
	}
	now := time.Now().Unix()
	if err := st.UpdateNodeLastSeen(stale.ID, now-3600); err != nil {
		t.Fatalf("seed stale last_seen: %v", err)
	}
	if err := st.UpdateNodeLastSeen(fresh.ID, now); err != nil {
		t.Fatalf("seed fresh last_seen: %v", err)
	}

	e := NewEngine(st)
	e.SeedOfflineStates([]int64{stale.ID})

	// 已标过的节点：重启后第一拍就算判到离线，也不该产生事件
	e.CheckOffline(stale.ID, "stale", protocol.StatusOffline, 3600, 60)
	// 新离开的节点：照旧告警
	e.CheckOffline(fresh.ID, "fresh", protocol.StatusOffline, 120, 60)

	evs, err := st.ListAlertEvents(50)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	if len(evs) != 1 || evs[0].NodeName != "fresh" || evs[0].Kind != "offline" {
		t.Fatalf("重启噪音没修掉，事件 = %+v", evs)
	}

	// 标过的节点回来时仍然要报「已恢复」，值班的人才知道它上线了
	e.CheckOffline(stale.ID, "stale", protocol.StatusOnline, 0, 60)
	evs, err = st.ListAlertEvents(50)
	if err != nil {
		t.Fatalf("list events again: %v", err)
	}
	// ListAlertEvents 按时间正序返回，这里不靠下标，直接找出 recover 那条
	found := false
	for _, ev := range evs {
		if ev.Kind == "recover" {
			found = true
			if ev.NodeName != "stale" {
				t.Fatalf("恢复事件节点不对: %+v", ev)
			}
		}
	}
	if !found || len(evs) != 2 {
		t.Fatalf("恢复事件应照常产生: %+v", evs)
	}
}
