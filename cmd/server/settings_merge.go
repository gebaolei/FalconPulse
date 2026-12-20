package main

import (
	"encoding/json"
	"fmt"

	"falconpulse/internal/protocol"
)

// mergeSettingsRequest 只用请求体里出现的字段覆盖当前设置。
//
// 系统设置是一张 key/value 表，SaveSettings 会把每个 key 都写一遍；如果直接解码整个
// struct，那么调用方（旧版前端页面、只改一项的脚本）没带的字段会被当成空值写回去，
// 表现为「刚配的企业微信刷新后没了」。这里按 JSON 对象做增量合并：
//   - 请求里没出现的 key → 保持数据库里的现值
//   - 请求里显式传空串 → 按用户意图清空
//   - 未知 key → 忽略
func mergeSettingsRequest(raw []byte, cur protocol.SystemSettings) (protocol.SystemSettings, error) {
	patch := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &patch); err != nil {
		return cur, fmt.Errorf("请求格式错误")
	}

	base, err := json.Marshal(cur)
	if err != nil {
		return cur, err
	}
	merged := map[string]json.RawMessage{}
	if err := json.Unmarshal(base, &merged); err != nil {
		return cur, err
	}
	for k, v := range patch {
		merged[k] = v
	}
	out, err := json.Marshal(merged)
	if err != nil {
		return cur, err
	}

	var next protocol.SystemSettings
	if err := json.Unmarshal(out, &next); err != nil {
		return cur, fmt.Errorf("请求格式错误")
	}
	return next, nil
}
