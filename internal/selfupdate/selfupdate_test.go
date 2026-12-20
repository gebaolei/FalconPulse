package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func sumOf(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func writeFile(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.WriteFile(path, content, 0o755); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// 下载 URL 由 Agent 自己的 -server 基址 + 服务端给的站内路径拼出来，
// 统一前缀不能重复拼接（服务端故意不带前缀）。
func TestDownloadURL(t *testing.T) {
	cases := []struct {
		name string
		base string
		path string
		want string
	}{
		{"带前缀", "http://127.0.0.1:8080/pulse", "/downloads/falconpulse-agent-linux-amd64", "http://127.0.0.1:8080/pulse/downloads/falconpulse-agent-linux-amd64"},
		{"基址带尾斜杠", "https://probe.example.com/pulse/", "/downloads/x", "https://probe.example.com/pulse/downloads/x"},
		{"根路径部署", "http://127.0.0.1:8080", "/downloads/x", "http://127.0.0.1:8080/downloads/x"},
		{"ws 基址转 http", "ws://10.0.0.2:8080/pulse", "/downloads/x", "http://10.0.0.2:8080/pulse/downloads/x"},
		{"wss 基址转 https", "wss://probe.example.com/pulse", "/downloads/x", "https://probe.example.com/pulse/downloads/x"},
		{"路径缺斜杠", "http://h:8080/p", "downloads/x", "http://h:8080/p/downloads/x"},
		{"服务端给绝对地址", "http://h:8080/p", "http://cdn.example.com/a.bin", "http://cdn.example.com/a.bin"},
	}
	for _, c := range cases {
		got, err := DownloadURL(c.base, c.path)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got != c.want {
			t.Fatalf("%s: got %s want %s", c.name, got, c.want)
		}
	}

	if _, err := DownloadURL("", "/downloads/x"); err == nil {
		t.Fatalf("缺 host 应报错")
	}
	if _, err := DownloadURL("http://h:8080/p", ""); err == nil {
		t.Fatalf("缺路径应报错")
	}
}

func TestRunReplacesBinaryAndKeepsOneBackup(t *testing.T) {
	var current atomic.Value // 测试里在两次升级之间换内容
	current.Store([]byte("agent-binary-v2-content"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/downloads/falconpulse-agent-linux-amd64" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(current.Load().([]byte))
	}))
	defer srv.Close()

	dir := t.TempDir()
	exe := filepath.Join(dir, "falconpulse-agent")
	writeFile(t, exe, []byte("old"))

	newBody := current.Load().([]byte)
	res, err := Run(context.Background(), Options{
		BaseURL:    srv.URL,
		Path:       "/downloads/falconpulse-agent-linux-amd64",
		SHA256:     sumOf(newBody),
		Size:       int64(len(newBody)),
		Version:    "9.9.9",
		MinSize:    1,
		Executable: exe,
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if readFile(t, exe) != string(newBody) {
		t.Fatalf("二进制未被替换")
	}
	if readFile(t, exe+".bak") != "old" {
		t.Fatalf("未保留上一版备份")
	}
	if exists(exe + ".new") {
		t.Fatalf("临时文件未清理")
	}
	if res.BackupPath != exe+".bak" || res.Size != int64(len(newBody)) || res.Version != "9.9.9" {
		t.Fatalf("返回结果不对: %+v", res)
	}

	// 再升级一次：只保留最近一个备份，不吃磁盘
	v3 := []byte("agent-binary-v3-xxxxxxx")
	current.Store(v3)
	if _, err := Run(context.Background(), Options{
		BaseURL: srv.URL, Path: "/downloads/falconpulse-agent-linux-amd64",
		SHA256: sumOf(v3), Size: int64(len(v3)), MinSize: 1, Executable: exe,
	}); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if readFile(t, exe) != string(v3) || readFile(t, exe+".bak") != string(newBody) {
		t.Fatalf("第二次升级后备份状态不对")
	}
	if exists(filepath.Join(dir, "falconpulse-agent"+BackupSuffix+BackupSuffix)) {
		t.Fatalf("不该出现 .bak.bak")
	}
}

func TestRunRejectsBeforeTouchingRunningBinary(t *testing.T) {
	body := []byte("fresh-agent-bytes")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			_, _ = w.Write(body)
		case "/more":
			_, _ = w.Write(append(body, append([]byte{}, make([]byte, (1<<20)+8)...)...))
		case "/missing":
			http.NotFound(w, r)
		default:
			http.Error(w, "boom", http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	exe := filepath.Join(dir, "agent")
	writeFile(t, exe, []byte("running"))
	bak := exe + BackupSuffix

	opt := func(mutate func(*Options)) Options {
		o := Options{BaseURL: srv.URL, Path: "/ok", SHA256: sumOf(body), Size: int64(len(body)), MinSize: 1, Executable: exe}
		mutate(&o)
		return o
	}

	cases := []struct {
		name       string
		o          Options
		wantSubstr string
	}{
		{"sha 不符", opt(func(o *Options) { o.SHA256 = strings.Repeat("ab", 32) }), "sha256"},
		{"大小不符", opt(func(o *Options) { o.Size = int64(len(body)) + 5 }), "下载大小不符"},
		{"内容过小", opt(func(o *Options) { o.MinSize = 1 << 20 }), "过小"},
		{"超出预期", opt(func(o *Options) { o.Path = "/more"; o.Size = 1; o.MinSize = 0 }), "超出预期大小"},
		{"404", opt(func(o *Options) { o.Path = "/missing" }), "HTTP 404"},
		{"500", opt(func(o *Options) { o.Path = "/error" }), "HTTP 500"},
	}
	for _, c := range cases {
		_, err := Run(context.Background(), c.o)
		if err == nil || !strings.Contains(err.Error(), c.wantSubstr) {
			t.Fatalf("%s: 期望包含 %q，实际 %v", c.name, c.wantSubstr, err)
		}
		if readFile(t, exe) != "running" {
			t.Fatalf("%s: 正在运行的二进制被改动了", c.name)
		}
		if exists(bak) {
			t.Fatalf("%s: 校验失败不该产生备份", c.name)
		}
		if exists(exe + ".new") {
			t.Fatalf("%s: 临时文件没清理", c.name)
		}
	}

	if _, err := Run(context.Background(), Options{Path: "/x", Executable: exe}); err == nil {
		t.Fatalf("缺 sha256 应拒绝")
	}
	if _, err := Run(context.Background(), Options{SHA256: "x", Executable: exe}); err == nil {
		t.Fatalf("缺下载地址应拒绝")
	}
}

func TestRollback(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "agent")
	writeFile(t, exe, []byte("broken-new"))
	writeFile(t, exe+BackupSuffix, []byte("good-old"))

	// 升级后旧进程的 os.Executable() 可能带 " (deleted)" 后缀，应定位到同一个文件
	got, err := Rollback(exe + " (deleted)")
	if err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if got != exe || readFile(t, exe) != "good-old" {
		t.Fatalf("回滚结果不对: %s", got)
	}
	if exists(exe + BackupSuffix) {
		t.Fatalf("回滚应消费掉备份")
	}
	if _, err := Rollback(exe); err == nil {
		t.Fatalf("没有备份时应报错")
	}
}

func TestRunningUnderSystemdDoesNotPanic(t *testing.T) {
	// 单测进程一般不是 systemd 服务，这里只要求不 panic 且结果稳定
	_ = RunningUnderSystemd()
	if RunningUnderSystemd() != RunningUnderSystemd() {
		t.Fatalf("结果应稳定")
	}
}

// 自举必须用替换后的路径：Linux 下 os.Executable() 会跟着旧 inode 跑到 .bak 上
func TestExecSelfNeedsExplicitPath(t *testing.T) {
	if err := ExecSelf(""); err == nil {
		t.Fatalf("空路径应报错")
	}
	if err := ExecSelf("   "); err == nil {
		t.Fatalf("空白路径应报错")
	}
	if err := ExecSelf("/nonexistent/falconpulse-agent"); err == nil {
		t.Fatalf("不存在的文件应报错")
	}
}

// trickleHandler 模拟跨境弱网：稳定的低速流，用来验证低速熔断
func trickleHandler(chunk int, every time.Duration) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		flusher, _ := w.(http.Flusher)
		for i := 0; i < 400; i++ {
			if _, err := w.Write(make([]byte, chunk)); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(every):
			}
		}
	}
}

