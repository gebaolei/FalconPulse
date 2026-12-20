package notify

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// 通知内容统一按「青龙面板」那种风格排版：标题一行、一行一个字段、字段前带语义 emoji、
// 空行分组。这样不依赖各平台的富文本能力，在微信 / 企业微信 / 飞书 / Telegram 里都能一眼看清；
// 支持 markdown / 图文卡片的通道再在这个结构上叠一层格式。

// 企业微信应用消息的三种排版。微信端（微信插件 / 微工作台）只渲染 text 与图文卡片，
// markdown 会显示成“暂不支持此消息类型，请在企业微信中查看”。
const (
	FormatText     = "text"     // 逐行文本 + emoji：微信、企业微信都能看
	FormatMarkdown = "markdown" // 引用块 + 颜色：只有企业微信 App 能看到格式
	FormatNews     = "news"     // 图文卡片：企业微信与微信都能看，整卡可点
)

// kindLabels 与前端 web/src/display.ts 的 KIND_LABELS 保持一致
var kindLabels = map[string]string{
	"offline": "节点心跳断开（离线）",
	"recover": "节点恢复上线",
	"cpu":     "CPU 超阈值",
	"mem":     "内存超阈值",
	"disk":    "磁盘容量超阈值",
	"load":    "系统负载超阈值",
	"net":     "网络异常",
	"notify":  "通知渠道推送失败",
	"agent":   "Agent 版本升级",
	"test":    "告警通道测试",
}

// kindEmojis 按事件类型给一个图标，比一律红圈更好认
var kindEmojis = map[string]string{
	"offline": "📡",
	"recover": "✅",
	"cpu":     "🔥",
	"mem":     "🧠",
	"disk":    "💾",
	"load":    "⚖️",
	"net":     "🌐",
	"notify":  "🔔",
	"agent":   "🤖",
	"test":    "🧪",
}

func kindEmoji(kind string) string {
	if e, ok := kindEmojis[strings.TrimSpace(kind)]; ok {
		return e
	}
	return "📌"
}

// kindLabel 把事件 kind 翻成中文标题
func kindLabel(kind string) string {
	if s, ok := kindLabels[strings.TrimSpace(kind)]; ok {
		return s
	}
	if kind == "" {
		return "告警事件"
	}
	return strings.ToUpper(kind)
}

// severityText 状态行的中文描述
func severityText(severity, kind string) string {
	if strings.EqualFold(strings.TrimSpace(kind), "recover") {
		return "已恢复"
	}
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "critical":
		return "严重"
	case "warning":
		return "警告"
	case "info":
		return "提示"
	}
	return "提示"
}

// markdownColor 企业微信 markdown 只有 info（绿）/ warning（橙红）/ comment（灰）三种颜色
func markdownColor(severity, kind string) string {
	if strings.EqualFold(strings.TrimSpace(kind), "recover") {
		return "info"
	}
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "critical", "warning":
		return "warning"
	}
	return "comment"
}

// levelMark 兼容旧调用：返回（标题 emoji, markdown 颜色）
func levelMark(severity, kind string) (emoji, color string) {
	return kindEmoji(kind), markdownColor(severity, kind)
}

// eventTime 事件时间；没带 CreatedAt 时用当前时间（发送测试的路径）
func eventTime(msg Message) string {
	ts := msg.CreatedAt
	if ts <= 0 {
		ts = time.Now().Unix()
	}
	return time.Unix(ts, 0).Format("2006-01-02 15:04:05")
}

// panelLink 拼面板链接；系统设置里没填外链前缀就返回空（消息里不带链接行）
func panelLink(cfg Config, msg Message) string {
	base := strings.TrimRight(strings.TrimSpace(cfg.PanelURL), "/")
	if base == "" {
		return ""
	}
	if msg.NodeID > 0 {
		return fmt.Sprintf("%s/nodes/%d", base, msg.NodeID)
	}
	return base + "/"
}

