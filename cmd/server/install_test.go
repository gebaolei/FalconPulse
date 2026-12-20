package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// 安装脚本是 Go 字符串里的 bash，语法错误要到用户机器上才爆，所以在 CI 里就检查掉。
// 顺带断言几个关键参数：跨境弱网靠它们才有机会装成功。
func TestInstallScriptIsValidBash(t *testing.T) {
	script := renderInstallScript("http://127.0.0.1:8080/pulse")
	if strings.Contains(script, "%!") || strings.Contains(script, "%!s") {
		t.Fatalf("Sprintf 占位符出错：%s", script)
	}

	path := filepath.Join(t.TempDir(), "install.sh")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write: %v", err)
	}
	out, err := exec.Command("bash", "-n", path).CombinedOutput()
	if err != nil {
		t.Fatalf("bash -n 失败: %v\n%s\n--- 脚本 ---\n%s", err, out, script)
	}

	// 跨境弱网必备：重试 + 断点续传 + 低速就放弃 + 装完先确认可执行
	for _, want := range []string{
		"-C -",
		"--speed-limit 2000",
		"--speed-time 60",
		"--retry 1",
		`-print-version`,
		"FP_AGENT_URL",
		"systemctl restart falconpulse-agent",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("安装脚本缺少 %q\n%s", want, script)
		}
	}

	// 下载地址应跟着前缀走，且能被 FP_AGENT_URL 覆盖
	if !strings.Contains(script, "${SERVER_URL}/downloads/falconpulse-agent-${OS}-${GOARCH}") {
		t.Fatalf("默认下载地址不对：\n%s", script)
	}
	if !strings.Contains(script, `${FP_AGENT_URL:-`) {
		t.Fatalf("FP_AGENT_URL 覆盖没生效：\n%s", script)
	}
}
