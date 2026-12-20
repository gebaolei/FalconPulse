package main

import (
	"testing"
	"time"
)

// 跨境链路抖一下就断是常态：重连必须快，否则恢复时间会被退避拖过离线宽限期，
// 告警中心里就多出一堆「离线 60 秒 + 5 秒后恢复」的成对噪音。
func TestReconnectPlan(t *testing.T) {
	// 首次断开：不等，立刻重试；退避从最小值起步
	if wait, next := reconnectPlan(0, time.Millisecond); wait != 0 || next != minReconnectBackoff {
		t.Fatalf("首次断开应立即重连: wait=%v next=%v", wait, next)
	}

	// 连续快速失败：指数退避，500ms → 1s → 2s → 4s → 8s → 10s 封顶
	seq := []time.Duration{1 * time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second,
		10 * time.Second, 10 * time.Second}
	backoff := minReconnectBackoff
	for i, want := range seq {
		wait, next := reconnectPlan(backoff, 2*time.Second)
		if wait != want || next != want {
			t.Fatalf("第 %d 次快速失败: wait=%v next=%v, want %v", i+1, wait, next, want)
		}
		backoff = next
	}
	// 封顶后加上最多 1/3 抖动也不会超过 14s，远小于 60s 的离线宽限期
	if capped := maxReconnectBackoff + maxReconnectBackoff/3; capped > 14*time.Second {
		t.Fatalf("最坏重连等待 %v 太长", capped)
	}

	// 会话撑过 stableSession：退避归零，下次断开仍然先立刻重试（旧实现这里会一直停在 30s）
	if wait, next := reconnectPlan(maxReconnectBackoff, stableSession+time.Second); wait != 0 || next != minReconnectBackoff {
		t.Fatalf("稳定会话后应立即重连: wait=%v next=%v", wait, next)
	}
}