// alertTitle 标题行：emoji + 事件类型（+ 节点名），和青龙那条通知的观感一致
func alertTitle(msg Message) string {
	title := fmt.Sprintf("%s %s", kindEmoji(msg.Kind), kindLabel(msg.Kind))
	if name := strings.TrimSpace(msg.NodeName); name != "" {
		title += " · " + name
	}
	return title
}

// detailBody 正文那一句；告警事件把内容放在 Body，兜底用 Title
func detailBody(msg Message) string {
	if body := strings.TrimSpace(msg.Body); body != "" {
		return body
	}
	return strings.TrimSpace(msg.Title)
}

// fieldLines 统一的字段行（每项已拼好「emoji 标签: 值」，中间夹一个空字符串做分组空行）。
// 所有排版（纯文本 / markdown / 图文卡片 / 飞书 post / Telegram HTML）都从这一份生成，
// 保证不管走哪条通道，字段和顺序都一样。
func fieldLines(cfg Config, msg Message) []string {
	lines := []string{}
	if name := strings.TrimSpace(msg.NodeName); name != "" {
		lines = append(lines, "👤 节点: "+name)
	}
	if body := detailBody(msg); body != "" {
		lines = append(lines, "📢 详情: "+body)
	}
	lines = append(lines, "🚨 状态: "+severityText(msg.Severity, msg.Kind))
	lines = append(lines, "")
	lines = append(lines, "🕐 时间: "+eventTime(msg))
	if link := panelLink(cfg, msg); link != "" {
		lines = append(lines, "🔗 面板: "+link)
	}
	// 飞书机器人配「自定义关键词」时正文必须含关键词，这里固定带上产品名
	lines = append(lines, "📮 来源: falconPulse")
	return lines
}

// plainText 逐行文本排版（关富文本时退回最早的一行式纯文本，保持老用户习惯）
func plainText(cfg Config, msg Message) string {
	if !cfg.RichText {
		if t := strings.TrimSpace(msg.Text); t != "" {
			return t
		}
	}
	var b strings.Builder
	b.WriteString(alertTitle(msg))
	b.WriteString("\n\n")
	b.WriteString(strings.Join(fieldLines(cfg, msg), "\n"))
	return b.String()
}

// normalizeFormat 把设置里的排版选项归一化：关富文本就走纯文本；
// 图文卡片的 url 是必填项，没配面板外链时退回 markdown。
func normalizeFormat(cfg Config) string {
	if !cfg.RichText {
		return FormatText
	}
	switch strings.ToLower(strings.TrimSpace(cfg.WecomAppFormat)) {
	case FormatText:
		return FormatText
	case FormatMarkdown:
		return FormatMarkdown
	case FormatNews:
		if cfg.PanelURL == "" {
			return FormatMarkdown
		}
		return FormatNews
	}
	return FormatText
}

// ConfigFormat 导出给 HTTP 层：回显当前配置下企业微信应用消息实际生效的排版
func ConfigFormat(cfg Config) string { return normalizeFormat(cfg) }

// truncateForBody 先把正文裁到给定预算，避免整串截断时把 markdown 标签切成半个
func truncateForBody(body string, budget int) string {
	if budget <= 0 || len(body) <= budget {
		return body
	}
	return truncateUTF8(body, budget) + "…"
}

// wecomMarkdown 企业微信 markdown：## 标题 + 引用块逐行字段（详情按级别上色）+ 面板链接。
// limit 传平台上限（应用消息 2048、群机器人 4096）。
func wecomMarkdown(cfg Config, msg Message, limit int) string {
	color := markdownColor(msg.Severity, msg.Kind)
	title := alertTitle(msg)
	detail := truncateForBody(detailBody(msg), limit-700)

	var b strings.Builder
	fmt.Fprintf(&b, "## %s\n", title)
	if name := strings.TrimSpace(msg.NodeName); name != "" {
		fmt.Fprintf(&b, "\n> 👤 节点: %s", name)
	}
	b.WriteString("\n")
	if detail != "" {
		fmt.Fprintf(&b, "> 📢 详情: <font color=\"%s\">%s</font>\n", color, detail)
	}
	fmt.Fprintf(&b, "> 🚨 状态: <font color=\"%s\">%s</font>\n>\n", color, severityText(msg.Severity, msg.Kind))
	fmt.Fprintf(&b, "> 🕐 时间: %s\n", eventTime(msg))
	if link := panelLink(cfg, msg); link != "" {
		fmt.Fprintf(&b, "> 🔗 面板: [打开监控面板](%s)\n", link)
	}
	fmt.Fprintf(&b, "> 📮 来源: falconPulse")
	return truncateUTF8(b.String(), limit)
}