// 境外机器拉国内 Server 只有几 KB/s，同一个 Release 资产走 GitHub CDN 是 MB/s。
// 慢的那个来源必须被熔断掉、换下一个，而不是干等到超时。
func TestRunSwitchesToFastMirror(t *testing.T) {
	body := []byte("the-new-agent-binary")
	slow := httptest.NewServer(trickleHandler(512, 40*time.Millisecond)) // 约 12KB/s
	defer slow.Close()
	fast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	}))
	defer fast.Close()

	dir := t.TempDir()
	exe := filepath.Join(dir, "agent")
	writeFile(t, exe, []byte("running"))

	res, err := Run(context.Background(), Options{
		SHA256:     sumOf(body),
		Size:       int64(len(body)),
		Executable: exe,
		Timeout:    20 * time.Second,
		Mirrors: []Mirror{
			{URL: slow.URL + "/agent", MinSpeed: 40000, Window: 200 * time.Millisecond, MaxTime: 5 * time.Second},
			{URL: fast.URL + "/agent", MinSpeed: 40000, Window: 200 * time.Millisecond, MaxTime: 5 * time.Second},
		},
	})
	if err != nil {
		t.Fatalf("应当换到快的来源成功，实际：%v", err)
	}
	if res.Source != fast.URL+"/agent" {
		t.Fatalf("成功的来源记错了：%s", res.Source)
	}
	if readFile(t, exe) != string(body) {
		t.Fatalf("二进制没换过来")
	}
	if !exists(BackupPath(exe)) {
		t.Fatalf("旧版本没备份")
	}
}

