package notify

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// 各 IM 的富文本能力差别很大，这里集中做「一份数据 → 多种排版」：
//   - 企业微信应用消息：markdown（官方子集，≤2048 字节；不支持 @ 人，微信端不渲染）
//   - 飞书自定义机器人：富文本 post（title + 多行 text + a 链接，无颜色）
//   - Telegram：HTML（<b>/<i>/<a>，需要转义）
// 企业微信群机器人继续用纯 text：那条通道常用来 @ 人，而 markdown 里 @ 不生效。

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

// levelMark 决定标题前的 emoji 与企业微信 markdown 的字体色。
// 企业微信 markdown 只有 info（绿）/ warning（橙红）/ comment（灰）三种颜色可用。
func levelMark(severity, kind string) (emoji, color string) {
	sev := strings.ToLower(strings.TrimSpace(severity))
	if strings.EqualFold(strings.TrimSpace(kind), "recover") {
		return "✅", "info"
	}
	switch sev {
	case "critical":
		return "🔴", "warning"
	case "warning":
		return "🟠", "warning"
	case "info":
		if strings.Contains(strings.ToLower(kind), "offline") {
			return "⚠️", "warning"
		}
		return "ℹ️", "comment"
	}
	return "ℹ️", "comment"
}

// eventTime 事件时间；没带 CreatedAt 时用当前时间（发送测试的路径）
func eventTime(msg Message) string {
	ts := msg.CreatedAt
	if ts <= 0 {
		ts = time.Now().Unix()
	}
	return time.Unix(ts, 0).Format("2006-01-02 15:04:05")
}

// footer 保留 falconPulse 字样：飞书机器人配「自定义关键词」时，正文必须包含它，否则 19024
func footer(msg Message) string {
	return fmt.Sprintf("%s · falconPulse", eventTime(msg))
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

// truncateForBody 先把正文裁到给定预算，避免整串截断时把 markdown 标签切成半个
func truncateForBody(body string, budget int) string {
	if budget <= 0 || len(body) <= budget {
		return body
	}
	return truncateUTF8(body, budget) + "…"
}

// wecomMarkdown 企业微信 markdown：## 标题 + 引用块逐行字段 + 底部可点链接。
// limit 传平台上限（应用消息 2048、群机器人 4096），内部按包裹标签的开销预留空间。
func wecomMarkdown(cfg Config, msg Message, limit int) string {
	emoji, color := levelMark(msg.Severity, msg.Kind)
	label := kindLabel(msg.Kind)
	link := panelLink(cfg, msg)

	body := strings.TrimSpace(msg.Body)
	if body == "" {
		body = strings.TrimSpace(msg.Title)
	}
	// 预留：标题行 + 节点行 + 时间行 + 链接行 + 颜色标签本身
	overhead := 180 + len(emoji) + len(label) + len(msg.NodeName) + len(link)
	if n := len(footer(msg)); n > overhead {
		overhead = n
	}
	body = truncateForBody(body, limit-overhead)

	var b strings.Builder
	fmt.Fprintf(&b, "## %s %s\n", emoji, label)
	if msg.NodeName != "" {
		fmt.Fprintf(&b, "> 节点：<font color=\"comment\">%s</font>\n", msg.NodeName)
	}
	if body != "" {
		fmt.Fprintf(&b, "> <font color=\"%s\">%s</font>\n", color, body)
	}
	fmt.Fprintf(&b, "> %s", footer(msg))
	if link != "" {
		fmt.Fprintf(&b, "\n[打开监控面板 →](%s)", link)
	}
	return truncateUTF8(b.String(), limit)
}

// feishuPost 飞书富文本 post：title 承载级别，content 每行一个 text 段，最后一行是可点链接
func feishuPost(cfg Config, msg Message) map[string]any {
	emoji, _ := levelMark(msg.Severity, msg.Kind)
	title := strings.TrimSpace(msg.Title)
	if title == "" || strings.HasPrefix(title, "[falconPulse]") {
		// Title 里带 [falconPulse][kind] node 这类纯文本前缀，富文本用中文标签更好读
		title = fmt.Sprintf("%s %s", emoji, kindLabel(msg.Kind))
	}

	lines := [][]map[string]string{}
	if msg.NodeName != "" {
		lines = append(lines, []map[string]string{{"tag": "text", "text": "节点：" + msg.NodeName}})
	}
	body := strings.TrimSpace(msg.Body)
	if body == "" {
		body = strings.TrimSpace(msg.Title)
	}
	if body != "" {
		lines = append(lines, []map[string]string{{"tag": "text", "text": truncateUTF8(body, 1800)}})
	}
	lines = append(lines, []map[string]string{{"tag": "text", "text": footer(msg)}})
	if link := panelLink(cfg, msg); link != "" {
		lines = append(lines, []map[string]string{{"tag": "a", "text": "打开监控面板", "href": link}})
	}

	return map[string]any{
		"msg_type": "post",
		"content": map[string]any{
			"post": map[string]any{
				"zh_cn": map[string]any{
					"title":   truncateUTF8(title, 128),
					"content": lines,
				},
			},
		},
	}
}

// telegramHTML Telegram 用 HTML 排版：加粗标题 + 加粗节点名 + 正文 + 灰斜体时间 + 链接
func telegramHTML(cfg Config, msg Message) string {
	emoji, _ := levelMark(msg.Severity, msg.Kind)
	var b strings.Builder
	fmt.Fprintf(&b, "<b>%s %s</b>\n", emoji, htmlEscape(kindLabel(msg.Kind)))
	if msg.NodeName != "" {
		fmt.Fprintf(&b, "<b>%s</b>\n", htmlEscape(msg.NodeName))
	}
	body := strings.TrimSpace(msg.Body)
	if body == "" {
		body = strings.TrimSpace(msg.Title)
	}
	if body != "" {
		fmt.Fprintf(&b, "%s\n", htmlEscape(truncateUTF8(body, 1800)))
	}
	fmt.Fprintf(&b, "<i>%s</i>", htmlEscape(footer(msg)))
	if link := panelLink(cfg, msg); link != "" {
		fmt.Fprintf(&b, "\n<a href=\"%s\">打开监控面板</a>", link)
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
