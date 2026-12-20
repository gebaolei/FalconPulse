package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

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
