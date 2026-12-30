package main

import (
	"context"
	"errors"
	"net"
	"testing"
)

func TestHomeNoticesForConnectFailures(t *testing.T) {
	m := &natModel{proto: protoAWG, openvpn: true}
	m.recordConnectFailure(errNoEndpointResource, false)
	if !m.noticeActive() || m.notice.kind != homeNoticeNoEndpoint {
		t.Fatal("无端点资源应进入首页橙色提示态")
	}
	if got, want := m.noticeMessage(), "AWG+OpenVPN：该协议或协议组合无可用资源，请换协议再试"; got != want {
		t.Fatalf("提示=%q，期望 %q", got, want)
	}
	m.clearHomeNotice()
	m.recordConnectFailure(errHostOffline, false)
	if got := m.noticeMessage(); got != "本机没有连接互联网，请先联网后再试。" {
		t.Fatalf("离线提示=%q", got)
	}
	m.clearHomeNotice()
	m.recordConnectFailure(errors.New("other failure"), false)
	if m.noticeActive() {
		t.Fatal("普通连接错误不应冒充端口不足或离线")
	}
	m.recordConnectFailure(errNoEndpointResource, true)
	if m.noticeActive() {
		t.Fatal("订阅节点失败不应显示 WARP 协议端口提示")
	}
}

func TestHostNetworkPreflight(t *testing.T) {
	oldIf, oldAddr, oldDial, oldTargets := hostListInterfaces, hostListAddrs, hostDialInternet, hostInternetTargets
	defer func() {
		hostListInterfaces, hostListAddrs, hostDialInternet, hostInternetTargets = oldIf, oldAddr, oldDial, oldTargets
	}()
	up := []net.Interface{{Index: 1, Name: "eth0", Flags: net.FlagUp}}
	linkLocal := []net.Addr{&net.IPNet{IP: net.ParseIP("169.254.1.1"), Mask: net.CIDRMask(16, 32)}}
	private := []net.Addr{&net.IPNet{IP: net.ParseIP("192.168.1.20"), Mask: net.CIDRMask(24, 32)}}
	calls := 0
	hostListInterfaces = func() ([]net.Interface, error) { return up, nil }
	hostListAddrs = func() ([]net.Addr, error) { return linkLocal, nil }
	hostDialInternet = func(context.Context, string) error { calls++; return nil }
	if err := ensureHostOnline(context.Background()); !errors.Is(err, errHostOffline) {
		t.Fatalf("只有链路本地地址应判离线，得到 %v", err)
	}
	if calls != 0 {
		t.Fatal("没有有效地址时不应发起外网探测")
	}
	hostListInterfaces = func() ([]net.Interface, error) { return nil, nil }
	hostListAddrs = func() ([]net.Addr, error) { return private, nil }
	if err := ensureHostOnline(context.Background()); !errors.Is(err, errHostOffline) {
		t.Fatalf("没有活动接口应判离线，得到 %v", err)
	}

	hostListInterfaces = func() ([]net.Interface, error) { return up, nil }
	hostListAddrs = func() ([]net.Addr, error) { return private, nil }
	hostInternetTargets = []string{"a", "b"}
	hostDialInternet = func(context.Context, string) error { return errors.New("unreachable") }
	if err := ensureHostOnline(context.Background()); !errors.Is(err, errHostOffline) {
		t.Fatalf("全部外网探测失败应判离线，得到 %v", err)
	}
	hostDialInternet = func(context.Context, string) error { return nil }
	if err := ensureHostOnline(context.Background()); err != nil {
		t.Fatalf("有活动接口和可达目标应在线，得到 %v", err)
	}
}
