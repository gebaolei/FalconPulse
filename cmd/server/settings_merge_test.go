package main

import (
	"reflect"
	"testing"

	"falconpulse/internal/protocol"
)

func mergedBase() protocol.SystemSettings {
	return protocol.SystemSettings{
		OfflineGraceSec:    60,
		RawRetainDays:      7,
		AggRetainDays:      90,
		FeishuWebhook:      "https://open.feishu.cn/open-apis/bot/v2/hook/real",
		WecomAppCorpID:     "wxrealcorpid0000",
		WecomAppCorpSecret: "real-secret",
		WecomAppAgentID:    "1000012",
		WecomAppToUser:     "@all",
	}
}

// 旧版前端只认识老字段，保存时不能把企业微信应用消息的配置冲掉
func TestMergeSettingsRequestKeepsAbsentFields(t *testing.T) {
	cur := mergedBase()
	// 这是旧页面会发出的完整 body（没有任何 wecom_app_* 字段）
	raw := []byte(`{"offline_grace_sec":90,"raw_retain_days":14,"agg_retain_days":30,
		"webhook_url":"","feishu_webhook":"https://open.feishu.cn/open-apis/bot/v2/hook/real",
		"feishu_secret":"","wecom_webhook":"","tg_bot_token":"","tg_chat_id":"","public_ip_probe":false}`)

	got, err := mergeSettingsRequest(raw, cur)
	if err != nil {
		t.Fatalf("merge 失败: %v", err)
	}
	if got.OfflineGraceSec != 90 || got.RawRetainDays != 14 || got.AggRetainDays != 30 {
		t.Fatalf("请求里的字段应被覆盖: %+v", got)
	}
	if got.WecomAppCorpID != cur.WecomAppCorpID || got.WecomAppCorpSecret != cur.WecomAppCorpSecret ||
		got.WecomAppAgentID != cur.WecomAppAgentID || got.WecomAppToUser != cur.WecomAppToUser {
		t.Fatalf("请求里没有的企业微信字段应保持原值: %+v", got)
	}
}

func TestMergeSettingsRequestDetails(t *testing.T) {
	cur := mergedBase()

	// 显式传空串 = 用户要清空
	got, err := mergeSettingsRequest([]byte(`{"wecom_app_corp_secret":"","wecom_app_to_user":"zhangsan|lisi"}`), cur)
	if err != nil {
		t.Fatalf("merge 失败: %v", err)
	}
	if got.WecomAppCorpSecret != "" {
		t.Fatalf("显式空串应清空: %q", got.WecomAppCorpSecret)
	}
	if got.WecomAppToUser != "zhangsan|lisi" {
		t.Fatalf("显式值应写入: %q", got.WecomAppToUser)
	}
	if got.WecomAppCorpID != cur.WecomAppCorpID || got.FeishuWebhook != cur.FeishuWebhook {
		t.Fatalf("未提及的字段不应变化: %+v", got)
	}

	// 未知字段忽略，已知字段生效
	got, err = mergeSettingsRequest([]byte(`{"nonsense":{"a":1},"offline_grace_sec":30}`), cur)
	if err != nil || got.OfflineGraceSec != 30 {
		t.Fatalf("未知字段应被忽略: %+v err=%v", got, err)
	}

	// 空对象 = 什么都不改
	if got, err = mergeSettingsRequest([]byte(`{}`), cur); err != nil || !reflect.DeepEqual(got, cur) {
		t.Fatalf("空对象应保持原样: %+v err=%v", got, err)
	}

	// 非对象 / 空 body 报错
	for _, raw := range []string{`"abc"`, `[1,2]`, ``} {
		if _, err := mergeSettingsRequest([]byte(raw), cur); err == nil {
			t.Fatalf("%q 应判为格式错误", raw)
		}
	}
}