// wecomAppNews 图文卡片：title 承载级别与节点，description 就是那份逐行字段。
// 平台限制：title ≤128 字节、description ≤512 字节、url 必填。
func wecomAppNews(cfg Config, msg Message) map[string]any {
	descLines := []string{}
	for _, l := range fieldLines(cfg, msg) {
		if l == "" {
			continue // 图文卡片的 description 里空行不渲染，去掉省字节
		}
		// 面板链接已经由 url 承载，description 里那行太长，换成短提示
		if strings.HasPrefix(l, "🔗 面板: ") {
			descLines = append(descLines, "🔗 面板: 点卡片查看详情")
			continue
		}
		descLines = append(descLines, l)
	}
	return map[string]any{
		"msgtype": FormatNews,
		"news": map[string]any{
			"articles": []map[string]string{{
				"title":       truncateUTF8(alertTitle(msg), 120),
				"description": truncateUTF8(strings.Join(descLines, "\n"), 500),
				"url":         panelLink(cfg, msg),
			}},
		},
	}
}

// feishuPost 飞书富文本 post：title 承载级别，content 每行一个 text 段，最后一行是可点链接。
// 飞书富文本没有颜色能力，所以级别靠 emoji 表达。
func feishuPost(cfg Config, msg Message) map[string]any {
	lines := [][]map[string]string{}
	for _, l := range fieldLines(cfg, msg) {
		if l == "" {
			continue // 空段落平台可能拒，post 本身就是逐行渲染
		}
		if strings.HasPrefix(l, "🔗 面板: ") {
			continue // 链接单独用 a 标签发
		}
		lines = append(lines, []map[string]string{{"tag": "text", "text": truncateUTF8(l, 600)}})
	}
	if link := panelLink(cfg, msg); link != "" {
		lines = append(lines, []map[string]string{{"tag": "a", "text": "🔗 打开监控面板", "href": link}})
	}
	return map[string]any{
		"msg_type": "post",
		"content": map[string]any{
			"post": map[string]any{
				"zh_cn": map[string]any{
					"title":   truncateUTF8(alertTitle(msg), 128),
					"content": lines,
				},
			},
		},
	}
}

// telegramHTML Telegram 用 HTML 排版：加粗标题 + 逐行字段 + 可点链接。
// HTML 只需转义三个字符，比 MarkdownV2 的满屏反斜杠稳。
func telegramHTML(cfg Config, msg Message) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<b>%s</b>\n", htmlEscape(alertTitle(msg)))
	for _, l := range fieldLines(cfg, msg) {
		switch {
		case l == "":
			b.WriteString("\n")
		case strings.HasPrefix(l, "🔗 面板: "):
			fmt.Fprintf(&b, "<a href=\"%s\">🔗 打开监控面板</a>", panelLink(cfg, msg))
		default:
			fmt.Fprintf(&b, "%s\n", htmlEscape(truncateUTF8(l, 600)))
		}
	}
	return truncateUTF8(b.String(), 3900) // Telegram 文本上限 4096，留出标签余量
}

// htmlEscape Telegram HTML 只需要转义三个字符，其它字符原样即可
func htmlEscape(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return s
}

// nodeIDStr 供日志与测试断言用
func nodeIDStr(id int64) string { return strconv.FormatInt(id, 10) }
