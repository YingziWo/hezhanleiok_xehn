package main

import (
	"strings"
	"testing"
)

// TestClassifyHostCapture 验证“隧道已通”之后各条宿主机接管路径的结论。
// 只有真实写入/确认成功的路径才能得到 ready=true。
func TestClassifyHostCapture(t *testing.T) {
	tests := []struct {
		name      string
		in        hostCaptureInput
		wantReady bool
		wantWarn  string
	}{
		{
			name:      "系统代理写入并读回成功",
			in:        hostCaptureInput{},
			wantReady: true,
		},
		{
			name:     "系统代理写入被拦截",
			in:       hostCaptureInput{proxyErr: "Access is denied"},
			wantWarn: "系统代理未接管：Access is denied",
		},
		{
			name:     "手动代理模式没有接管宿主机",
			in:       hostCaptureInput{noProxy: true},
			wantWarn: "应用需手动使用本地代理端口",
		},
		{
			name:      "TUN 运行且 DNS 守护成功",
			in:        hostCaptureInput{tunMode: true, noProxy: true},
			wantReady: true,
		},
		{
			name:     "TUN 核心报告网卡创建失败",
			in:       hostCaptureInput{tunMode: true, noProxy: true, tunLogErr: "configure tun interface: access denied"},
			wantWarn: "TUN 网卡未就绪：configure tun interface: access denied",
		},
		{
			name:     "TUN 没有运行中的适配器",
			in:       hostCaptureInput{tunMode: true, noProxy: true, tunAdapterErr: "未发现运行中的 WinTUN 适配器"},
			wantWarn: "TUN 接管未确认：未发现运行中的 WinTUN 适配器",
		},
		{
			name:     "TUN 已起但 DNS 守护失败",
			in:       hostCaptureInput{tunMode: true, noProxy: true, dnsGuardErr: "仍存在可能绕过隧道的 IPv6 解析器"},
			wantWarn: "DNS 守护未完全生效：仍存在可能绕过隧道的 IPv6 解析器",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := classifyHostCapture(tt.in)
			if got.ready != tt.wantReady {
				t.Fatalf("ready=%v，期望 %v；warn=%q", got.ready, tt.wantReady, got.warn)
			}
			if tt.wantWarn == "" {
				if got.warn != "" {
					t.Fatalf("成功路径不应带降级原因，得到 %q", got.warn)
				}
				return
			}
			if !strings.Contains(got.warn, tt.wantWarn) {
				t.Fatalf("warn=%q，应包含 %q", got.warn, tt.wantWarn)
			}
		})
	}
}

// TestTunLaunchMonitor 验证只有关键的 TUN 启动错误会令状态降级，普通核心
// 日志和 nil 观察器不会影响连接结果。
func TestTunLaunchMonitor(t *testing.T) {
	var nilMonitor *tunLaunchMonitor
	nilMonitor.observe("Start TUN listening error")
	if got := nilMonitor.failureLine(); got != "" {
		t.Fatalf("nil 观察器不应记录内容，得到 %q", got)
	}

	monitor := &tunLaunchMonitor{}
	monitor.observe("level=info msg=normal traffic")
	if got := monitor.failureLine(); got != "" {
		t.Fatalf("普通日志不应触发降级，得到 %q", got)
	}
	const failure = "level=error msg=\"Start TUN listening error: access denied\""
	monitor.observe(failure)
	if got := monitor.failureLine(); got != failure {
		t.Fatalf("未保留 TUN 创建失败日志：得到 %q", got)
	}
}

