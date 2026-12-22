package storage

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"falconpulse/internal/protocol"
)

func TestDiskMountsHistoryAndAggregate(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	node, err := st.CreateNode("test-node", "测试")
	if err != nil {
		t.Fatalf("create node: %v", err)
	}

	nowBucketEnd := (time.Now().Unix() / 300) * 300
	ts1 := nowBucketEnd - 240
	ts2 := nowBucketEnd - 180

	err = st.InsertRawMetric(node.ID, protocol.HistoryPoint{
		Timestamp:  ts1,
		CPUPct:     10,
		MemPct:     20,
		Load1:      0.5,
		NetUpBPS:   100,
		NetDnBPS:   200,
		DiskMax:    60,
		DiskMounts: map[string]float64{"/": 30, "/data": 60},
	})
	if err != nil {
		t.Fatalf("insert raw 1: %v", err)
	}

	err = st.InsertRawMetric(node.ID, protocol.HistoryPoint{
		Timestamp:  ts2,
		CPUPct:     20,
		MemPct:     40,
		Load1:      1.5,
		NetUpBPS:   300,
		NetDnBPS:   400,
		DiskMax:    65,
		DiskMounts: map[string]float64{"/": 32, "/data": 65},
	})
	if err != nil {
		t.Fatalf("insert raw 2: %v", err)
	}

	pts, src, err := st.QueryHistory(node.ID, 3600)
	if err != nil {
		t.Fatalf("query raw: %v", err)
	}
	if src != "30s" || len(pts) != 2 {
		t.Fatalf("unexpected raw result: src=%s len=%d", src, len(pts))
	}
	if pts[1].DiskMounts["/"] != 32 || pts[1].DiskMounts["/data"] != 65 {
		t.Fatalf("unexpected raw disk mounts: %+v", pts[1].DiskMounts)
	}

	if err := st.Aggregate5m(); err != nil {
		t.Fatalf("aggregate 5m: %v", err)
	}

	aggPts, aggSrc, err := st.QueryHistory(node.ID, 30*24*3600)
	if err != nil {
		t.Fatalf("query agg: %v", err)
	}
	if aggSrc != "5m" || len(aggPts) != 1 {
		t.Fatalf("unexpected agg result: src=%s len=%d", aggSrc, len(aggPts))
	}
	if aggPts[0].CPUPct != 15 || aggPts[0].DiskMax != 65 {
		t.Fatalf("unexpected agg metrics: %+v", aggPts[0])
	}
	if aggPts[0].DiskMounts["/"] != 32 || aggPts[0].DiskMounts["/data"] != 65 {
		t.Fatalf("unexpected agg disk mounts: %+v", aggPts[0].DiskMounts)
	}
}

