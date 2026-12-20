package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"falconpulse/internal/protocol"
)

func TestFeishuSignKnownVector(t *testing.T) {
	// 与 Node.js crypto.createHmac('sha256', ts + "\n" + secret).update('').digest('base64') 交叉核对
	got := FeishuSign("1599360473", "qF3NsampleSecret")
	want := "08UU41Qe5PdmkwZhxRdouFHqrtHY9jPAipaNSFULfvA="
	if got != want {
		t.Fatalf("FeishuSign = %q, want %q", got, want)
	}
}

// stub 启动一个假渠道服务，返回 URL 与「收到的请求体」读取函数
func stub(t *testing.T, status int, response string) (string, func() map[string]any) {
	t.Helper()
	var (
		mu  sync.Mutex
		got map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		parsed := map[string]any{}
		_ = json.Unmarshal(b, &parsed)
		mu.Lock()
		got = parsed
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(response))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return got
	}
}

func sampleMessage() Message {
	return Message{
		Title:     "[falconPulse][offline] gbl-ubuntu",
		Body:      "节点 gbl-ubuntu 已连续 63 秒未收到心跳",
		Text:      "[falconPulse][offline] gbl-ubuntu\n节点 gbl-ubuntu 已连续 63 秒未收到心跳\n时间: 2026-12-19 22:41:07",
		NodeName:  "gbl-ubuntu",
		Kind:      "offline",
		Severity:  "error",
		CreatedAt: 1799999999,
	}
}

func TestFeishuPayloadAndSign(t *testing.T) {
	url, body := stub(t, http.StatusOK, `{"code":0,"msg":"success","data":{}}`)
	s := New(Config{FeishuWebhook: url, FeishuSecret: "sec-ret"})

	res := s.Send(context.Background(), ChannelFeishu, sampleMessage())
	if !res.OK {
		t.Fatalf("expected success, got %+v", res)
	}

	got := body()
	if got["msg_type"] != "text" {
		t.Fatalf("msg_type = %v", got["msg_type"])
	}
	content, ok := got["content"].(map[string]any)
	if !ok || !strings.Contains(content["text"].(string), "falconPulse") {
		t.Fatalf("content.text missing: %+v", got["content"])
	}
	ts, _ := got["timestamp"].(string)
	sign, _ := got["sign"].(string)
	if ts == "" || sign == "" {
		t.Fatalf("开启加签时应带 timestamp 与 sign: %+v", got)
	}
	if sign != FeishuSign(ts, "sec-ret") {
		t.Fatalf("sign mismatch: got %q", sign)
	}
	// 企业微信/钉钉的字段不应混进飞书报文
	if _, exists := got["msgtype"]; exists {
		t.Fatalf("飞书报文不应带 msgtype 字段: %+v", got)
	}
}

func TestFeishuSuccessWithoutSecret(t *testing.T) {
	url, body := stub(t, http.StatusOK, `{"StatusCode":0,"StatusMessage":"success"}`)
	res := New(Config{FeishuWebhook: url}).Send(context.Background(), ChannelFeishu, sampleMessage())
	if !res.OK {
		t.Fatalf("legacy success body should pass: %+v", res)
	}
	if got := body(); got["sign"] != nil || got["timestamp"] != nil {
		t.Fatalf("未配置密钥时不应带签名字段: %+v", got)
	}
}

// 飞书业务失败也返回 HTTP 200，必须解析响应体
func TestFeishuHTTP200BusinessError(t *testing.T) {
	url, _ := stub(t, http.StatusOK, `{"code":19021,"msg":"sign match fail"}`)
	res := New(Config{FeishuWebhook: url}).Send(context.Background(), ChannelFeishu, sampleMessage())
	if res.OK {
		t.Fatalf("code=19021 must be a failure")
	}
	if res.Code != "19021" {
		t.Fatalf("code = %q", res.Code)
	}
	if !strings.Contains(res.Detail, "签名") || !strings.Contains(res.Detail, "19021") {
		t.Fatalf("detail 应包含错误码与中文提示: %q", res.Detail)
	}
}

func TestWecomPayloadAndRateLimitHint(t *testing.T) {
	url, _ := stub(t, http.StatusOK, `{"errcode":45009,"errmsg":"api freq out of limit"}`)
	res := New(Config{WecomWebhook: url}).Send(context.Background(), ChannelWecom, sampleMessage())
	if res.OK || res.Code != "45009" {
		t.Fatalf("expected 45009 failure, got %+v", res)
	}
	if !strings.Contains(res.Detail, "20 条/分钟") {
		t.Fatalf("detail 应说明频率限制: %q", res.Detail)
	}

	okURL, okBody := stub(t, http.StatusOK, `{"errcode":0,"errmsg":"ok"}`)
	res = New(Config{WecomWebhook: okURL}).Send(context.Background(), ChannelWecom, sampleMessage())
	if !res.OK {
		t.Fatalf("expected success, got %+v", res)
	}
	got := okBody()
	text, ok := got["text"].(map[string]any)
	if got["msgtype"] != "text" || !ok || !strings.Contains(text["content"].(string), "gbl-ubuntu") {
		t.Fatalf("企业微信报文格式不符: %+v", got)
	}
}

