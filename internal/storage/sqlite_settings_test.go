package storage

import (
	"path/filepath"
	"testing"
)

func openSettingsTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "settings-test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// agent_github_repo：粘仓库主页也要洗成 owner/repo，否则拼出来的下载地址是废地址；
// 留空表示只从自己服务器下载，必须能清空回去。
func TestAgentGitHubRepoSetting(t *testing.T) {
	s := openSettingsTestStore(t)
	cfg, err := s.GetSettings()
	if err != nil {
		t.Fatalf("%v", err)
	}
	if cfg.AgentGitHubRepo != "gebaolei/FalconPulse" {
		t.Fatalf("默认值不对：%q", cfg.AgentGitHubRepo)
	}

	cfg.AgentGitHubRepo = "  https://github.com/acme/probe.git  "
	if err := s.SaveSettings(cfg); err != nil {
		t.Fatalf("%v", err)
	}
	got, _ := s.GetSettings()
	if got.AgentGitHubRepo != "acme/probe.git" {
		t.Fatalf("主页地址没洗干净：%q", got.AgentGitHubRepo)
	}

	cfg = got
	cfg.AgentGitHubRepo = "acme/probe"
	if err := s.SaveSettings(cfg); err != nil {
		t.Fatalf("%v", err)
	}
	got, _ = s.GetSettings()
	if got.AgentGitHubRepo != "acme/probe" {
		t.Fatalf("round-trip 不对：%q", got.AgentGitHubRepo)
	}

	cfg = got
	cfg.AgentGitHubRepo = ""
	if err := s.SaveSettings(cfg); err != nil {
		t.Fatalf("%v", err)
	}
	got, _ = s.GetSettings()
	if got.AgentGitHubRepo != "" {
		t.Fatalf("清空失败：%q", got.AgentGitHubRepo)
	}
}

func TestNormalizeGitHubRepo(t *testing.T) {
	cases := map[string]string{
		"gebaolei/FalconPulse":              "gebaolei/FalconPulse",
		"  owner/repo  ":                    "owner/repo",
		"https://github.com/owner/repo":     "owner/repo",
		"http://github.com/owner/repo/":     "owner/repo",
		"https://www.github.com/owner/repo": "owner/repo",
		"owner/repo/":                       "owner/repo", // 复制时常带个尾斜杠
		"/owner/repo":                       "owner/repo",
		"":                                  "",
		"   ":                               "",
		"justowner":                         "", // 少了 /repo 就是废地址
		"https://github.com/":               "",
	}
	for in, want := range cases {
		if got := normalizeGitHubRepo(in); got != want {
			t.Fatalf("normalizeGitHubRepo(%q) = %q, want %q", in, got, want)
		}
	}
}
