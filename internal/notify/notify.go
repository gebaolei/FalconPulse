// Package notify 负责把告警文本投递到各聊天平台机器人 / 通用 Webhook。
//
// 关键点：飞书与企业微信即使业务失败也返回 HTTP 200，错误藏在响应体里
// （飞书 code / msg，企业微信 errcode / errmsg，Telegram ok / error_code），
// 因此这里统一解析响应体，把 code 与可读原因回传给调用方。
package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"falconpulse/internal/protocol"
)

// 支持的渠道标识（同时也是 /api/notify/test 的 channel 取值）
const (
	ChannelFeishu   = "feishu"
	ChannelWecom    = "wecom"
	ChannelWecomApp = "wecom_app"
	ChannelWebhook  = "webhook"
	ChannelTelegram = "telegram"
)

// maxWecomTextBytes 企业微信 text.content 上限 2048 字节，留出余量避免踩边界
const maxWecomTextBytes = 1800

// maxWecomMarkdownBytes 企业微信应用消息 markdown.content 同样限 2048 字节（群机器人是 4096）
const maxWecomMarkdownBytes = 1900

// 对外 API 域名（单测可把 Config 里的 *APIBase 指向本地假服务）
const (
	defaultWecomAPIBase    = "https://qyapi.weixin.qq.com"
	defaultTelegramAPIBase = "https://api.telegram.org"
)

// Config 各渠道的连接参数，空字符串表示该渠道未配置
type Config struct {
	FeishuWebhook string
	FeishuSecret  string // 飞书「签名校验」密钥，未开启加签时留空
	WecomWebhook  string

	// 企业微信自建应用消息（gettoken + message/send）
	WecomAppCorpID     string
	WecomAppCorpSecret string
	WecomAppAgentID    string
	WecomAppToUser     string // userid 列表（| 分隔）或 @all

	WebhookURL string
	TGBotToken string
	TGChatID   string

	// 富文本排版：企业微信应用消息走 markdown、飞书走富文本 post、Telegram 走 HTML。
	// 关掉就全部退回纯文本（微信端/微工作台看不到 markdown 的团队可以关）。
	RichText bool
	// WecomAppFormat 企业微信应用消息类型：text / markdown / news（图文，微信端也能看）；
	// 空值按 news 处理（没配面板外链时自动退回 markdown）
	WecomAppFormat string
	// PanelURL 面板外链前缀（如 https://example.com/pulse），非空时消息末尾带可点链接
	PanelURL string

	WecomAPIBase    string // 默认 https://qyapi.weixin.qq.com
	TelegramAPIBase string // 默认 https://api.telegram.org
}

// withDefaults 补齐未显式指定时的 API 域名与默认接收人
func withDefaults(cfg Config) Config {
	if cfg.WecomAPIBase == "" {
		cfg.WecomAPIBase = defaultWecomAPIBase
	}
	if cfg.TelegramAPIBase == "" {
		cfg.TelegramAPIBase = defaultTelegramAPIBase
	}
	if cfg.WecomAppToUser == "" {
		cfg.WecomAppToUser = "@all"
	}
	cfg.PanelURL = strings.TrimRight(strings.TrimSpace(cfg.PanelURL), "/")
	return cfg
}

// FromSettings 从系统设置构造渠道配置
func FromSettings(s protocol.SystemSettings) Config {
	return Config{
		FeishuWebhook:      strings.TrimSpace(s.FeishuWebhook),
		FeishuSecret:       strings.TrimSpace(s.FeishuSecret),
		WecomWebhook:       strings.TrimSpace(s.WecomWebhook),
		WecomAppCorpID:     strings.TrimSpace(s.WecomAppCorpID),
		WecomAppCorpSecret: strings.TrimSpace(s.WecomAppCorpSecret),
		WecomAppAgentID:    strings.TrimSpace(s.WecomAppAgentID),
		WecomAppToUser:     strings.TrimSpace(s.WecomAppToUser),
		WebhookURL:         strings.TrimSpace(s.WebhookURL),
		TGBotToken:         strings.TrimSpace(s.TGBotToken),
		TGChatID:           strings.TrimSpace(s.TGChatID),
		RichText:           s.NotifyRichText,
		WecomAppFormat:     strings.ToLower(strings.TrimSpace(s.WecomAppFormat)),
		PanelURL:           strings.TrimSpace(s.NotifyPanelURL),
	}
}

