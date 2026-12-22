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

// GitHub 优先、服务端兜底这条来源梯子，只要少一环就会出现「境内机器变慢」
// 或「装了个和清单对不上的二进制」，所以逐环断言在 CI 里。
func TestInstallScriptGitHubSourceLadder(t *testing.T) {
	script := renderInstallScript("http://127.0.0.1:8080/pulse/")

	for _, want := range []string{
		// 三个来源开关，FP_AGENT_URL 仍然最优先
		`SOURCE="${FP_SOURCE:-auto}"`,
		`GH_REPO="${FP_GH_REPO:-`,
		`GH_MAX_TIME="${FP_GH_MAX_TIME:-`,
		`DRY="${FP_DRY:-0}"`,
		// 版本号探测：Release 资产 VERSION 优先，raw 上的 VERSION 兜底
		"/releases/latest/download/VERSION",
		"/main/VERSION",
		// 校验清单与哈希比对
		"/sha256sums.txt",
		`sha256sum "$TMP_PATH"`,
		// GitHub 单次尝试限时 + 低速熔断（境内机器 GitHub 未必更快，302 后卡死时别干等）
		`--max-time "$GH_MAX_TIME"`,
		"--speed-limit 30000",
		"--speed-time 8",
		"--retry 0",
		// 探测小请求预算要短：raw.githubusercontent 在国内经常直接卡死
		"--connect-timeout 4 --max-time 6",
		// 版本号必须和清单一致，防止 VERSION 领先于 Release 时装错包
		`"$reported" != "$GH_VER"`,
		// 钉死 github 时不许静默回落
		"FP_SOURCE=github，但 GitHub 拉取失败",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("来源梯子缺少 %q\n--- 脚本 ---\n%s", want, script)
		}
	}

	// FP_SOURCE=server 不能白跑一趟 GitHub：resolve_source 里 server 分支直接 return 1
	if !strings.Contains(script, "server)\n      return 1 ;;") {
		t.Fatalf("FP_SOURCE=server 应当直接走服务端：\n%s", script)
	}
	// 试 GitHub 失败必须落到服务端下载：resolve_source 返回 1 后有 download 调用
	if strings.Index(script, "if ! resolve_source; then") > strings.Index(script, `download "$AGENT_URL"`) {
		t.Fatalf("GitHub 失败后没有回落到服务端下载：\n%s", script)
	}
	// dry-run 与可执行性校验都要在写 /opt 之前，否则探测就把机器改了
	dry := strings.Index(script, `if [ "$DRY" = "1" ]; then`)
	gate := strings.Index(script, `-print-version > "$TMP_VOUT"`)
	install := strings.Index(script, `mkdir -p "$INSTALL_DIR"`)
	if !(dry > 0 && gate > 0 && install > 0 && gate < install && dry < install) {
		t.Fatalf("校验/dry-run 必须发生在写 %s 之前：dry=%d gate=%d install=%d", "/opt/falconpulse", dry, gate, install)
	}
	// 无论是否 dry-run，下载临时文件都必须落在 /tmp 下，否则全新机器（/opt/falconpulse 不存在）会在下载阶段直接失败
	if !strings.Contains(script, `TMP_PATH="$(mktemp /tmp/fp-agent.XXXXXX)"`) {
		t.Fatalf("临时文件未使用 mktemp /tmp/fp-agent.XXXXXX：\n%s", script)
	}
	if strings.Contains(script, `TMP_PATH="${BIN_PATH}.tmp.$$"`) {
		t.Fatalf("TMP_PATH 不能指向未创建的 $INSTALL_DIR 下：\n%s", script)
	}
	if !strings.Contains(script, `cp -f "$TMP_PATH" "$STAGE_PATH"`) || !strings.Contains(script, `mv -f "$STAGE_PATH" "$BIN_PATH"`) {
		t.Fatalf("缺少同目录原子替换步骤：\n%s", script)
	}
}