func TestWecomTruncatesLongText(t *testing.T) {
	url, body := stub(t, http.StatusOK, `{"errcode":0,"errmsg":"ok"}`)
	long := strings.Repeat("超长日志内容", 600) // 7200 字节，远超 2048
	res := New(Config{WecomWebhook: url}).Send(context.Background(), ChannelWecom, Message{Text: long})
	if !res.OK {
		t.Fatalf("send failed: %+v", res)
	}
	content := body()["text"].(map[string]any)["content"].(string)
	if len(content) > 2048 {
		t.Fatalf("content 超过 2048 字节: %d", len(content))
	}
	if !strings.HasSuffix(content, "...") {
		t.Fatalf("截断应保留省略号: %q", content[len(content)-10:])
	}
}

func TestTelegramBlockedBot(t *testing.T) {
	var (
		mu   sync.Mutex
		form string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		form = string(b)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":false,"error_code":403,"description":"bot was blocked by the user"}`))
	}))
	defer srv.Close()

	srvURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse test server url: %v", err)
	}
	// 发送地址硬编码为 api.telegram.org，用 RoundTripper 改写到本地假服务
	s := NewWithClient(Config{TGBotToken: "123:abc", TGChatID: "-1001"}, &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			req.URL = srvURL
			req.Host = ""
			return http.DefaultTransport.RoundTrip(req)
		}),
	})
	res := s.Send(context.Background(), ChannelTelegram, sampleMessage())
	if res.OK {
		t.Fatalf("ok=false 必须判失败: %+v", res)
	}
	if res.Code != "403" || !strings.Contains(res.Detail, "Chat ID") {
		t.Fatalf("detail 应带 403 与中文解释: %q", res.Detail)
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(form, "chat_id=-1001") {
		t.Fatalf("表单缺少 chat_id: %q", form)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGenericWebhookKeepsLegacyFields(t *testing.T) {
	url, body := stub(t, http.StatusOK, `{"ok":true}`)
	res := New(Config{WebhookURL: url}).Send(context.Background(), ChannelWebhook, sampleMessage())
	if !res.OK {
		t.Fatalf("expected success, got %+v", res)
	}
	got := body()
	for _, k := range []string{"title", "message", "node_name", "kind", "severity", "created_at", "msg_type", "msgtype", "content", "text"} {
		if _, ok := got[k]; !ok {
			t.Fatalf("通用 Webhook 缺少字段 %q: %+v", k, got)
		}
	}
	if got["node_name"] != "gbl-ubuntu" || got["kind"] != "offline" {
		t.Fatalf("字段内容不符: %+v", got)
	}
}

func TestGenericWebhookChecksBusinessCode(t *testing.T) {
	url, _ := stub(t, http.StatusOK, `{"errcode":93000,"errmsg":"invalid webhook url"}`)
	res := New(Config{WebhookURL: url}).Send(context.Background(), ChannelWebhook, sampleMessage())
	if res.OK || res.Code != "93000" {
		t.Fatalf("HTTP 200 + errcode!=0 必须判失败: %+v", res)
	}
}

func TestGenericWebhookNonJSONBodyIsSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	res := New(Config{WebhookURL: srv.URL}).Send(context.Background(), ChannelWebhook, sampleMessage())
	if !res.OK {
		t.Fatalf("非 JSON 且 2xx 应视为成功: %+v", res)
	}
}

func TestNonHTTPSchemeRejected(t *testing.T) {
	res := New(Config{WecomWebhook: "ftp://example.com/hook"}).Send(context.Background(), ChannelWecom, sampleMessage())
	if res.OK || !strings.Contains(res.Detail, "http") {
		t.Fatalf("非 http/https 地址应被拒绝: %+v", res)
	}
}

func TestHTTPLike5xxSurfacesSnippet(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("upstream down"))
	}))
	defer srv.Close()
	res := New(Config{FeishuWebhook: srv.URL}).Send(context.Background(), ChannelFeishu, sampleMessage())
	if res.OK || !strings.Contains(res.Detail, "502") {
		t.Fatalf("非 2xx 应带状态码返回: %+v", res)
	}
}

func TestChannelsEnabledAndFromSettings(t *testing.T) {
	cfg := FromSettings(protocol.SystemSettings{
		FeishuWebhook: "  https://open.feishu.cn/hook/x  ",
		FeishuSecret:  " secret ",
		WecomWebhook:  "https://qyapi.weixin.qq.com/send?key=1",
		TGBotToken:    "tok",
		TGChatID:      ""})
	if cfg.FeishuWebhook != "https://open.feishu.cn/hook/x" || cfg.FeishuSecret != "secret" {
		t.Fatalf("FromSettings 应去空格: %+v", cfg)
	}
	got := cfg.Channels()
	want := []string{ChannelFeishu, ChannelWecom}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("Channels = %v, want %v", got, want)
	}
	if cfg.Enabled(ChannelTelegram) {
		t.Fatalf("缺少 Chat ID 时 Telegram 不算已配置")
	}
}