// Enabled 判断某渠道是否已配置到可发送的程度
func (c Config) Enabled(channel string) bool {
	switch channel {
	case ChannelFeishu:
		return c.FeishuWebhook != ""
	case ChannelWecom:
		return c.WecomWebhook != ""
	case ChannelWecomApp:
		return c.WecomAppCorpID != "" && c.WecomAppCorpSecret != "" && c.WecomAppAgentID != ""
	case ChannelWebhook:
		return c.WebhookURL != ""
	case ChannelTelegram:
		return c.TGBotToken != "" && c.TGChatID != ""
	}
	return false
}

// Channels 返回已启用的渠道（顺序固定，便于展示与测试）
func (c Config) Channels() []string {
	out := []string{}
	for _, ch := range []string{ChannelFeishu, ChannelWecom, ChannelWecomApp, ChannelWebhook, ChannelTelegram} {
		if c.Enabled(ch) {
			out = append(out, ch)
		}
	}
	return out
}

// Message 一条待推送的告警文本；IM 渠道直接用 Text，通用 Webhook 额外拿到结构化字段
type Message struct {
	Title     string `json:"title"`
	Text      string `json:"text"`
	Body      string `json:"body"`
	NodeName  string `json:"node_name,omitempty"`
	NodeID    int64  `json:"node_id,omitempty"` // 有节点就能拼出详情页链接
	Kind      string `json:"kind,omitempty"`
	Severity  string `json:"severity,omitempty"`
	CreatedAt int64  `json:"created_at,omitempty"`
}

// Result 单个渠道的发送结果
type Result struct {
	Channel string `json:"channel"`
	OK      bool   `json:"ok"`
	Code    string `json:"code,omitempty"`
	Detail  string `json:"detail"`
}

// Sender 持有配置与 HTTP 客户端
type Sender struct {
	cfg    Config
	client *http.Client
}

// New 构造默认发送器（8s 超时，跨境弱网下不至于卡住告警循环）
func New(cfg Config) *Sender {
	return &Sender{cfg: withDefaults(cfg), client: &http.Client{Timeout: 8 * time.Second}}
}

// NewWithClient 注入自定义 HTTP 客户端（单元测试用）
func NewWithClient(cfg Config, client *http.Client) *Sender {
	return &Sender{cfg: withDefaults(cfg), client: client}
}

// Configured 返回当前已启用的渠道
func (s *Sender) Configured() []string { return s.cfg.Channels() }

// SendAll 向所有已启用渠道逐个发送，返回每个渠道的结果（不因单个渠道失败中断）
func (s *Sender) SendAll(ctx context.Context, msg Message) []Result {
	results := make([]Result, 0, 4)
	for _, ch := range s.cfg.Channels() {
		results = append(results, s.Send(ctx, ch, msg))
	}
	return results
}

// Send 向指定渠道发送告警；富文本失败会自动退回纯文本
func (s *Sender) Send(ctx context.Context, channel string, msg Message) Result {
	switch channel {
	case ChannelFeishu:
		return s.sendFeishu(ctx, msg)
	case ChannelWecom:
		return s.sendWecom(ctx, plainText(s.cfg, msg))
	case ChannelWecomApp:
		return s.sendWecomApp(ctx, msg)
	case ChannelWebhook:
		return s.sendWebhook(ctx, msg)
	case ChannelTelegram:
		return s.sendTelegram(ctx, msg)
	default:
		return Result{Channel: channel, Detail: "未知渠道：" + channel}
	}
}

