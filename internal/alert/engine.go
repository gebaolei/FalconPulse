package alert

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"falconpulse/internal/notify"
	"falconpulse/internal/protocol"
	"falconpulse/internal/storage"
)

type ruleState struct {
	hits   int
	firing bool
}

// Engine 负责离线宽限期判定、资源阈值防抖告警与通知推送
type Engine struct {
	store *storage.Store

	mu             sync.Mutex
	offlineFired   map[int64]bool
	ruleStates     map[string]*ruleState // key: "nodeID:ruleID"
	notifyFailures map[string]int64      // key: "channel:code" -> 上次写入告警的时间，避免同一错误刷屏
}

func NewEngine(store *storage.Store) *Engine {
	return &Engine{
		store:          store,
		offlineFired:   make(map[int64]bool),
		ruleStates:     make(map[string]*ruleState),
		notifyFailures: make(map[string]int64),
	}
}

// SeedOfflineStates 服务启动时把「本来就离线」的节点标成已告警。
// offlineFired 只存在内存里，进程一重启就归零，于是面板上已经红了一天的节点会被补发
// 一对 offline / recover 通知（实测一次重启补了 8 条，其中一台写着「已连续 559 秒未收到心跳」）。
// 标完之后只有真正的「上线后又断开」才会再告警，面板状态不受影响。
func (e *Engine) SeedOfflineStates(nodeIDs []int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, id := range nodeIDs {
		e.offlineFired[id] = true
	}
}

// CheckOffline 由 Hub 周期性调用，判断节点是否超过离线宽限期
func (e *Engine) CheckOffline(nodeID int64, nodeName string, status protocol.NodeStatus, offlineSec int64, graceSec int) {
	e.mu.Lock()
	fired := e.offlineFired[nodeID]
	if status == protocol.StatusOffline && !fired {
		e.offlineFired[nodeID] = true
		e.mu.Unlock()
		msg := fmt.Sprintf("节点 %s 已连续 %d 秒未收到心跳（超过宽限期 %ds）", nodeName, offlineSec, graceSec)
		e.emit(nodeID, nodeName, "offline", "error", msg)
		return
	}
	if status == protocol.StatusOnline && fired {
		e.offlineFired[nodeID] = false
		e.mu.Unlock()
		msg := fmt.Sprintf("节点 %s 已恢复上线", nodeName)
		e.emit(nodeID, nodeName, "recover", "info", msg)
		return
	}
	e.mu.Unlock()
}

// EvaluateMetrics 按规则评估节点实时指标（带连续 N 次防抖）
func (e *Engine) EvaluateMetrics(nodeID int64, nodeName string, m *protocol.Metrics) {
	if m == nil {
		return
	}
	rules, err := e.store.ListAlertRules()
	if err != nil {
		return
	}
	maxDisk := MaxDiskPct(m.Disks)

	e.mu.Lock()
	var toEmit []storage.AlertEvent
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		var val float64
		switch r.Metric {
		case "cpu":
			val = m.CPUPct
		case "mem":
			val = m.MemPct
		case "disk":
			val = maxDisk
		default:
			continue
		}

		key := fmt.Sprintf("%d:%d", nodeID, r.ID)
		st := e.ruleStates[key]
		if st == nil {
			st = &ruleState{}
			e.ruleStates[key] = st
		}

		if val >= r.Threshold {
			st.hits++
			if !st.firing && st.hits >= r.Consecutive {
				st.firing = true
				toEmit = append(toEmit, storage.AlertEvent{
					NodeID:   nodeID,
					NodeName: nodeName,
					Kind:     r.Metric,
					Severity: "warning",
					Message:  fmt.Sprintf("节点 %s 触发「%s」：当前 %.1f%%（阈值 %.1f%%，连续 %d 次）", nodeName, r.Name, val, r.Threshold, r.Consecutive),
				})
			}
		} else {
			if st.firing {
				st.firing = false
				toEmit = append(toEmit, storage.AlertEvent{
					NodeID:   nodeID,
					NodeName: nodeName,
					Kind:     "recover",
					Severity: "info",
					Message:  fmt.Sprintf("节点 %s「%s」已恢复：当前 %.1f%%（低于阈值 %.1f%%）", nodeName, r.Name, val, r.Threshold),
				})
			}
			st.hits = 0
		}
	}
	e.mu.Unlock()

	for _, ev := range toEmit {
		e.emit(ev.NodeID, ev.NodeName, ev.Kind, ev.Severity, ev.Message)
	}
}

func (e *Engine) emit(nodeID int64, nodeName, kind, severity, message string) {
	e.add(nodeID, nodeName, kind, severity, message, true)
}

// AddEvent 记录一条非阈值来源的事件（例如手动升级结果）。
// push=false 时只落库不推 IM：像“升级成功”这种运维自己动的作，没必要发到群里。
func (e *Engine) AddEvent(nodeID int64, nodeName, kind, severity, message string, push bool) {
	e.add(nodeID, nodeName, kind, severity, message, push)
}

func (e *Engine) add(nodeID int64, nodeName, kind, severity, message string, push bool) {
	ev := storage.AlertEvent{
		NodeID:    nodeID,
		NodeName:  nodeName,
		Kind:      kind,
		Severity:  severity,
		Message:   message,
		CreatedAt: time.Now().Unix(),
	}
	_ = e.store.AddAlertEvent(ev)
	if push {
		go e.notify(ev)
	}
}

// notify 把告警推送到所有已配置渠道；失败会写入告警流水，方便在告警中心看到「配了但发不出去」
func (e *Engine) notify(ev storage.AlertEvent) {
	cfg, err := e.store.GetSettings()
	if err != nil {
		return
	}
	sender := notify.New(notify.FromSettings(cfg))
	if len(sender.Configured()) == 0 {
		return
	}

	title := fmt.Sprintf("[falconPulse][%s] %s", ev.Kind, ev.NodeName)
	msg := notify.Message{
		Title:     title,
		Body:      ev.Message,
		Text:      fmt.Sprintf("%s\n%s\n时间: %s", title, ev.Message, time.Unix(ev.CreatedAt, 0).Format("2006-01-02 15:04:05")),
		NodeName:  ev.NodeName,
		NodeID:    ev.NodeID, // 有 id 才能在富文本消息里拼出详情页链接
		Kind:      ev.Kind,
		Severity:  ev.Severity,
		CreatedAt: ev.CreatedAt,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	for _, r := range sender.SendAll(ctx, msg) {
		if r.OK {
			continue
		}
		log.Printf("notify[%s] failed: %s", r.Channel, r.Detail)
		e.recordNotifyFailure(r)
	}
}

// recordNotifyFailure 把推送失败记为一条 warning 事件；同一渠道同一错误码 10 分钟内只记一次
func (e *Engine) recordNotifyFailure(r notify.Result) {
	key := r.Channel + ":" + r.Code
	now := time.Now().Unix()

	e.mu.Lock()
	if last, ok := e.notifyFailures[key]; ok && now-last < 600 {
		e.mu.Unlock()
		return
	}
	e.notifyFailures[key] = now
	e.mu.Unlock()

	_ = e.store.AddAlertEvent(storage.AlertEvent{
		NodeID:    0,
		NodeName:  "通知渠道",
		Kind:      "notify",
		Severity:  "warning",
		Message:   fmt.Sprintf("%s 推送失败：%s", notify.ChannelName(r.Channel), r.Detail),
		CreatedAt: now,
	})
}

func MaxDiskPct(disks []protocol.DiskMount) float64 {
	var max float64
	for _, d := range disks {
		if d.Pct > max {
			max = d.Pct
		}
	}
	return max
}
