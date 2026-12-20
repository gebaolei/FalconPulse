package main

import (
	"bytes"
	"fmt"
	"net/http"
	"strings"
)

// normalizeBasePath 清洗并规范化统一 URL 前缀。
// 允许 "" 或 "/"（根路径模式），或形如 /pulse、/team/pulse 的一至两级前缀。
func normalizeBasePath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" || p == "/" {
		return "", nil
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	p = strings.TrimRight(p, "/")
	if p == "" || p == "/" {
		return "", nil
	}

	segs := strings.Split(strings.TrimPrefix(p, "/"), "/")
	if len(segs) > 2 {
		return "", fmt.Errorf("URL 前缀最多支持两级路径: %q", raw)
	}
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("URL 前缀包含非法路径段: %q", raw)
		}
		for _, r := range seg {
			ok := (r >= 'a' && r <= 'z') ||
				(r >= 'A' && r <= 'Z') ||
				(r >= '0' && r <= '9') ||
				r == '-' || r == '_' || r == '.'
			if !ok {
				return "", fmt.Errorf("URL 前缀只允许字母、数字与 - _ . : %q", raw)
			}
		}
	}
	return p, nil
}

// injectBaseTag 在 index.html 的 <head> 内注入 <base> 与 window.__FP_BASE__，
// 使同一份前端产物可在任意前缀下工作（切换前缀无需重新构建前端）。
func injectBaseTag(html []byte, basePath string) []byte {
	if basePath == "" {
		return html
	}
	idx := bytes.Index(html, []byte("<head>"))
	if idx < 0 {
		return html
	}
	pos := idx + len("<head>")
	inject := []byte(fmt.Sprintf(`<base href="%s/"><script>window.__FP_BASE__=%q;</script>`, basePath, basePath))

	out := make([]byte, 0, len(html)+len(inject))
	out = append(out, html[:pos]...)
	out = append(out, inject...)
	out = append(out, html[pos:]...)
	return out
}

// mountUnderBase 将原有路由树挂载到 basePath 下：
//   - <base>/...   -> 原始路由（前端 / API / install.sh / downloads 全部随之前移）
//   - <base>       -> 302 跳转 <base>/
//   - /            -> 302 跳转 <base>/
//   - 其他根路径    -> 404（不保留根路径别名）
func mountUnderBase(handler http.Handler, basePath string) http.Handler {
	if basePath == "" {
		return handler
	}

	prefix := basePath + "/"
	root := http.NewServeMux()
	root.Handle(prefix, http.StripPrefix(basePath, handler))
	root.HandleFunc(basePath, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, prefix, http.StatusFound)
	})
	root.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, prefix, http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprintf(w, "falconPulse 已挂载在 %s/\n\n控制台地址: %s/\n未注册路径: %s\n\n如需更换前缀，请使用 -base-path 参数或 FP_BASE_PATH 环境变量（设为空则挂载到根路径）。\n", basePath, basePath, r.URL.Path)
	})
	return root
}