// FeishuSign 飞书自定义机器人加签：Base64(HMAC-SHA256(key = ts + "\n" + secret, msg = ""))
func FeishuSign(timestamp, secret string) string {
	mac := hmac.New(sha256.New, []byte(timestamp+"\n"+secret))
	mac.Write([]byte(""))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// shouldFallback 只有拿到平台业务错误码时才退回纯文本重发；
// 传输层错误（超时、连接断）可能已经送达，重发会造成重复告警。
func shouldFallback(res Result) bool { return !res.OK && res.Code != "" }

// fallbackNote 组合富文本与纯文本两次尝试的结果说明
func fallbackNote(rich, plain Result) string {
	if plain.OK {
		return fmt.Sprintf("已送达（富文本被拒 %s，已退回纯文本）", rich.Code)
	}
	return fmt.Sprintf("%s（富文本也失败 %s：%s）", plain.Detail, rich.Code, rich.Detail)
}

func feishuTextPayload(text string) map[string]any {
	return map[string]any{"msg_type": "text", "content": map[string]string{"text": text}}
}

// sendFeishu 富文本用 post（title + 多行 text + 链接）；被平台拒绝时退回 text
func (s *Sender) sendFeishu(ctx context.Context, msg Message) Result {
	if s.cfg.FeishuWebhook == "" {
		return Result{Channel: ChannelFeishu, Detail: "未配置飞书 Webhook"}
	}
	if s.cfg.RichText {
		rich := s.postFeishu(ctx, feishuPost(s.cfg, msg))
		if rich.OK || !shouldFallback(rich) {
			return rich
		}
		plain := s.postFeishu(ctx, feishuTextPayload(plainText(s.cfg, msg)))
		plain.Detail = fallbackNote(rich, plain)
		return plain
	}
	return s.postFeishu(ctx, feishuTextPayload(msg.Text))
}

func (s *Sender) postFeishu(ctx context.Context, payload map[string]any) Result {
	res := Result{Channel: ChannelFeishu}
	if s.cfg.FeishuSecret != "" {
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		payload["timestamp"] = ts
		payload["sign"] = FeishuSign(ts, s.cfg.FeishuSecret)
	}
	fields, status, err := s.postJSON(ctx, s.cfg.FeishuWebhook, payload)
	if err != nil {
		res.Detail = err.Error()
		return res
	}
	// 新版返回 {"code":0,"msg":"success"}，旧版返回 {"StatusCode":0,"StatusMessage":"success"}
	if code, ok := numField(fields, "code"); ok && code != 0 {
		res.Code = itoa(code)
		res.Detail = describe(ChannelFeishu, res.Code, strField(fields, "msg", "StatusMessage"), status)
		return res
	}
	if code, ok := numField(fields, "StatusCode"); ok && code != 0 {
		res.Code = itoa(code)
		res.Detail = describe(ChannelFeishu, res.Code, strField(fields, "StatusMessage", "msg"), status)
		return res
	}
	res.OK = true
	res.Detail = "已送达"
	return res
}

func (s *Sender) sendWecom(ctx context.Context, text string) Result {
	res := Result{Channel: ChannelWecom}
	if s.cfg.WecomWebhook == "" {
		res.Detail = "未配置企业微信 Webhook"
		return res
	}
	payload := map[string]any{
		"msgtype": "text",
		"text":    map[string]string{"content": truncateUTF8(text, maxWecomTextBytes)},
	}
	fields, status, err := s.postJSON(ctx, s.cfg.WecomWebhook, payload)
	if err != nil {
		res.Detail = err.Error()
		return res
	}
	if code, ok := numField(fields, "errcode"); ok && code != 0 {
		res.Code = itoa(code)
		res.Detail = describe(ChannelWecom, res.Code, strField(fields, "errmsg", "error"), status)
		return res
	}
	res.OK = true
	res.Detail = "已送达"
	return res
}

// sendWebhook 保留原有的多字段合并报文，兼容自建接收端与未单独配置的 IM 机器人
// --- 企业微信自建应用消息：cgi-bin/gettoken 换 access_token，再走 cgi-bin/message/send ---

// wecomTokenEntry access_token 有效期 7200s，频繁 gettoken 会被限流，因此进程内缓存并提前 5 分钟过期
type wecomTokenEntry struct {
	token    string
	expireAt int64
}

var (
	wecomTokenMu    sync.Mutex
	wecomTokenCache = map[string]wecomTokenEntry{}
)

// ClearWecomTokenCache 清空 access_token 缓存（改配置后或单测隔离时调用）
func ClearWecomTokenCache() {
	wecomTokenMu.Lock()
	wecomTokenCache = map[string]wecomTokenEntry{}
	wecomTokenMu.Unlock()
}

// isWecomTokenError 这些错误码说明 access_token 不可用，刷新一份重试一次即可
func isWecomTokenError(code string) bool {
	switch code {
	case "40001", "40014", "41004", "42001":
		return true
	}
	return false
}

// gettokenHint gettoken 阶段的 40001 / 40013 其实是凭证本身不对，不能套用 message/send 的提示
func gettokenHint(code string) string {
	switch code {
	case "40001", "40013", "41004":
		return "企业 ID（corpid）或应用 Secret 不正确，请到管理后台重新复制"
	case "60020", "40018":
		return "服务器 IP 不在「企业可信 IP」白名单内"
	case "45009":
		return "gettoken 调用过于频繁（access_token 应缓存复用）"
	}
	return hintFor(ChannelWecomApp, code)
}

// wecomAccessToken 用企业 ID + 应用 Secret 换取 access_token；force 为真时忽略缓存重新获取
func (s *Sender) wecomAccessToken(ctx context.Context, force bool) (string, error) {
	key := s.cfg.WecomAPIBase + "\x00" + s.cfg.WecomAppCorpID + "\x00" + s.cfg.WecomAppCorpSecret
	now := time.Now().Unix()
	if !force {
		wecomTokenMu.Lock()
		entry, ok := wecomTokenCache[key]
		wecomTokenMu.Unlock()
		if ok && entry.token != "" && now < entry.expireAt {
			return entry.token, nil
		}
	}

	q := url.Values{}
	q.Set("corpid", s.cfg.WecomAppCorpID)
	q.Set("corpsecret", s.cfg.WecomAppCorpSecret)
	endpoint := strings.TrimRight(s.cfg.WecomAPIBase, "/") + "/cgi-bin/gettoken?" + q.Encode()
	fields, _, err := s.getJSON(ctx, endpoint)
	if err != nil {
		return "", fmt.Errorf("获取 access_token 失败：%v", err)
	}
	if code, ok := numField(fields, "errcode"); ok && code != 0 {
		code := itoa(code)
		return "", fmt.Errorf("获取 access_token 失败：%s %s — %s", ChannelName(ChannelWecomApp), code,
			strings.TrimSpace(fmt.Sprintf("%s — %s", strField(fields, "errmsg"), gettokenHint(code))))
	}
	token := strField(fields, "access_token")
	if token == "" {
		return "", fmt.Errorf("获取 access_token 失败：响应里没有 access_token（请核对企业 ID 与应用 Secret）")
	}

	ttl := int64(7200)
	if v, ok := numField(fields, "expires_in"); ok && v > 600 {
		ttl = v
	}
	wecomTokenMu.Lock()
	wecomTokenCache[key] = wecomTokenEntry{token: token, expireAt: now + ttl - 300}
	wecomTokenMu.Unlock()
	return token, nil
}

// WecomAppFormat 返回企业微信应用消息当前生效的排版（给发送测试回显用）
func (s *Sender) WecomAppFormat() string { return normalizeFormat(s.cfg) }

// sendWecomApp 排版可选：text / markdown / news（图文，微信端也能看）。
// 微信客户端（微工作台）只渲染 text 与图文卡片，markdown 会显示“暂不支持此消息类型”。
func (s *Sender) sendWecomApp(ctx context.Context, msg Message) Result {
	if !s.cfg.Enabled(ChannelWecomApp) {
		return Result{Channel: ChannelWecomApp, Detail: "未配置企业微信应用消息（企业 ID / 应用 Secret / AgentId 缺一不可）"}
	}
	agentID, err := strconv.ParseInt(s.cfg.WecomAppAgentID, 10, 64)
	if err != nil {
		return Result{Channel: ChannelWecomApp, Detail: fmt.Sprintf("AgentId 必须是数字，当前为 %q", s.cfg.WecomAppAgentID)}
	}
	toUser := s.cfg.WecomAppToUser
	if toUser == "" {
		toUser = "@all"
	}
	if format := normalizeFormat(s.cfg); format != FormatText {
		payload := wecomAppNews(s.cfg, msg)
		if format == FormatMarkdown {
			payload = wecomMarkdownPayload(wecomMarkdown(s.cfg, msg, maxWecomMarkdownBytes))
		}
		rich := s.postWecomApp(ctx, agentID, toUser, payload)
		if rich.OK || !shouldFallback(rich) {
			return rich
		}
		plain := s.postWecomApp(ctx, agentID, toUser, wecomAppTextPayload(plainText(s.cfg, msg), maxWecomTextBytes))
		plain.Detail = fallbackNote(rich, plain)
		return plain
	}
	return s.postWecomApp(ctx, agentID, toUser, wecomAppTextPayload(plainText(s.cfg, msg), maxWecomTextBytes))
}

func wecomAppTextPayload(text string, limit int) map[string]any {
	return map[string]any{"msgtype": "text", "text": map[string]string{"content": truncateUTF8(text, limit)}}
}

func wecomMarkdownPayload(md string) map[string]any {
	return map[string]any{"msgtype": "markdown", "markdown": map[string]string{"content": md}}
}

func (s *Sender) postWecomApp(ctx context.Context, agentID int64, toUser string, payload map[string]any) Result {
	res := Result{Channel: ChannelWecomApp}
	payload["touser"] = toUser
	payload["agentid"] = agentID

	post := func(force bool) (map[string]any, int, error) {
		token, err := s.wecomAccessToken(ctx, force)
		if err != nil {
			return nil, 0, err
		}
		q := url.Values{"access_token": []string{token}}
		endpoint := strings.TrimRight(s.cfg.WecomAPIBase, "/") + "/cgi-bin/message/send?" + q.Encode()
		return s.postJSON(ctx, endpoint, payload)
	}

	fields, status, err := post(false)
	if err != nil {
		res.Detail = err.Error()
		return res
	}
	// token 失效就强制刷一份重试一次
	if code, ok := numField(fields, "errcode"); ok && isWecomTokenError(itoa(code)) {
		ClearWecomTokenCache()
		fields, status, err = post(true)
		if err != nil {
			res.Detail = err.Error()
			return res
		}
	}
	if code, ok := numField(fields, "errcode"); ok && code != 0 {
		res.Code = itoa(code)
		res.Detail = describe(ChannelWecomApp, res.Code, strField(fields, "errmsg"), status)
		return res
	}
	res.OK = true
	res.Detail = "已送达"
	if invalid := strField(fields, "invaliduser"); invalid != "" {
		res.Detail = fmt.Sprintf("已送达，但这些成员收不到（userid 不存在或不在应用可见范围内）：%s", invalid)
	}
	return res
}

func (s *Sender) sendWebhook(ctx context.Context, msg Message) Result {
	res := Result{Channel: ChannelWebhook}
	if s.cfg.WebhookURL == "" {
		res.Detail = "未配置通用 Webhook"
		return res
	}
	// IM 机器人兼容字段用逐行排版，粘到只吃 text 的地方也能看清
	text := plainText(s.cfg, msg)
	payload := map[string]any{
		"title":      msg.Title,
		"message":    msg.Body,
		"node_name":  msg.NodeName,
		"kind":       msg.Kind,
		"severity":   msg.Severity,
		"created_at": msg.CreatedAt,
		// 以下为 IM 机器人常见报文字段，便于把通用地址直接指向钉钉等机器人
		"msg_type": "text",
		"msgtype":  "text",
		"content":  map[string]string{"text": text},
		"text":     map[string]string{"content": text},
	}
	fields, status, err := s.postJSON(ctx, s.cfg.WebhookURL, payload)
	if err != nil {
		res.Detail = err.Error()
		return res
	}
	// 通用接收端若按 IM 格式应答，同样解析业务码，避免「HTTP 200 但其实失败」
	for _, k := range []string{"errcode", "code"} {
		if code, ok := numField(fields, k); ok && code != 0 {
			res.Code = itoa(code)
			res.Detail = describe(ChannelWebhook, res.Code, strField(fields, "errmsg", "msg", "message"), status)
			return res
		}
	}
	res.OK = true
	res.Detail = "已送达"
	return res
}

// sendTelegram 富文本用 HTML（只需转义三个字符，MarkdownV2 转义太多容易错）；
// 排版被平台拒（bad entities）时退回纯文本。
func (s *Sender) sendTelegram(ctx context.Context, msg Message) Result {
	if s.cfg.TGBotToken == "" || s.cfg.TGChatID == "" {
		return Result{Channel: ChannelTelegram, Detail: "未配置 Telegram Bot Token / Chat ID"}
	}
	if s.cfg.RichText {
		rich := s.postTelegram(ctx, telegramHTML(s.cfg, msg), "HTML")
		if rich.OK || !shouldFallback(rich) {
			return rich
		}
		plain := s.postTelegram(ctx, plainText(s.cfg, msg), "")
		plain.Detail = fallbackNote(rich, plain)
		return plain
	}
	return s.postTelegram(ctx, plainText(s.cfg, msg), "")
}

func (s *Sender) postTelegram(ctx context.Context, text, parseMode string) Result {
	res := Result{Channel: ChannelTelegram}
	endpoint := fmt.Sprintf("%s/bot%s/sendMessage", strings.TrimRight(s.cfg.TelegramAPIBase, "/"), s.cfg.TGBotToken)
	form := url.Values{}
	form.Set("chat_id", s.cfg.TGChatID)
	form.Set("text", text)
	if parseMode != "" {
		form.Set("parse_mode", parseMode)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		res.Detail = "请求构造失败：" + err.Error()
		return res
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	fields, status, err := s.do(req, "Telegram")
	if err != nil {
		res.Detail = err.Error()
		return res
	}
	if ok, exists := boolField(fields, "ok"); exists && !ok {
		if code, hasCode := numField(fields, "error_code"); hasCode {
			res.Code = itoa(code)
		}
		res.Detail = describe(ChannelTelegram, res.Code, strField(fields, "description", "error"), status)
		return res
	}
	res.OK = true
	res.Detail = "已送达"
	return res
}

// postJSON 发送 JSON 报文并解析响应体
func (s *Sender) postJSON(ctx context.Context, endpoint string, payload any) (map[string]any, int, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, fmt.Errorf("序列化失败：%w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return nil, 0, fmt.Errorf("请求构造失败：%w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	return s.do(req, endpointLabel(endpoint))
}

// getJSON 发送 GET 请求并解析响应体（企业微信 gettoken 用）
func (s *Sender) getJSON(ctx context.Context, endpoint string) (map[string]any, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("请求构造失败：%w", err)
	}
	return s.do(req, endpointLabel(endpoint))
}

// do 执行请求：非 2xx 直接报错，2xx 则把响应体解析成 map（解析失败返回空 map）
func (s *Sender) do(req *http.Request, label string) (map[string]any, int, error) {
	u, err := url.Parse(req.URL.String())
	if err != nil {
		return nil, 0, fmt.Errorf("地址非法：%w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, 0, fmt.Errorf("只支持 http/https 地址，当前为 %q", u.Scheme)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("%s 请求失败：%v", label, err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	snippet := strings.TrimSpace(string(raw))
	if len(snippet) > 300 {
		snippet = snippet[:300] + "…"
	}
	if resp.StatusCode >= 400 {
		return nil, resp.StatusCode, fmt.Errorf("%s 返回 HTTP %d：%s", label, resp.StatusCode, snippet)
	}

	fields := map[string]any{}
	if snippet != "" {
		if err := json.Unmarshal([]byte(snippet), &fields); err != nil {
			// 非 JSON 响应（例如自建服务只回 "ok"）：按 HTTP 状态判定成功
			fields = map[string]any{"_raw": snippet}
		}
	}
	return fields, resp.StatusCode, nil
}

func endpointLabel(endpoint string) string {
	if u, err := url.Parse(endpoint); err == nil && u.Host != "" {
		return u.Host
	}
	return "Webhook"
}

// describe 组装「渠道 错误码 原文 — 中文提示」形式的原因说明
func describe(channel, code, raw string, status int) string {
	name := ChannelName(channel)
	raw = strings.TrimSpace(raw)
	hint := hintFor(channel, code)
	parts := []string{}
	if code != "" {
		parts = append(parts, fmt.Sprintf("%s %s", name, code))
	} else {
		parts = append(parts, fmt.Sprintf("%s HTTP %d", name, status))
	}
	if raw != "" && !strings.Contains(strings.ToLower(raw), strings.ToLower(hint)) {
		parts = append(parts, raw)
	}
	if hint != "" {
		parts = append(parts, hint)
	}
	return strings.Join(parts, " — ")
}

// hintFor 把常见错误码翻译成可操作的中文提示
func hintFor(channel, code string) string {
	switch channel {
	case ChannelFeishu:
		switch code {
		case "9499":
			return "请求体格式被拒（请确认消息类型与 content 结构）"
		case "19002", "19021":
			return "签名或参数不对：机器人安全设置为「签名校验」时必须填写签名密钥，且服务器时间误差需在 1 小时内"
		case "19022":
			return "服务器公网 IP 不在机器人白名单内"
		case "19024":
			return "消息未命中机器人关键词：把关键词设为 falconPulse，或改用其他安全设置"
		case "11232":
			return "触发限流：飞书自定义机器人为 100 次/分钟、5 次/秒"
		}
	case ChannelWecom:
		switch code {
		case "45009":
			return "超出频率限制：每个群机器人 20 条/分钟"
		case "93000", "40058", "93001":
			return "webhook key 无效，请重新复制群机器人 Webhook 地址"
		case "40008":
			return "消息内容为空"
		}
	case ChannelWecomApp:
		switch code {
		case "60020", "40018", "60011":
			return "服务器 IP 不可信：管理后台 → 应用详情 → 「企业可信 IP」里加入服务器公网 IP（配完约 1 分钟生效）"
		case "81013":
			return "接收人全部无效：确认 userid 存在且在应用可见范围内，或先用 @all 验证"
		case "40013":
			return "企业 ID（corpid）无效"
		case "40001", "40014", "41004", "42001":
			return "access_token 不合法（会自动重新获取重试，反复出现请核对企业 ID 与应用 Secret）"
		case "45009":
			return "接口调用超出频率限制"
		}
	case ChannelTelegram:
		switch code {
		case "401":
			return "Bot Token 无效"
		case "403":
			return "机器人未加入该会话 / Chat ID 不对"
		case "404":
			return "Chat ID 不存在"
		}
	case ChannelWebhook:
		return ""
	}
	return ""
}

// ChannelName 返回渠道中文名（日志与界面共用）
func ChannelName(channel string) string {
	switch channel {
	case ChannelFeishu:
		return "飞书"
	case ChannelWecom:
		return "企业微信"
	case ChannelWecomApp:
		return "企业微信应用"
	case ChannelWebhook:
		return "通用 Webhook"
	case ChannelTelegram:
		return "Telegram"
	}
	return channel
}

func numField(fields map[string]any, keys ...string) (int64, bool) {
	for _, k := range keys {
		v, ok := fields[k]
		if !ok {
			continue
		}
		switch t := v.(type) {
		case float64:
			return int64(t), true
		case int64:
			return t, true
		case string:
			if n, err := strconv.ParseInt(strings.TrimSpace(t), 10, 64); err == nil {
				return n, true
			}
			if t != "" {
				return -1, true
			}
		}
	}
	return 0, false
}

func boolField(fields map[string]any, key string) (bool, bool) {
	v, ok := fields[key]
	if !ok {
		return false, false
	}
	b, ok := v.(bool)
	return b, ok
}

func strField(fields map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := fields[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// truncateUTF8 按字节上限截断且不切断多字节字符
func truncateUTF8(s string, maxBytes int) string {
	b := []byte(s)
	if maxBytes <= 0 || len(b) <= maxBytes {
		return s
	}
	cut := maxBytes - 3
	for cut > 0 && !utf8.RuneStart(b[cut]) {
		cut--
	}
	if cut <= 0 {
		return s[:maxBytes]
	}
	return string(b[:cut]) + "..."
}
