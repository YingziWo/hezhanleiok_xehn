package core

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApplyDNSGuardRollsBackEveryAttemptedField(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dns-guard.json")
	snap := DNSGuardSnapshot{Version: 2, Adapters: []DNSGuardAdapter{
		{Alias: "Ethernet", GUID: "eth", Static: true, Servers: []string{"192.0.2.53"}},
		{Alias: "Wi-Fi", GUID: "wifi", Static: false, Servers: []string{"192.0.2.54"}},
	}}
	var events []string
	failSecond := errors.New("simulated set failure")
	ops := dnsGuardOps{
		setV4: func(alias string, _, _ []string) error {
			events = append(events, "set:"+alias)
			if alias == "Wi-Fi" {
				return failSecond
			}
			return nil
		},
		setV6: func(string, []string, []string) error { return nil },
		restoreV4: func(a DNSGuardAdapter) error {
			events = append(events, "restore4:"+a.Alias)
			return nil
		},
		restoreV6: func(a DNSGuardAdapter) error {
			events = append(events, "restore6:"+a.Alias)
			return nil
		},
		flush: func() { events = append(events, "flush") },
	}
	err := applyDNSGuardSnapshot(snap, path, ops)
	if !errors.Is(err, failSecond) || !strings.Contains(err.Error(), "已回滚") {
		t.Fatalf("错误=%v，期望模拟失败并确认已回滚", err)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatalf("完整回滚后仍保留快照：%v", statErr)
	}
	want := []string{"set:Ethernet", "set:Wi-Fi", "restore4:Wi-Fi", "restore4:Ethernet", "flush"}
	if strings.Join(events, ",") != strings.Join(want, ",") {
		t.Fatalf("事务顺序=%v，期望=%v", events, want)
	}
}

func TestApplyDNSGuardKeepsSnapshotWhenRollbackFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dns-guard.json")
	snap := DNSGuardSnapshot{Version: 2, Adapters: []DNSGuardAdapter{
		{Alias: "Ethernet", Static: true, Servers: []string{"192.0.2.53"}},
		{Alias: "Wi-Fi", Static: false, Servers: []string{"192.0.2.54"}},
	}}
	rollbackErr := errors.New("simulated restore failure")
	ops := dnsGuardOps{
		setV4: func(alias string, _, _ []string) error {
			if alias == "Wi-Fi" {
				return errors.New("simulated set failure")
			}
			return nil
		},
		setV6: func(string, []string, []string) error { return nil },
		restoreV4: func(a DNSGuardAdapter) error {
			if a.Alias == "Ethernet" {
				return rollbackErr
			}
			return nil
		},
		restoreV6: func(DNSGuardAdapter) error { return nil },
		flush:     func() {},
	}
	err := applyDNSGuardSnapshot(snap, path, ops)
	if err == nil || !strings.Contains(err.Error(), "回滚未完成") || !errors.Is(err, rollbackErr) {
		t.Fatalf("错误=%v，期望保留回滚失败原因", err)
	}
	raw, readErr := os.ReadFile(path)
	if readErr != nil || !strings.Contains(string(raw), "192.0.2.53") {
		t.Fatalf("回滚失败时必须保留原始快照：%v %s", readErr, raw)
	}
	if _, statErr := os.Stat(path + ".tmp"); !os.IsNotExist(statErr) {
		t.Fatalf("原子写后残留临时文件：%v", statErr)
	}
}

func TestApplyDNSGuardSuccessWritesV2AndV6(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dns-guard.json")
	snap := DNSGuardSnapshot{Version: 2, Adapters: []DNSGuardAdapter{{
		Alias: "Wi-Fi", Static: true, Servers: []string{"192.0.2.53"},
		V6Guarded: true, V6Static: true, V6Servers: []string{"2001:db8::53"},
	}}}
	var v4, v6 bool
	ops := dnsGuardOps{
		setV4:     func(string, []string, []string) error { v4 = true; return nil },
		setV6:     func(string, []string, []string) error { v6 = true; return nil },
		restoreV4: func(DNSGuardAdapter) error { return nil },
		restoreV6: func(DNSGuardAdapter) error { return nil },
		flush:     func() {},
	}
	if err := applyDNSGuardSnapshot(snap, path, ops); err != nil {
		t.Fatal(err)
	}
	if !v4 || !v6 {
		t.Fatalf("双栈字段未全部写入：v4=%v v6=%v", v4, v6)
	}
	raw, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(raw), `"version": 2`) || !strings.Contains(string(raw), "2001:db8::53") {
		t.Fatalf("快照元数据不完整：%v %s", err, raw)
	}
}