func TestChannelNames(t *testing.T) {
	for ch, want := range map[string]string{
		ChannelFeishu:   "飞书",
		ChannelWecom:    "企业微信",
		ChannelWecomApp: "企业微信应用",
		ChannelWebhook:  "通用 Webhook",
		ChannelTelegram: "Telegram",
	} {
		if got := ChannelName(ch); got != want {
			t.Fatalf("ChannelName(%s) = %s, want %s", ch, got, want)
		}
	}
}

// ---- 企业微信自建应用消息（gettoken + message/send）----

type wecomStub struct {
	mu            sync.Mutex
	gettokenCalls int
	sendCalls     int
	accessToken   string
	corpid        string
	secret        string
	body          map[string]any
	responses     []string
}

func (s *wecomStub) snapshot() (gettoken, send int, token string, body map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gettokenCalls, s.sendCalls, s.accessToken, s.body
}

// stubWecomAPI 模拟企业微信 API；sendResponses 按发送次数依次返回（缺省为成功）
func stubWecomAPI(t *testing.T, sendResponses ...string) (string, *wecomStub) {
	t.Helper()
	st := &wecomStub{responses: sendResponses}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			st.mu.Lock()
			st.gettokenCalls++
			st.corpid = r.URL.Query().Get("corpid")
			st.secret = r.URL.Query().Get("corpsecret")
			token := "TOKEN-" + strconv.Itoa(st.gettokenCalls)
			st.mu.Unlock()
			_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok","access_token":"` + token + `","expires_in":7200}`))
		case "/cgi-bin/message/send":
			b, _ := io.ReadAll(r.Body)
			parsed := map[string]any{}
			_ = json.Unmarshal(b, &parsed)
			st.mu.Lock()
			st.sendCalls++
			st.accessToken = r.URL.Query().Get("access_token")
			st.body = parsed
			resp := `{"errcode":0,"errmsg":"ok"}`
			if st.sendCalls <= len(st.responses) {
				resp = st.responses[st.sendCalls-1]
			}
			st.mu.Unlock()
			_, _ = w.Write([]byte(resp))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"errcode":404,"errmsg":"no such api"}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, st
}

func wecomAppConfig(base string) Config {
	return Config{
		WecomAppCorpID:     "wx-e2e-corpid",
		WecomAppCorpSecret: "corp-secret-e2e",
		WecomAppAgentID:    "1000007",
		WecomAPIBase:       base,
	}
}

func TestWecomAppSendAndTokenCache(t *testing.T) {
	ClearWecomTokenCache()
	defer ClearWecomTokenCache()

	base, st := stubWecomAPI(t)
	s := New(wecomAppConfig(base))

	res := s.Send(context.Background(), ChannelWecomApp, sampleMessage())
	if !res.OK {
		t.Fatalf("expected success, got %+v", res)
	}

	gettoken, send, token, body := st.snapshot()
	if gettoken != 1 || send != 1 {
		t.Fatalf("gettoken=%d send=%d, want 1/1", gettoken, send)
	}
	if token != "TOKEN-1" {
		t.Fatalf("message/send 未带上刚获取的 access_token: %q", token)
	}
	if body["msgtype"] != "text" || body["touser"] != "@all" {
		t.Fatalf("报文不符: %+v", body)
	}
	// agentid 必须是数字（官方示例为 int）
	if id, ok := body["agentid"].(float64); !ok || int64(id) != 1000007 {
		t.Fatalf("agentid 应为数字 1000007，实际 %#v", body["agentid"])
	}
	text, _ := body["text"].(map[string]any)
	if text == nil || !strings.Contains(text["content"].(string), "gbl-ubuntu") {
		t.Fatalf("text.content 缺失: %+v", body["text"])
	}

	// 换一个 Sender 实例但同一 corpid/secret：token 应命中进程级缓存，不再 gettoken
	res2 := New(wecomAppConfig(base)).Send(context.Background(), ChannelWecomApp, sampleMessage())
	if !res2.OK {
		t.Fatalf("second send failed: %+v", res2)
	}
	gettoken, send, token, _ = st.snapshot()
	if gettoken != 1 || send != 2 || token != "TOKEN-1" {
		t.Fatalf("access_token 未复用: gettoken=%d send=%d token=%s", gettoken, send, token)
	}
}

