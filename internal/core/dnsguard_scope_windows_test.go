package core

import "testing"

func TestSelectDNSGuardAdaptersLimitsToPhysicalDefaultRoutes(t *testing.T) {
	adapters := []adapterRef{
		{Alias: "Ethernet", GUID: "eth", IfIndex: 10, IfType: 6},
		{Alias: "Wi-Fi", GUID: "wifi", IfIndex: 11, IfType: 71},
		{Alias: "WWAN", GUID: "wwan", IfIndex: 12, IfType: 243},
		{Alias: "vEthernet (Default Switch)", GUID: "hyperv", IfIndex: 20, IfType: 6},
		{Alias: "Other VPN", GUID: "vpn", IfIndex: 21, IfType: 131},
		{Alias: "XEHN-abc", GUID: "xehn", IfIndex: 22, IfType: 6},
		{Alias: "Tunnel Test", GUID: "tun", IfIndex: 23, IfType: 6},
	}
	routes := map[uint32]uint8{
		10: dnsRouteIPv4,
		11: dnsRouteIPv4 | dnsRouteIPv6,
		12: dnsRouteIPv6,
		20: dnsRouteIPv4, // 即便有默认路由，隧道类型仍不得进入
		21: dnsRouteIPv4,
		22: dnsRouteIPv4,
		23: dnsRouteIPv4,
	}
	got := selectDNSGuardAdapters(adapters, routes, "Tunnel Test")
	want := []string{"Ethernet", "Wi-Fi", "WWAN"}
	if len(got) != len(want) {
		t.Fatalf("选中适配器=%v，期望仅物理/移动默认路由接口 %v", got, want)
	}
	for i := range want {
		if got[i].Alias != want[i] {
			t.Fatalf("第 %d 个适配器=%q，期望 %q", i, got[i].Alias, want[i])
		}
	}
	// 没有默认路由的 Hyper-V 虚拟交换机永远不应进入 DNS 守护范围。
	delete(routes, 20)
	if got := selectDNSGuardAdapters(adapters, routes, "Tunnel Test"); len(got) != 3 {
		t.Fatalf("无默认路由的虚拟适配器不应被选中：%v", got)
	}
}

func TestDNSGuardOnlyUsesReachableTunnelPeer(t *testing.T) {
	if len(dnsGuardResolvers) != 1 || dnsGuardResolvers[0] != tunGatewayIPv4 {
		t.Fatalf("IPv4 守护应只保留确定转发进 WinTUN 的 %s，得到 %v", tunGatewayIPv4, dnsGuardResolvers)
	}
	if len(dnsGuardResolversV6) != 1 || dnsGuardResolversV6[0] != tunGatewayIPv6 {
		t.Fatalf("IPv6 守护应只保留 %s，得到 %v", tunGatewayIPv6, dnsGuardResolversV6)
	}
}