func TestUserGroupGrantsAndProfile(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "users-test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	viewer, err := st.CreateUser("viewer1", "view123", "viewer")
	if err != nil {
		t.Fatalf("create viewer: %v", err)
	}
	// 升级兼容：新建用户默认全部分组可见
	if !viewer.AllowAllGroups {
		t.Fatalf("new user should allow all groups by default")
	}
	if !viewer.CanViewGroup("任意分组") {
		t.Fatalf("allow-all user should view any group")
	}

	sess, err := st.CreateSession(viewer.ID, time.Hour)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	if _, err := st.VerifyUser("viewer1", "wrong-pass"); err == nil {
		t.Fatalf("wrong password should fail")
	}
	if _, err := st.VerifyUser("viewer1", "view123"); err != nil {
		t.Fatalf("verify login: %v", err)
	}

	// 分组授权：去重 + trim + 空分组归一为“默认”
	if err := st.SetUserGroupGrants(viewer.ID, false, []string{"海外", " 海外 ", "国内"}); err != nil {
		t.Fatalf("set grants: %v", err)
	}
	got, err := st.GetUserByID(viewer.ID)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if got.AllowAllGroups || len(got.AllowedGroups) != 2 || got.AllowedGroups[0] != "海外" || got.AllowedGroups[1] != "国内" {
		t.Fatalf("unexpected grants: %+v", got)
	}
	if !got.CanViewGroup("海外") || got.CanViewGroup("其它") {
		t.Fatalf("CanViewGroup misbehaves: %+v", got)
	}
	if got.CanViewGroup("") {
		t.Fatalf("默认 分组未被授权，不应可见: %+v", got)
	}
	// 空分组名应归一为“默认”
	if err := st.SetUserGroupGrants(viewer.ID, false, []string{""}); err != nil {
		t.Fatalf("set default group grant: %v", err)
	}
	if g2, err := st.GetUserByID(viewer.ID); err != nil || len(g2.AllowedGroups) != 1 || g2.AllowedGroups[0] != "默认" || !g2.CanViewGroup("") {
		t.Fatalf("empty group should normalize to 默认: %+v err=%v", g2, err)
	}
	if err := st.SetUserGroupGrants(viewer.ID, false, []string{"海外", "国内"}); err != nil {
		t.Fatalf("restore grants: %v", err)
	}
	if visible := got.VisibleGroupsFor([]string{"海外", "其它"}); len(visible) != 1 || visible[0] != "海外" {
		t.Fatalf("VisibleGroupsFor: %v", visible)
	}

	// 已登录 session 同步拿到最新授权
	sessUser, err := st.GetSessionUser(sess)
	if err != nil {
		t.Fatalf("session user: %v", err)
	}
	if sessUser.AllowAllGroups || !sessUser.CanViewGroup("国内") {
		t.Fatalf("session should carry latest grants: %+v", sessUser)
	}

	// 改为全部可见时显式列表会被清空
	if err := st.SetUserGroupGrants(viewer.ID, true, []string{"海外"}); err != nil {
		t.Fatalf("set allow all: %v", err)
	}
	if got, err = st.GetUserByID(viewer.ID); err != nil || !got.AllowAllGroups || len(got.AllowedGroups) != 0 {
		t.Fatalf("allow-all should clear list: %+v err=%v", got, err)
	}
	// admin 恒可见全部
	admin, err := st.CreateUser("admin2", "admin123", "admin")
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	if err := st.SetUserGroupGrants(admin.ID, false, []string{}); err != nil {
		t.Fatalf("set admin grants: %v", err)
	}
	if admin, err = st.GetUserByID(admin.ID); err != nil {
		t.Fatalf("get admin: %v", err)
	}
	if !admin.CanViewGroup("任何分组") {
		t.Fatalf("admin must view every group")
	}

	// 修改密码：原密码校验 + 旧密码失效
	if _, err := st.VerifyUserID(viewer.ID, "nope"); err == nil {
		t.Fatalf("VerifyUserID should reject wrong old password")
	}
	if _, err := st.VerifyUserID(viewer.ID, "view123"); err != nil {
		t.Fatalf("VerifyUserID: %v", err)
	}
	if err := st.UpdateUserPassword(viewer.ID, "newpass1"); err != nil {
		t.Fatalf("update password: %v", err)
	}
	if _, err := st.VerifyUser("viewer1", "view123"); err == nil {
		t.Fatalf("old password must stop working")
	}
	if _, err := st.VerifyUser("viewer1", "newpass1"); err != nil {
		t.Fatalf("new password must work: %v", err)
	}
	// admin 重置他人密码后踢线
	if err := st.DeleteSessionsByUser(viewer.ID); err != nil {
		t.Fatalf("delete sessions by user: %v", err)
	}
	if _, err := st.GetSessionUser(sess); err == nil {
		t.Fatalf("session should be invalidated")
	}

	// 修改用户名
	taken, err := st.UsernameTaken("admin2", viewer.ID)
	if err != nil || !taken {
		t.Fatalf("UsernameTaken should report admin2 taken: %v %v", taken, err)
	}
	if err := st.UpdateUserUsername(viewer.ID, "sre-read"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if _, err := st.VerifyUser("sre-read", "newpass1"); err != nil {
		t.Fatalf("login with new username: %v", err)
	}
	if _, err := st.VerifyUser("viewer1", "newpass1"); err == nil {
		t.Fatalf("old username must stop working")
	}

	// 角色变更 + 列表回读
	if err := st.UpdateUserRole(viewer.ID, "admin"); err != nil {
		t.Fatalf("update role: %v", err)
	}
	users, err := st.ListUsers()
	if err != nil {
		t.Fatalf("list users: %v", err)
	}
	if len(users) != 2 {
		t.Fatalf("expected 2 users, got %d", len(users))
	}
	for _, u := range users {
		if u.Username == "sre-read" {
			if u.Role != "admin" || u.AllowedGroups == nil {
				t.Fatalf("list users should carry role and grants: %+v", u)
			}
		}
	}
}

func TestSettingsNotifyChannelsRoundTrip(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "settings-test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	// 富文本默认开启、面板外链默认空（老库升级上来只多两行 settings，不应该把通知退化成纯文本）
	defaults, derr := st.GetSettings()
	if derr != nil {
		t.Fatalf("defaults: %v", derr)
	}
	if !defaults.NotifyRichText {
		t.Fatal("notify_rich_text 应默认为 true")
	}
	if defaults.NotifyPanelURL != "" {
		t.Fatalf("面板外链默认应为空，实际 %q", defaults.NotifyPanelURL)
	}
	// 企业微信应用消息默认走逐行文本：微信端只渲染 text 与图文卡片，markdown 会显示“暂不支持此消息类型”
	if defaults.WecomAppFormat != "text" {
		t.Fatalf("wecom_app_format 默认应为 text，实际 %q", defaults.WecomAppFormat)
	}

	in := protocol.SystemSettings{
		OfflineGraceSec: 45,
		RawRetainDays:   3,
		AggRetainDays:   30,
		WebhookURL:      "  https://relay.example.com/hook  ",
		FeishuWebhook:   "https://open.feishu.cn/open-apis/bot/v2/hook/abc",
		FeishuSecret:    "  secret-xxx  ",
		WecomWebhook:    "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=1",
		WecomAppCorpID:  " wx1234567890abcdef ",
		WecomAppAgentID: " 1000007 ",
		TGBotToken:      " 123:abc ",
		TGChatID:        " -1001 ",
		PublicIPProbe:   false,
		PublicIPSource:  "  https://ip.internal.example.com/ip  ",
	}
	if err := st.SaveSettings(in); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	got, err := st.GetSettings()
	if err != nil {
		t.Fatalf("get settings: %v", err)
	}
	// 粘贴带空格会让加签和请求默默出错，保存时应自动 trim
	want := protocol.SystemSettings{
		OfflineGraceSec: 45,
		RawRetainDays:   3,
		AggRetainDays:   30,
		WebhookURL:      "https://relay.example.com/hook",
		FeishuWebhook:   "https://open.feishu.cn/open-apis/bot/v2/hook/abc",
		FeishuSecret:    "secret-xxx",
		WecomWebhook:    "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=1",
		WecomAppCorpID:  "wx1234567890abcdef",
		WecomAppAgentID: "1000007",
		// 留空接收人默认写入 @all（全员）
		WecomAppToUser:   "@all",
		TGBotToken:       "123:abc",
		TGChatID:         "-1001",
		PublicIPProbe:    false,
		PublicIPSource:   "https://ip.internal.example.com/ip",
		ProbeIntervalSec: 300,
		ProbeCount:       4,
		ProbeTimeoutMs:   2000,
		ProbeTargets:     []protocol.ProbeTarget{},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("settings round trip mismatch:\n got %+v\nwant %+v", got, want)
	}

	// 清空飞书配置应能写回空字串（而不是保留旧值）
	in.FeishuWebhook, in.FeishuSecret = "", ""
	if err := st.SaveSettings(in); err != nil {
		t.Fatalf("save settings again: %v", err)
	}
	got, err = st.GetSettings()
	if err != nil {
		t.Fatalf("get settings again: %v", err)
	}
	if got.FeishuWebhook != "" || got.FeishuSecret != "" {
		t.Fatalf("清空飞书渠道失败: %+v", got)
	}
	if got.WecomWebhook != want.WecomWebhook {
		t.Fatalf("其他渠道不应被误写: %+v", got)
	}

	// 企业微信应用消息：指定接收人（userid 用 | 分隔）
	in.WecomAppCorpSecret = "corp-secret-1"
	in.WecomAppToUser = "zhangsan|lisi"
	if err := st.SaveSettings(in); err != nil {
		t.Fatalf("save wecom app settings: %v", err)
	}
	if got, err = st.GetSettings(); err != nil {
		t.Fatalf("get wecom app settings: %v", err)
	}
	if got.WecomAppCorpSecret != "corp-secret-1" || got.WecomAppToUser != "zhangsan|lisi" {
		t.Fatalf("企业微信应用字段未正确保存: %+v", got)
	}
	// 接收人改回空 → 回到全员
	// 探测地址清空后应写回空串（空 = 改用内置候选列表）
	in.PublicIPSource = ""
	if err := st.SaveSettings(in); err != nil {
		t.Fatalf("clear public ip source: %v", err)
	}
	if got, err = st.GetSettings(); err != nil || got.PublicIPSource != "" {
		t.Fatalf("public ip source should be clearable: %+v err=%v", got, err)
	}

	// 富文本开关与面板外链要能存/读；尾部斜杠应被归一化（否则拼出 //nodes/1）
	in.NotifyRichText = true
	in.NotifyPanelURL = "http://panel.local/pulse//"
	in.WecomAppFormat = " NEWS " // 大小写与空格入库前归一化
	if err := st.SaveSettings(in); err != nil {
		t.Fatalf("save rich text settings: %v", err)
	}
	if got, err = st.GetSettings(); err != nil {
		t.Fatalf("get rich text settings: %v", err)
	}
	if !got.NotifyRichText || got.NotifyPanelURL != "http://panel.local/pulse" {
		t.Fatalf("富文本/外链回读不一致: %+v", got)
	}
	if got.WecomAppFormat != "news" {
		t.Fatalf("消息类型应归一化为 news，实际 %q", got.WecomAppFormat)
	}

	in.NotifyRichText = false
	in.NotifyPanelURL = " "
	in.WecomAppFormat = " Markdown "
	if err := st.SaveSettings(in); err != nil {
		t.Fatalf("clear rich text settings: %v", err)
	}
	if got, err = st.GetSettings(); err != nil || got.NotifyRichText || got.NotifyPanelURL != "" {
		t.Fatalf("富文本应可关闭、外链应可清空: %+v err=%v", got, err)
	}
	if got.WecomAppFormat != "markdown" {
		t.Fatalf("消息类型应保留且归一化，实际 %q", got.WecomAppFormat)
	}

	in.WecomAppToUser = "  "
	if err := st.SaveSettings(in); err != nil {
		t.Fatalf("save again: %v", err)
	}
	if got, err = st.GetSettings(); err != nil || got.WecomAppToUser != "@all" {
		t.Fatalf("接收人置空应回到 @all: %+v err=%v", got, err)
	}
}

// Agent 版本号存在 nodes.host_json 这个大字段里，因此加字段不需要数据库迁移；
// 这里锁定两个关键语义：新版 Agent 能回读、旧版 Agent（不带版本）会洗掉旧值。
func TestAgentVersionPersistedInHostJSON(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	node, err := st.CreateNode("agent-ver", "测试")
	if err != nil {
		t.Fatalf("create node: %v", err)
	}

	host := &protocol.HostInfo{
		Hostname:       "probe-01",
		Arch:           "amd64",
		AgentVersion:   "0.4.0",
		AgentBuildTime: "2026-12-20T10:00:00+08:00",
		AgentArch:      "linux/amd64",
		AgentProtocol:  protocol.ProtocolVersion,
	}
	if err := st.UpdateNodeHost(node.ID, "10.0.0.5", "1.2.3.4", host, time.Now().Unix()); err != nil {
		t.Fatalf("update host: %v", err)
	}

	got, err := st.GetNodeByToken(node.Token)
	if err != nil {
		t.Fatalf("get node by token: %v", err)
	}
	if got.Host == nil {
		t.Fatalf("host_json 未回读")
	}
	if got.Host.AgentVersion != "0.4.0" || got.Host.AgentArch != "linux/amd64" ||
		got.Host.AgentBuildTime == "" || got.Host.AgentProtocol != protocol.ProtocolVersion {
		t.Fatalf("Agent 版本信息未入库: %+v", got.Host)
	}

	// ListNodes（看板与快照走这条路径）同样要带出版本
	list, err := st.ListNodes()
	if err != nil || len(list) != 1 {
		t.Fatalf("list nodes: %v len=%d", err, len(list))
	}
	if list[0].Host == nil || list[0].Host.AgentVersion != "0.4.0" {
		t.Fatalf("ListNodes 未返回 Agent 版本: %+v", list[0].Host)
	}

	// 旧版 Agent 的 hello 不带版本，host_json 整体覆盖后版本应回到空（界面显示“旧版”）
	if err := st.UpdateNodeHost(node.ID, "10.0.0.5", "1.2.3.4", &protocol.HostInfo{Hostname: "probe-01"}, time.Now().Unix()); err != nil {
		t.Fatalf("update host from legacy agent: %v", err)
	}
	if got, err = st.GetNodeByToken(node.Token); err != nil {
		t.Fatalf("re-get node: %v", err)
	}
	if got.Host == nil || got.Host.AgentVersion != "" || got.Host.AgentProtocol != 0 {
		t.Fatalf("旧版 Agent 应不残留版本号: %+v", got.Host)
	}
}

func TestReorderNodes(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "reorder.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()

	n1, _ := st.CreateNode("node-a", "组1")
	n2, _ := st.CreateNode("node-b", "组1")
	n3, _ := st.CreateNode("node-c", "组2")

	// 重排：传入 [n3, n1]，重复和不存在的 ID 应被忽略，未传入的 n2 应顺延到末尾
	if err := st.ReorderNodes([]int64{n3.ID, n1.ID, n3.ID, 99999}); err != nil {
		t.Fatalf("reorder: %v", err)
	}
	list, err := st.ListNodes()
	if err != nil || len(list) != 3 {
		t.Fatalf("list: %v len=%d", err, len(list))
	}
	if list[0].ID != n3.ID || list[1].ID != n1.ID || list[2].ID != n2.ID {
		t.Fatalf("unexpected order: %d, %d, %d", list[0].ID, list[1].ID, list[2].ID)
	}
	if list[0].SortOrder != 1 || list[1].SortOrder != 2 || list[2].SortOrder != 3 {
		t.Fatalf("unexpected sort_order values: %d, %d, %d", list[0].SortOrder, list[1].SortOrder, list[2].SortOrder)
	}

	// 新建节点应默认追加到末尾
	n4, err := st.CreateNode("node-d", "组0")
	if err != nil {
		t.Fatalf("create n4: %v", err)
	}
	if n4.SortOrder != 4 {
		t.Fatalf("expected n4 sort_order=4, got %d", n4.SortOrder)
	}
	list, _ = st.ListNodes()
	if list[3].ID != n4.ID {
		t.Fatalf("expected new node at end, got %d", list[3].ID)
	}
}
