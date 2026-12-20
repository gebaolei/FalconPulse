package collector

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExtractPublicIP(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"纯文本", "203.0.113.7\n", "203.0.113.7"},
		{"中文说明混排", "当前 IP：218.1.2.3  来自：江苏省南京市 电信\n", "218.1.2.3"},
		{"JSON 响应", `{"ip": "198.51.100.9", "city": "x"}`, "198.51.100.9"},
		{"跳过私网取下一个", "10.0.0.1 -> 203.0.113.5", "203.0.113.5"},
		{"取第一个公网地址", "1.2.3.4 和 8.8.8.8", "1.2.3.4"},
		{"IPv6", "2001:db8::1\n", "2001:db8::1"},
		{"私网", "192.168.1.10", ""},
		{"回环", "127.0.0.1", ""},
		{"链路本地", "169.254.169.254", ""},
		{"非法文本", "gateway timeout", ""},
		{"空响应", "", ""},
		{"明显不是地址的长文本", strings.Repeat("x", 200), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := extractPublicIP([]byte(c.body)); got != c.want {
				t.Fatalf("extractPublicIP(%q) = %q，期望 %q", c.body, got, c.want)
			}
		})
	}
}

func TestPublicIPSources(t *testing.T) {
	got := publicIPSources(" http://my.internal/ip ")
	if got[0] != "http://my.internal/ip" {
		t.Fatalf("自定义地址应排在最前，实际列表: %v", got)
	}
	if len(got) != len(defaultPublicIPSources)+1 {
		t.Fatalf("列表长度 = %d，期望 %d：%v", len(got), len(defaultPublicIPSources)+1, got)
	}
	// 自定义地址与内置源重复时不重复请求
	dup := publicIPSources(defaultPublicIPSources[0])
	if len(dup) != len(defaultPublicIPSources) {
		t.Fatalf("重复地址未去重: %v", dup)
	}
	// 留空则完全用内置列表
	if empty := publicIPSources("   "); len(empty) != len(defaultPublicIPSources) {
		t.Fatalf("留空应回落内置列表: %v", empty)
	}
}

func TestNewTrimsSource(t *testing.T) {
	c := New(true, "  https://example.com/ip \n")
	if c.pubIPSource != "https://example.com/ip" {
		t.Fatalf("New 没有 trim 探测地址: %q", c.pubIPSource)
	}
}

// newProbeServer 按路径返回不同内容，同时记录被请求的顺序
func newProbeServer(t *testing.T, hits *[]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*hits = append(*hits, r.URL.Path)
		switch r.URL.Path {
		case "/missing":
			http.NotFound(w, r)
		case "/private":
			fmt.Fprint(w, "10.0.4.7") // 内网机器上某些源会把内网地址当公网返回，必须拒掉
		case "/cn":
			fmt.Fprint(w, "当前 IP：203.0.113.9  来自：广东省深圳市 腾讯云\n")
		default:
			fmt.Fprint(w, "203.0.113.9")
		}
	}))
}

func TestGetPublicIPFallsBackThroughSources(t *testing.T) {
	var hits []string
	srv := newProbeServer(t, &hits)
	defer srv.Close()

	orig := defaultPublicIPSources
	defer func() { defaultPublicIPSources = orig }()
	// 内置源全换成测试服务：第一个仍是内网地址，应继续往后试
	defaultPublicIPSources = []string{srv.URL + "/private", srv.URL + "/cn"}

	c := New(true, srv.URL+"/missing")
	if got := c.getPublicIP(context.Background()); got != "203.0.113.9" {
		t.Fatalf("最终公网 IP = %q，期望 203.0.113.9", got)
	}
	want := []string{"/missing", "/private", "/cn"}
	if strings.Join(hits, ",") != strings.Join(want, ",") {
		t.Fatalf("请求顺序 = %v，期望按 自定义 → 内置 逐个试: %v", hits, want)
	}
	if c.cachedPubIP != "203.0.113.9" {
		t.Fatalf("结果没有写入缓存: %q", c.cachedPubIP)
	}
}

func TestGetPublicIPCachesResult(t *testing.T) {
	var hits []string
	srv := newProbeServer(t, &hits)
	defer srv.Close()

	orig := defaultPublicIPSources
	defer func() { defaultPublicIPSources = orig }()
	defaultPublicIPSources = []string{srv.URL + "/ok"}

	c := New(true, "")
	for i := 0; i < 5; i++ {
		if got := c.getPublicIP(context.Background()); got != "203.0.113.9" {
			t.Fatalf("第 %d 次调用返回 %q", i, got)
		}
	}
	if len(hits) != 1 {
		t.Fatalf("6 小时缓存没生效：探测了 %d 次", len(hits))
	}
}

func TestGetPublicIPRetryBackoffWhenAllFail(t *testing.T) {
	var hits []string
	srv := newProbeServer(t, &hits)
	defer srv.Close()

	orig := defaultPublicIPSources
	defer func() { defaultPublicIPSources = orig }()
	defaultPublicIPSources = []string{srv.URL + "/private", srv.URL + "/missing"}

	c := New(true, "")
	if got := c.getPublicIP(context.Background()); got != "" {
		t.Fatalf("全是私网/404 时应返回空，实际 %q", got)
	}
	first := len(hits)
	if first == 0 {
		t.Fatal("一轮都没试过？")
	}
	// 一轮失败后不能每个采集周期都重试，否则会变成每 2s 白打一轮
	if got := c.getPublicIP(context.Background()); got != "" {
		t.Fatalf("重试窗口内应直接返回空，实际 %q", got)
	}
	if len(hits) != first {
		t.Fatalf("失败后 10 分钟内又探测了 %d 次", len(hits)-first)
	}
}

func TestGetPublicIPDisabled(t *testing.T) {
	var hits []string
	srv := newProbeServer(t, &hits)
	defer srv.Close()

	orig := defaultPublicIPSources
	defer func() { defaultPublicIPSources = orig }()
	defaultPublicIPSources = []string{srv.URL + "/ok"}

	c := New(false, srv.URL+"/ok")
	if got := c.getPublicIP(context.Background()); got != "" {
		t.Fatalf("开关关闭时不该有结果: %q", got)
	}
	if len(hits) != 0 {
		t.Fatalf("开关关闭时不该发请求，实际 %d 次", len(hits))
	}
}
