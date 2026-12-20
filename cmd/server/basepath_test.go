package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNormalizeBasePath(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"/pulse", "/pulse", false},
		{"pulse", "/pulse", false},
		{"  /pulse/  ", "/pulse", false},
		{"", "", false},
		{"/", "", false},
		{"//", "", false},
		{"/team/pulse", "/team/pulse", false},
		{"/a/b/c", "", true},
		{"/a//b", "", true},
		{"/a/../b", "", true},
		{"/bad name", "", true},
		{"/bad?query", "", true},
	}
	for _, c := range cases {
		got, err := normalizeBasePath(c.in)
		if c.wantErr {
			if err == nil {
				t.Errorf("normalizeBasePath(%q) expected error, got %q", c.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("normalizeBasePath(%q) unexpected error: %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("normalizeBasePath(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestInjectBaseTag(t *testing.T) {
	html := []byte("<!doctype html>\n<html>\n  <head>\n    <meta charset=\"UTF-8\" />\n  </head>\n  <body></body>\n</html>")

	got := string(injectBaseTag(html, "/pulse"))
	if !strings.Contains(got, `<base href="/pulse/">`) {
		t.Fatalf("expected <base> injection, got:\n%s", got)
	}
	if !strings.Contains(got, `window.__FP_BASE__="/pulse"`) {
		t.Fatalf("expected window.__FP_BASE__ injection, got:\n%s", got)
	}
	// 注入必须发生在 <head> 之后、模块脚本之前
	head := strings.Index(got, "<head>")
	base := strings.Index(got, `<base href=`)
	if base < head {
		t.Fatalf("injection must come after <head>")
	}
	if strings.Count(got, "<head>") != 1 {
		t.Fatalf("expected exactly one <head>")
	}

	// 根路径模式不改写
	if string(injectBaseTag(html, "")) != string(html) {
		t.Fatalf("root mode should not rewrite index.html")
	}
	// 缺少 <head> 时安全降级
	if string(injectBaseTag([]byte("<html>body</html>"), "/pulse")) != "<html>body</html>" {
		t.Fatalf("missing <head> should be a no-op")
	}
}

func TestMountUnderBase(t *testing.T) {
	var seen string
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.URL.Path
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok:" + r.URL.Path))
	})
	srv := httptest.NewServer(mountUnderBase(inner, "/pulse"))
	defer srv.Close()

	// 禁止自动跟随重定向，以便断言 302 目标
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// 根路径与裸前缀均 302 到 <base>/
	for _, p := range []string{"/", "/pulse"} {
		resp, err := client.Get(srv.URL + p)
		if err != nil {
			t.Fatalf("GET %s: %v", p, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusFound {
			t.Errorf("GET %s status = %d, want 302", p, resp.StatusCode)
		}
		if loc := resp.Header.Get("Location"); loc != "/pulse/" {
			t.Errorf("GET %s Location = %q, want /pulse/", p, loc)
		}
	}

	// 前缀内路径透传并剥掉前缀
	resp, err := http.Get(srv.URL + "/pulse/api/nodes")
	if err != nil {
		t.Fatalf("GET /pulse/api/nodes: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || seen != "/api/nodes" {
		t.Errorf("GET /pulse/api/nodes: status=%d stripped path=%q", resp.StatusCode, seen)
	}

	// 不再保留根路径别名
	resp2, err := http.Get(srv.URL + "/api/nodes")
	if err != nil {
		t.Fatalf("GET /api/nodes: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusNotFound {
		t.Errorf("GET /api/nodes status = %d, want 404", resp2.StatusCode)
	}
}

func TestMountUnderBaseRootModePassthrough(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("root:" + r.URL.Path))
	})
	srv := httptest.NewServer(mountUnderBase(inner, ""))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/nodes")
	if err != nil {
		t.Fatalf("GET /api/nodes: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("root mode status = %d, want 200", resp.StatusCode)
	}
}