// TestConfirmTunDefaultRoutes 验证本次 TUN 至少承接 IPv4 默认路由；系统存在
// IPv6 默认路由时，TUN 也必须承接 IPv6，而纯 IPv4 环境不能因此被误判。
func TestConfirmTunDefaultRoutes(t *testing.T) {
	const tunIndex = 42
	v4Default := routeObservation{interfaceIndex: tunIndex, family: routeFamilyIPv4, prefixLength: 0}
	v6Default := routeObservation{interfaceIndex: tunIndex, family: routeFamilyIPv6, prefixLength: 0}
	if err := confirmTunDefaultRoutes(tunIndex, []routeObservation{v4Default, v6Default}); err != nil {
		t.Fatalf("IPv4 与 IPv6 默认路由都指向 TUN 时应通过，得到 %v", err)
	}
	if err := confirmTunDefaultRoutes(tunIndex, []routeObservation{v4Default}); err != nil {
		t.Fatalf("纯 IPv4 主机只有 TUN 的 IPv4 默认路由时应通过，得到 %v", err)
	}
	otherV6 := routeObservation{interfaceIndex: 7, family: routeFamilyIPv6, prefixLength: 0}
	if err := confirmTunDefaultRoutes(tunIndex, []routeObservation{v4Default, otherV6}); err == nil || !strings.Contains(err.Error(), "IPv6") {
		t.Fatalf("系统已有 IPv6 默认路由却未由 TUN 承接时必须降级，得到 %v", err)
	}
	if err := confirmTunDefaultRoutes(tunIndex, []routeObservation{v6Default}); err == nil || !strings.Contains(err.Error(), "IPv4") {
		t.Fatalf("缺少 IPv4 默认路由时应明确指出，得到 %v", err)
	}
	otherIface := []routeObservation{
		{interfaceIndex: 7, family: routeFamilyIPv4, prefixLength: 0},
		{interfaceIndex: 7, family: routeFamilyIPv6, prefixLength: 0},
	}
	if err := confirmTunDefaultRoutes(tunIndex, otherIface); err == nil {
		t.Fatal("其他网卡的默认路由不能证明本次 TUN 已接管")
	}
	hostOnly := []routeObservation{
		{interfaceIndex: tunIndex, family: routeFamilyIPv4, prefixLength: 24},
		{interfaceIndex: tunIndex, family: routeFamilyIPv6, prefixLength: 64},
	}
	if err := confirmTunDefaultRoutes(tunIndex, hostOnly); err == nil {
		t.Fatal("非零前缀的链路内路由不能冒充默认路由")
	}
	if err := confirmTunDefaultRoutes(0, []routeObservation{v4Default, v6Default}); err == nil {
		t.Fatal("接口索引为 0 时必须按未确认处理")
	}
}

// TestClassifyConnectFace 锁定首页按钮与侧栏的状态映射。尤其验证隧道
// 已连通但接管失败、代理后来被抢占时，都不能进入绿色已连接态。
func TestClassifyConnectFace(t *testing.T) {
	tests := []struct {
		name string
		in   connectFaceInput
		want connectFace
	}{
		{name: "空闲", in: connectFaceInput{}, want: connectFaceIdle},
		{name: "蓝色连接中", in: connectFaceInput{connecting: true, working: true}, want: connectFaceConnecting},
		{name: "橙色取消中", in: connectFaceInput{connected: false, connecting: true, working: true, cancelling: true}, want: connectFaceCancelling},
		{name: "橙色断开中", in: connectFaceInput{connected: true, working: true, captureReady: true}, want: connectFaceDisconnecting},
		{name: "隧道与接管都成功才绿色", in: connectFaceInput{connected: true, captureReady: true}, want: connectFaceConnected},
		{name: "代理写入失败时隧道虽通仍降级", in: connectFaceInput{connected: true, captureReady: false}, want: connectFaceDegraded},
		{name: "成功后代理被抢占则降级", in: connectFaceInput{connected: true, captureReady: true, proxyLost: true}, want: connectFaceDegraded},
		{name: "旧状态缺少接管确认按降级显示", in: connectFaceInput{connected: true}, want: connectFaceDegraded},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := classifyConnectFace(tt.in); got != tt.want {
				t.Fatalf("状态=%v，期望 %v", got, tt.want)
			}
		})
	}
}