// 两个来源都慢：报错要把每个来源的失败原因都列出来（运维要看到底卡在哪），
// 并且旧二进制必须原样保留。
func TestRunAllMirrorsFailKeepsOldBinary(t *testing.T) {
	a := httptest.NewServer(trickleHandler(256, 60*time.Millisecond))
	defer a.Close()
	b := httptest.NewServer(trickleHandler(256, 60*time.Millisecond))
	defer b.Close()

	dir := t.TempDir()
	exe := filepath.Join(dir, "agent")
	writeFile(t, exe, []byte("running"))

	_, err := Run(context.Background(), Options{
		SHA256:     sumOf([]byte("whatever")),
		Executable: exe,
		Timeout:    20 * time.Second,
		Mirrors: []Mirror{
			{URL: a.URL + "/agent", MinSpeed: 40000, Window: 200 * time.Millisecond, MaxTime: 3 * time.Second},
			{URL: b.URL + "/agent", MinSpeed: 40000, Window: 200 * time.Millisecond, MaxTime: 3 * time.Second},
		},
	})
	if err == nil {
		t.Fatalf("两个来源都很慢，应当报错")
	}
	msg := err.Error()
	for _, want := range []string{"所有来源都拿不到", "太慢", a.URL, b.URL} {
		if !strings.Contains(msg, want) {
			t.Fatalf("报错缺少 %q：\n%s", want, msg)
		}
	}
	if readFile(t, exe) != "running" {
		t.Fatalf("失败必须保留旧二进制，实际：%s", readFile(t, exe))
	}
}

// 只有一个来源时不要把报错裹进“所有来源”那层壳里，sha 不符要直接说 sha 不符 ——
// 本地编译的 data/bin 和 GitHub 资产对不上时，这行日志就是唯一的线索。
func TestRunSingleMirrorKeepsPlainError(t *testing.T) {
	body := []byte("some bytes")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	dir := t.TempDir()
	exe := filepath.Join(dir, "agent")
	writeFile(t, exe, []byte("running"))

	_, err := Run(context.Background(), Options{
		BaseURL:    srv.URL,
		Path:       "/agent",
		SHA256:     strings.Repeat("ab", 32),
		Size:       int64(len(body)),
		Executable: exe,
	})
	if err == nil || !strings.Contains(err.Error(), "sha256 校验失败") {
		t.Fatalf("应当直接报 sha 校验失败：%v", err)
	}
	if strings.Contains(err.Error(), "所有来源") {
		t.Fatalf("单来源不该裹“所有来源”那层壳：%v", err)
	}
	if readFile(t, exe) != "running" {
		t.Fatalf("旧二进制被动过")
	}
}

// 没给 Mirrors 时退回 BaseURL+Path，熔断参数不该凭空生效
func TestMirrorListFallsBackToSingleSource(t *testing.T) {
	cands, err := Options{BaseURL: "http://127.0.0.1:8080/pulse", Path: "/downloads/x", Timeout: 5 * time.Second}.mirrorList()
	if err != nil {
		t.Fatalf("%v", err)
	}
	if len(cands) != 1 || cands[0].URL != "http://127.0.0.1:8080/pulse/downloads/x" {
		t.Fatalf("候选不对：%+v", cands)
	}
	if cands[0].MinSpeed != 0 {
		t.Fatalf("老行为不该带熔断：%+v", cands[0])
	}
	if cands[0].MaxTime != 5*time.Second {
		t.Fatalf("超时应取 Options.Timeout：%+v", cands[0])
	}
	// 空 URL 的候选直接丢掉，别浪费一次超时
	cands, err = Options{Mirrors: []Mirror{{URL: "  "}, {URL: "http://h/a"}}}.mirrorList()
	if err != nil {
		t.Fatalf("%v", err)
	}
	if len(cands) != 1 || cands[0].URL != "http://h/a" {
		t.Fatalf("空地址没丢掉：%+v", cands)
	}
	if cands[0].Window != 20*time.Second {
		t.Fatalf("默认观察窗口不对：%+v", cands[0])
	}
}