func TestWecomAppTokenExpiredForcesRefresh(t *testing.T) {
	ClearWecomTokenCache()
	defer ClearWecomTokenCache()

	base, st := stubWecomAPI(t,
		`{"errcode":40014,"errmsg":"invalid access_token"}`,
		`{"errcode":0,"errmsg":"ok"}`)

	res := New(wecomAppConfig(base)).Send(context.Background(), ChannelWecomApp, sampleMessage())
	if !res.OK {
		t.Fatalf("token 失效应自动刷新重试: %+v", res)
	}
	gettoken, send, token, _ := st.snapshot()
	if gettoken != 2 || send != 2 || token != "TOKEN-2" {
		t.Fatalf("gettoken=%d send=%d token=%s，期望 2/2/TOKEN-2", gettoken, send, token)
	}
}

func TestWecomAppUntrustedIPHint(t *testing.T) {
	ClearWecomTokenCache()
	defer ClearWecomTokenCache()

	base, _ := stubWecomAPI(t, `{"errcode":60020,"errmsg":"not allow to access from your ip, hint:[1.2.3.4]"}`)
	res := New(wecomAppConfig(base)).Send(context.Background(), ChannelWecomApp, sampleMessage())
	if res.OK || res.Code != "60020" {
		t.Fatalf("60020 应判失败: %+v", res)
	}
	if !strings.Contains(res.Detail, "企业可信 IP") {
		t.Fatalf("应提示企业可信 IP 白名单: %q", res.Detail)
	}
}

func TestWecomAppInvalidUserAndAgentID(t *testing.T) {
	ClearWecomTokenCache()
	defer ClearWecomTokenCache()

	// errcode=0 但部分成员收不到：算成功，但要在 detail 里提醒可见范围
	base, _ := stubWecomAPI(t, `{"errcode":0,"errmsg":"ok","invaliduser":"zhangsan|lisi"}`)
	res := New(wecomAppConfig(base)).Send(context.Background(), ChannelWecomApp, sampleMessage())
	if !res.OK || !strings.Contains(res.Detail, "可见范围") {
		t.Fatalf("invaliduser 应提醒可见范围: %+v", res)
	}

	// 全部成员无效
	base2, _ := stubWecomAPI(t, `{"errcode":81013,"errmsg":"user & party & tag all invalid"}`)
	res = New(wecomAppConfig(base2)).Send(context.Background(), ChannelWecomApp, sampleMessage())
	if res.OK || res.Code != "81013" || !strings.Contains(res.Detail, "可见范围") {
		t.Fatalf("81013 处理不符: %+v", res)
	}

	// AgentId 不是数字
	cfg := wecomAppConfig(base)
	cfg.WecomAppAgentID = "1000007x"
	res = New(cfg).Send(context.Background(), ChannelWecomApp, sampleMessage())
	if res.OK || !strings.Contains(res.Detail, "AgentId") {
		t.Fatalf("AgentId 非数字应报错: %+v", res)
	}
}

