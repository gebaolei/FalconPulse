package netprobe

import (
	"context"
	"net"
	"testing"
	"time"

	"falconpulse/internal/protocol"
)

func TestParseTCPAddr(t *testing.T) {
	cases := []struct {
		in       string
		wantHost string
		wantPort string
		wantErr  bool
	}{
		{"bj-ct-v4.ip.zstaticcdn.com:80", "bj-ct-v4.ip.zstaticcdn.com", "80", false},
		{"bj-cu-v4.ip.zstaticcdn.com", "bj-cu-v4.ip.zstaticcdn.com", "80", false},
		{"[::1]:443", "::1", "443", false},
		{"1.2.3.4:8080", "1.2.3.4", "8080", false},
		{"", "", "", true},
		{":80", "", "", true},
	}
	for _, tc := range cases {
		h, p, err := ParseTCPAddr(tc.in)
		if (err != nil) != tc.wantErr {
			t.Fatalf("ParseTCPAddr(%q) err=%v, wantErr=%v", tc.in, err, tc.wantErr)
		}
		if err == nil && (h != tc.wantHost || p != tc.wantPort) {
			t.Fatalf("ParseTCPAddr(%q) = (%q, %q), want (%q, %q)", tc.in, h, p, tc.wantHost, tc.wantPort)
		}
	}
}

func TestParseICMPHost(t *testing.T) {
	h, err := ParseICMPHost("202.96.209.133:80")
	if err != nil || h != "202.96.209.133" {
		t.Fatalf("got (%q, %v)", h, err)
	}
	h, err = ParseICMPHost("[2001:db8::1]:443")
	if err != nil || h != "2001:db8::1" {
		t.Fatalf("got (%q, %v)", h, err)
	}
}

func TestProbeTCPSuccess(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()

	res := ProbeOne(context.Background(), protocol.ProbeTarget{
		ID:      "local",
		Name:    "Local",
		Type:    "tcp",
		Target:  ln.Addr().String(),
		Enabled: true,
	}, 3, 500*time.Millisecond)

	if res.Sent != 3 || res.Recv != 3 {
		t.Fatalf("expected 3/3, got %d/%d (err=%s)", res.Recv, res.Sent, res.Err)
	}
	if res.RTTAvgMs == nil || res.RTTMinMs == nil || res.RTTMaxMs == nil {
		t.Fatalf("expected non-nil RTT stats")
	}
	if *res.RTTMinMs > *res.RTTAvgMs || *res.RTTAvgMs > *res.RTTMaxMs {
		t.Fatalf("invalid RTT ordering: min=%v avg=%v max=%v", *res.RTTMinMs, *res.RTTAvgMs, *res.RTTMaxMs)
	}
}

func TestProbeTCPAllLostHasNilRTT(t *testing.T) {
	// 分配一个临时端口并立即关闭，保证连接被拒（全部失败）
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	res := ProbeOne(context.Background(), protocol.ProbeTarget{
		ID:      "dead",
		Name:    "Dead",
		Type:    "tcp",
		Target:  addr,
		Enabled: true,
	}, 2, 300*time.Millisecond)

	if res.Sent != 2 || res.Recv != 0 {
		t.Fatalf("expected 0/2, got %d/%d", res.Recv, res.Sent)
	}
	if res.RTTAvgMs != nil || res.RTTMinMs != nil || res.RTTMaxMs != nil {
		t.Fatalf("expected nil RTT when all packets lost, got avg=%v", res.RTTAvgMs)
	}
}

func TestNormalizeConfigClampsAndFilters(t *testing.T) {
	cfg := NormalizeConfig(protocol.ProbeConfig{
		Enabled:     true,
		IntervalSec: 1,
		Count:       99,
		TimeoutMs:   10,
		Targets: []protocol.ProbeTarget{
			{ID: "ct", Name: "电信", Type: "TCP", Target: "a:80", Enabled: true},
			{ID: "cu", Name: "联通", Type: "tcp", Target: "b:80", Enabled: false},
			{ID: "", Name: "bad", Type: "tcp", Target: "c:80", Enabled: true},
		},
	})
	if cfg.IntervalSec != DefaultIntervalSec {
		t.Fatalf("interval=%d", cfg.IntervalSec)
	}
	if cfg.Count != MaxCount {
		t.Fatalf("count=%d", cfg.Count)
	}
	if cfg.TimeoutMs != DefaultTimeoutMs {
		t.Fatalf("timeout=%d", cfg.TimeoutMs)
	}
	if len(cfg.Targets) != 1 || cfg.Targets[0].ID != "ct" || cfg.Targets[0].Type != "tcp" {
		t.Fatalf("unexpected targets: %+v", cfg.Targets)
	}
}
