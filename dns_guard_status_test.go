package main

import (
	"errors"
	"strings"
	"testing"
)

func TestClassifyDNSGuardUI(t *testing.T) {
	cases := []struct {
		name      string
		snapshot  bool
		connected bool
		tun       bool
		warn      string
		want      dnsGuardUIState
	}{
		{"TUN已生效", true, true, true, "", dnsGuardUIActive},
		{"已连接但守护未生效", false, true, true, "DNS 守护未完全生效：权限不足", dnsGuardUIFailed},
		{"异常退出留下快照", true, false, true, "", dnsGuardUIResidual},
		{"运行中发现RA残留", true, true, true, "DNS 守护未完全生效：DNS 守护出现残留", dnsGuardUIResidual},
		{"TUN尚未连接", false, false, true, "", dnsGuardUIPending},
		{"TUN无需守护无快照", false, true, true, "", dnsGuardUIUnneeded},
		{"系统代理模式", false, true, false, "", dnsGuardUIOff},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyDNSGuardUI(tc.snapshot, tc.connected, tc.tun, tc.warn); got != tc.want {
				t.Fatalf("状态=%v，期望 %v", got, tc.want)
			}
		})
	}
}

func TestDNSGuardFailureMarksResidual(t *testing.T) {
	cause := errors.New("恢复命令失败")
	got := (&dnsGuardFailure{err: cause, residual: true}).Error()
	if !strings.Contains(got, "DNS 守护残留") || !strings.Contains(got, cause.Error()) {
		t.Fatalf("残留错误文案不完整：%q", got)
	}
	var failure *dnsGuardFailure
	wrapped := error(&dnsGuardFailure{err: cause, residual: false})
	if !errors.As(wrapped, &failure) || !errors.Is(wrapped, cause) {
		t.Fatal("dnsGuardFailure 应可解包原始错误")
	}
}