func TestWecomAppGetTokenFailureAndCustomTouser(t *testing.T) {
	ClearWecomTokenCache()
	defer ClearWecomTokenCache()

	// gettoken 直接被拒（Secret 错）
	tokenFail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"errcode":40013,"errmsg":"invalid corpid"}`))
	}))
	defer tokenFail.Close()
	ClearWecomTokenCache()
	res := New(wecomAppConfig(tokenFail.URL)).Send(context.Background(), ChannelWecomApp, sampleMessage())
	if res.OK || !strings.Contains(res.Detail, "access_token") || !strings.Contains(res.Detail, "企业 ID") {
		t.Fatalf("gettoken 失败提示不符: %+v", res)
	}

	// 自定义接收人应原样写进 touser
	base, st := stubWecomAPI(t)
	ClearWecomTokenCache()
	cfg := wecomAppConfig(base)
	cfg.WecomAppToUser = "zhangsan|lisi"
	if res = New(cfg).Send(context.Background(), ChannelWecomApp, sampleMessage()); !res.OK {
		t.Fatalf("custom touser send failed: %+v", res)
	}
	_, _, _, body := st.snapshot()
	if body["touser"] != "zhangsan|lisi" {
		t.Fatalf("touser = %v", body["touser"])
	}
}

func TestWecomAppEnabledRequiresAllThree(t *testing.T) {
	cfg := wecomAppConfig("https://example.com")
	if !cfg.Enabled(ChannelWecomApp) {
		t.Fatalf("三项齐全时应启用")
	}
	cfg.WecomAppAgentID = ""
	if cfg.Enabled(ChannelWecomApp) || cfg.Enabled(ChannelWecom) {
		t.Fatalf("缺 AgentId 不应启用，且不影响群机器人渠道")
	}
}

// ---------- 富文本排版（企微 markdown / 飞书 post / Telegram HTML）与退回纯文本 ----------

func richSampleMessage() Message {
	return Message{
		Title:     "[falconPulse][disk] 官网",
		Body:      "磁盘 /data 使用率 93.7% 超过阈值 90%（连续 3 次）",
		Text:      "[falconPulse][disk] 官网\n磁盘 /data 使用率 93.7% 超过阈值 90%（连续 3 次）",
		NodeName:  "官网",
		NodeID:    7,
		Kind:      "disk",
		Severity:  "critical",
		CreatedAt: 1766200000,
	}
}

func richTestConfig(base string) Config {
	return Config{
		WecomAppFormat:     FormatMarkdown, // 这一组用例针对 markdown，图文卡片另测
		WecomAppCorpID:     "wx1234567890abcdef",
		WecomAppCorpSecret: "secret",
		WecomAppAgentID:    "1000008",
		WecomAPIBase:       base,
		RichText:           true,
		PanelURL:           "http://panel.local/pulse/",
	}
}

func TestWecomAppSendsMarkdownWithPanelLink(t *testing.T) {
	var calls []map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/cgi-bin/gettoken", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "access_token": "t", "expires_in": 7200})
	})
	mux.HandleFunc("/cgi-bin/message/send", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		calls = append(calls, req)
		_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	res := NewWithClient(richTestConfig(srv.URL), &http.Client{Timeout: 2 * time.Second}).
		Send(context.Background(), ChannelWecomApp, richSampleMessage())
	if !res.OK {
		t.Fatalf("send result: %+v", res)
	}
	if len(calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(calls))
	}
	req := calls[0]
	if req["msgtype"] != "markdown" {
		t.Fatalf("msgtype = %v, want markdown", req["msgtype"])
	}
	md, _ := req["markdown"].(map[string]any)
	content, _ := md["content"].(string)
	for _, want := range []string{
		"## 💾 磁盘容量超阈值 · 官网",
		"> 👤 节点: 官网",
		"<font color=\"warning\">磁盘 /data 使用率 93.7%",
		"> 🚨 状态: <font color=\"warning\">严重</font>",
		"[打开监控面板](http://panel.local/pulse/nodes/7)",
		"📮 来源: falconPulse", // 飞书关键词兜底，正文里留着产品名
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("markdown 缺少 %q，实际:\n%s", want, content)
		}
	}
	if len(content) > maxWecomMarkdownBytes {
		t.Fatalf("markdown %d 字节，超过 %d", len(content), maxWecomMarkdownBytes)
	}
}

func TestWecomAppMarkdownTruncatedToLimit(t *testing.T) {
	var content string
	mux := http.NewServeMux()
	mux.HandleFunc("/cgi-bin/gettoken", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "access_token": "t", "expires_in": 7200})
	})
	mux.HandleFunc("/cgi-bin/message/send", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if md, ok := req["markdown"].(map[string]any); ok {
			content, _ = md["content"].(string)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	msg := richSampleMessage()
	msg.Body = strings.Repeat("超长正文", 900) // 中文 3 字节，足够触发截断
	if _, err := doSend(t, srv.URL, msg); err != nil {
		t.Fatal(err)
	}
	if content == "" {
		t.Fatal("未取到 markdown 正文")
	}
	if len(content) > 2048 {
		t.Fatalf("markdown %d 字节，超过企业微信 2048 上限", len(content))
	}
	if !strings.Contains(content, "…") {
		t.Fatal("超长正文应被截断并留省略号")
	}
	if strings.Contains(content, "</font…") || strings.HasSuffix(content, "<fon") {
		t.Fatalf("截断把标签切坏了:\n%s", content[len(content)-60:])
	}
}

// doSend 只关心能否发出，返回结果详情
func doSend(t *testing.T, base string, msg Message) (Result, error) {
	t.Helper()
	res := NewWithClient(richTestConfig(base), &http.Client{Timeout: 2 * time.Second}).
		Send(context.Background(), ChannelWecomApp, msg)
	if res.Channel != ChannelWecomApp {
		return res, fmt.Errorf("channel = %s", res.Channel)
	}
	return res, nil
}

func TestWecomAppMarkdownFallsBackToText(t *testing.T) {
	var msgtypes []string
	n := 0
	mux := http.NewServeMux()
	mux.HandleFunc("/cgi-bin/gettoken", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "access_token": "t", "expires_in": 7200})
	})
	mux.HandleFunc("/cgi-bin/message/send", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		msgtypes = append(msgtypes, fmt.Sprint(req["msgtype"]))
		n++
		code := 0
		if n == 1 {
			code = 45009 // 超频：markdown 这次没发出去
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"errcode": code, "errmsg": "api freq limit"})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	res := NewWithClient(richTestConfig(srv.URL), &http.Client{Timeout: 2 * time.Second}).
		Send(context.Background(), ChannelWecomApp, richSampleMessage())
	if !res.OK {
		t.Fatalf("应退回纯文本后成功: %+v", res)
	}
	if len(msgtypes) != 2 || msgtypes[0] != "markdown" || msgtypes[1] != "text" {
		t.Fatalf("发送顺序 = %v，应为 markdown → text", msgtypes)
	}
	if !strings.Contains(res.Detail, "退回纯文本") {
		t.Fatalf("Detail 应说明退回纯文本: %s", res.Detail)
	}
}

func TestFeishuRichPostAndFallback(t *testing.T) {
	var payloads []map[string]any
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p map[string]any
		_ = json.NewDecoder(r.Body).Decode(&p)
		payloads = append(payloads, p)
		n++
		if n == 1 {
			// 关键词没命中（正文里其实有 falconPulse，这里只模拟富文本被拒）
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 19024, "msg": "Key Words Not Found"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "success"})
	}))
	defer srv.Close()

	cfg := Config{FeishuWebhook: srv.URL, RichText: true, PanelURL: "http://panel.local/pulse"}
	res := NewWithClient(cfg, &http.Client{Timeout: 2 * time.Second}).Send(context.Background(), ChannelFeishu, richSampleMessage())
	if len(payloads) != 2 {
		t.Fatalf("应重发一次，实际 %d 次", len(payloads))
	}
	first, _ := payloads[0]["content"].(map[string]any)
	post, _ := first["post"].(map[string]any)
	zh, _ := post["zh_cn"].(map[string]any)
	title, _ := zh["title"].(string)
	if !strings.Contains(title, "磁盘容量超阈值") {
		t.Fatalf("飞书 post title = %q", title)
	}
	lines, _ := zh["content"].([]any)
	if len(lines) < 3 {
		t.Fatalf("post 行数 = %d", len(lines))
	}
	if payloads[0]["msg_type"] != "post" || payloads[1]["msg_type"] != "text" {
		t.Fatalf("msg_type 序列 = %v / %v", payloads[0]["msg_type"], payloads[1]["msg_type"])
	}
	if !res.OK || !strings.Contains(res.Detail, "退回纯文本") {
		t.Fatalf("result: %+v", res)
	}
	// 富文本里必须带面板链接
	if !strings.Contains(fmt.Sprint(lines), "/pulse/nodes/7") {
		t.Fatalf("post 内容缺少面板链接: %v", lines)
	}
}

func TestTelegramHTMLWithPlainFallback(t *testing.T) {
	var forms []string
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		forms = append(forms, r.Form.Encode())
		n++
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: can't parse entities"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	cfg := Config{TGBotToken: "t", TGChatID: "c", TelegramAPIBase: srv.URL, RichText: true, PanelURL: "http://panel.local/pulse"}
	res := NewWithClient(cfg, &http.Client{Timeout: 2 * time.Second}).Send(context.Background(), ChannelTelegram, richSampleMessage())
	if len(forms) != 2 {
		t.Fatalf("应重发一次，实际 %d 次", len(forms))
	}
	if !strings.Contains(forms[0], "parse_mode=HTML") || !strings.Contains(forms[0], "%3Cb%3E") {
		t.Fatalf("首次应为 HTML 排版: %s", forms[0][:min(200, len(forms[0]))])
	}
	if strings.Contains(forms[1], "parse_mode") {
		t.Fatalf("重发应不带 parse_mode: %s", forms[1][:min(200, len(forms[1]))])
	}
	if !res.OK || !strings.Contains(res.Detail, "退回纯文本") {
		t.Fatalf("result: %+v", res)
	}
}

// 传输层失败（可能已送达）不该重发，避免重复告警
func TestRichTextTransportErrorNoResend(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		http.Error(w, "bad gateway", http.StatusBadGateway)
	}))
	defer srv.Close()

	cfg := Config{FeishuWebhook: srv.URL, RichText: true}
	res := NewWithClient(cfg, &http.Client{Timeout: 2 * time.Second}).Send(context.Background(), ChannelFeishu, richSampleMessage())
	if res.OK {
		t.Fatal("502 应判失败")
	}
	if got := atomic.LoadInt32(&n); got != 1 {
		t.Fatalf("传输层失败不应重发，实际请求 %d 次", got)
	}
}

// 关掉开关时必须回到纯文本（微信端看通知的场景）
func TestRichTextDisabledSendsPlainText(t *testing.T) {
	var msgtypes []string
	mux := http.NewServeMux()
	mux.HandleFunc("/cgi-bin/gettoken", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "access_token": "t", "expires_in": 7200})
	})
	mux.HandleFunc("/cgi-bin/message/send", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		msgtypes = append(msgtypes, fmt.Sprint(req["msgtype"]))
		_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := richTestConfig(srv.URL)
	cfg.RichText = false
	res := NewWithClient(cfg, &http.Client{Timeout: 2 * time.Second}).Send(context.Background(), ChannelWecomApp, richSampleMessage())
	if !res.OK {
		t.Fatalf("result: %+v", res)
	}
	if len(msgtypes) != 1 || msgtypes[0] != "text" {
		t.Fatalf("msgtypes = %v, want [text]", msgtypes)
	}
}

// 企业微信群机器人始终是纯文本，且 @ 人用的就是 text 的 mentioned_list
func TestWecomRobotStaysPlainText(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "errmsg": "ok"})
	}))
	defer srv.Close()

	cfg := Config{WecomWebhook: srv.URL, RichText: true}
	if res := NewWithClient(cfg, &http.Client{Timeout: 2 * time.Second}).Send(context.Background(), ChannelWecom, richSampleMessage()); !res.OK {
		t.Fatalf("result: %+v", res)
	}
	if got["msgtype"] != "text" {
		t.Fatalf("群机器人 msgtype = %v, want text", got["msgtype"])
	}
}

func TestWecomMarkdownAndTelegramHTMLHelpers(t *testing.T) {
	cfg := Config{PanelURL: "http://p/pulse"}
	msg := Message{Kind: "recover", Severity: "info", NodeName: "硅谷", Body: "节点恢复上线", NodeID: 3}
	md := wecomMarkdown(cfg, msg, maxWecomMarkdownBytes)
	if !strings.Contains(md, "✅") || !strings.Contains(md, `<font color="info">`) {
		t.Fatalf("恢复事件应是绿色 ✅:\n%s", md)
	}
	html := telegramHTML(cfg, msg)
	if !strings.Contains(html, "<a href=\"http://p/pulse/nodes/3\">") {
		t.Fatalf("Telegram 链接缺失: %s", html)
	}
	esc := telegramHTML(Config{}, Message{Kind: "cpu", NodeName: "a<b>&c", Body: "x > y"})
	if !strings.Contains(esc, "a&lt;b&gt;&amp;c") {
		t.Fatalf("HTML 转义缺失: %s", esc)
	}
	if panelLink(Config{}, msg) != "" {
		t.Fatal("未配置外链时不应带链接")
	}
}

// min 用 Go 1.21+ 内置即可，这里不再自定义

// ---------- 企业微信应用消息：图文卡片 news 是微信端唯一能看的富文本 ----------

func TestWecomAppNewsCard(t *testing.T) {
	var req map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/cgi-bin/gettoken", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "access_token": "t", "expires_in": 7200})
	})
	mux.HandleFunc("/cgi-bin/message/send", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := richTestConfig(srv.URL)
	cfg.WecomAppFormat = FormatNews
	res := NewWithClient(cfg, &http.Client{Timeout: 2 * time.Second}).Send(context.Background(), ChannelWecomApp, richSampleMessage())
	if !res.OK {
		t.Fatalf("result: %+v", res)
	}
	if req["msgtype"] != FormatNews {
		t.Fatalf("msgtype = %v, want news", req["msgtype"])
	}
	news, _ := req["news"].(map[string]any)
	arts, _ := news["articles"].([]any)
	if len(arts) != 1 {
		t.Fatalf("articles = %v", news["articles"])
	}
	a, _ := arts[0].(map[string]any)
	title, _ := a["title"].(string)
	desc, _ := a["description"].(string)
	link, _ := a["url"].(string)
	if !strings.Contains(title, "磁盘容量超阈值") || !strings.Contains(title, "官网") {
		t.Fatalf("图文卡片 title = %q", title)
	}
	if !strings.Contains(desc, "93.7%") || !strings.Contains(desc, "falconPulse") {
		t.Fatalf("图文卡片 description = %q", desc)
	}
	if link != "http://panel.local/pulse/nodes/7" {
		t.Fatalf("图文卡片 url = %q", link)
	}
	// 平台硬限制：title ≤128 字节、description ≤512 字节
	if len(title) > 128 || len(desc) > 512 {
		t.Fatalf("图文卡片超出平台限制: title %d / desc %d 字节", len(title), len(desc))
	}
}

// 图文卡片的 url 是必填项：没配面板外链时必须退回 markdown
func TestWecomAppNewsNeedsPanelURL(t *testing.T) {
	var msgtypes []string
	mux := http.NewServeMux()
	mux.HandleFunc("/cgi-bin/gettoken", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "access_token": "t", "expires_in": 7200})
	})
	mux.HandleFunc("/cgi-bin/message/send", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		msgtypes = append(msgtypes, fmt.Sprint(req["msgtype"]))
		_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := richTestConfig(srv.URL)
	cfg.WecomAppFormat = FormatNews
	cfg.PanelURL = ""
	if res := NewWithClient(cfg, &http.Client{Timeout: 2 * time.Second}).Send(context.Background(), ChannelWecomApp, richSampleMessage()); !res.OK {
		t.Fatalf("result: %+v", res)
	}
	if len(msgtypes) != 1 || msgtypes[0] != FormatMarkdown {
		t.Fatalf("没配外链时 news 应退回 markdown，实际 %v", msgtypes)
	}
}

// 三个排版选项各自生效；关富文本优先于类型选择
func TestWecomAppFormatSelection(t *testing.T) {
	cases := []struct {
		name     string
		format   string
		rich     bool
		wantType string
	}{
		{"图文", FormatNews, true, FormatNews},
		{"markdown", FormatMarkdown, true, FormatMarkdown},
		{"纯文本", FormatText, true, FormatText},
		{"无法识别的类型按默认逐行文本", "template_card", true, FormatText},
		{"大小写照收", "Markdown", true, FormatMarkdown},
		{"关掉富文本一律纯文本", FormatNews, false, FormatText},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			mux := http.NewServeMux()
			mux.HandleFunc("/cgi-bin/gettoken", func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "access_token": "t", "expires_in": 7200})
			})
			mux.HandleFunc("/cgi-bin/message/send", func(w http.ResponseWriter, r *http.Request) {
				var req map[string]any
				_ = json.NewDecoder(r.Body).Decode(&req)
				got = fmt.Sprint(req["msgtype"])
				_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0})
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()

			cfg := richTestConfig(srv.URL)
			cfg.WecomAppFormat = tc.format
			cfg.RichText = tc.rich
			if res := NewWithClient(cfg, &http.Client{Timeout: 2 * time.Second}).Send(context.Background(), ChannelWecomApp, richSampleMessage()); !res.OK {
				t.Fatalf("result: %+v", res)
			}
			if got != tc.wantType {
				t.Fatalf("format=%q rich=%v 时应发 %s，实际 %s", tc.format, tc.rich, tc.wantType, got)
			}
		})
	}
}

// 图文卡片同样要有纯文本兜底，否则平台一报错就没人收到告警
func TestWecomAppNewsFallsBackToText(t *testing.T) {
	var msgtypes []string
	n := 0
	mux := http.NewServeMux()
	mux.HandleFunc("/cgi-bin/gettoken", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "access_token": "t", "expires_in": 7200})
	})
	mux.HandleFunc("/cgi-bin/message/send", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		msgtypes = append(msgtypes, fmt.Sprint(req["msgtype"]))
		n++
		code := 0
		if n == 1 {
			code = 45009
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"errcode": code, "errmsg": "api freq limit"})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := richTestConfig(srv.URL)
	cfg.WecomAppFormat = FormatNews
	res := NewWithClient(cfg, &http.Client{Timeout: 2 * time.Second}).Send(context.Background(), ChannelWecomApp, richSampleMessage())
	if !res.OK {
		t.Fatalf("应退回纯文本后成功: %+v", res)
	}
	if len(msgtypes) != 2 || msgtypes[0] != FormatNews || msgtypes[1] != FormatText {
		t.Fatalf("发送顺序 = %v，应为 news → text", msgtypes)
	}
}

// 逐行 emoji 字段排版（对齐运维面板那种通知风格）：微信 / 企业微信 / 飞书 / Telegram 都能看清
func TestPlainTextFieldLayout(t *testing.T) {
	cfg := Config{RichText: true, PanelURL: "http://panel.local/pulse"}
	got := plainText(cfg, richSampleMessage())
	ts := time.Unix(1766200000, 0).Format("2006-01-02 15:04:05") // 不写死时区，CI 上是 UTC
	want := "💾 磁盘容量超阈值 · 官网\n\n" +
		"👤 节点: 官网\n" +
		"📢 详情: 磁盘 /data 使用率 93.7% 超过阈值 90%（连续 3 次）\n" +
		"🚨 状态: 严重\n\n" +
		"🕐 时间: " + ts + "\n" +
		"🔗 面板: http://panel.local/pulse/nodes/7\n" +
		"📮 来源: falconPulse"
	if got != want {
		t.Fatalf("逐行排版不一致:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}

	// 没配外链就不该有面板行；没节点就不该有节点行
	noLink := plainText(Config{RichText: true}, Message{Kind: "notify", Severity: "warning", Body: "企业微信推送失败"})
	if strings.Contains(noLink, "🔗 面板") || strings.Contains(noLink, "👤 节点") {
		t.Fatalf("空字段不应出行:\n%s", noLink)
	}

	// 关掉富文本要完全回到老样式（有人就是要一行式纯文本）
	legacy := plainText(Config{}, richSampleMessage())
	if !strings.Contains(legacy, "[falconPulse][disk] 官网") || strings.Contains(legacy, "👤") {
		t.Fatalf("富文本关闭后应退回原始纯文本:\n%s", legacy)
	}
}

// 群机器人是纯 text，但字段排版同样生效（微信里看就是这个效果）
func TestWecomRobotUsesFieldLayout(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "errmsg": "ok"})
	}))
	defer srv.Close()

	cfg := Config{WecomWebhook: srv.URL, RichText: true}
	if res := NewWithClient(cfg, &http.Client{Timeout: 2 * time.Second}).Send(context.Background(), ChannelWecom, richSampleMessage()); !res.OK {
		t.Fatalf("result: %+v", res)
	}
	txt, _ := got["text"].(map[string]any)
	content, _ := txt["content"].(string)
	for _, want := range []string{"💾 磁盘容量超阈值 · 官网", "👤 节点: 官网", "🚨 状态: 严重", "📮 来源: falconPulse"} {
		if !strings.Contains(content, want) {
			t.Fatalf("群机器人正文缺少 %q:\n%s", want, content)
		}
	}
}
