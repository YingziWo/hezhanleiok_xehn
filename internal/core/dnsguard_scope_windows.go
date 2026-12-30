package core

import (
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	dnsRouteIPv4 uint8 = 1 << iota
	dnsRouteIPv6
)

// 只把现实上网会经过的物理/移动上行纳入 DNS 守护。原实现遍历所有 Up 的
// 非回环接口，会连带修改 Hyper-V、Docker、其它 VPN 或虚拟交换机的解析器；
// 即便这些接口不承载默认路由，也会给宿主其它软件留下不必要的全局变更。
// 允许的 IfType 覆盖以太网、PPP、Wi-Fi 与 WWAN；隧道和典型虚拟类型不进入。
func dnsGuardPhysicalType(ifType uint32) bool {
	switch ifType {
	case 6, 23, 71, 243, 244:
		return true
	default:
		return false
	}
}

func dnsGuardExcludedAlias(alias, tunName string) bool {
	return alias == tunName || strings.HasPrefix(alias, "XEHN-")
}

func dnsGuardKnownVirtual(a adapterRef) bool {
	s := strings.ToLower(a.Description + " " + a.Alias)
	for _, marker := range []string{
		"hyper-v", "vethernet", "virtual", "vmware", "virtualbox", "docker",
		"wsl", "tap-windows", "wintun", "wireguard", "zerotier", "tailscale",
		"loopback", "npcap",
	} {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}

// selectDNSGuardAdapters 是作用域的唯一选择规则：接口必须属于物理/移动
// 上行类型，并且当前持有 IPv4 或 IPv6 默认路由。没有默认路由的适配器不能
// 把查询送往公网，跳过它既减少宿主改动，也避免触碰其它 VPN 的虚拟网卡。
func selectDNSGuardAdapters(adapters []adapterRef, defaultRoutes map[uint32]uint8, tunName string) []adapterRef {
	out := make([]adapterRef, 0, 2)
	for _, a := range adapters {
		if dnsGuardExcludedAlias(a.Alias, tunName) || dnsGuardKnownVirtual(a) || !dnsGuardPhysicalType(a.IfType) {
			continue
		}
		if defaultRoutes[a.IfIndex] == 0 {
			continue
		}
		out = append(out, a)
	}
	return out
}

// defaultRouteBitsByInterface 只读查询 IPv4/IPv6 默认路由（前缀长度 0），
// 返回每个接口索引承载的地址族。它不修改路由，也不启动额外常驻线程。
func defaultRouteBitsByInterface() (map[uint32]uint8, error) {
	out := map[uint32]uint8{}
	for _, spec := range []struct {
		family uint16
		bit    uint8
	}{{2, dnsRouteIPv4}, {23, dnsRouteIPv6}} {
		var table *windows.MibIpForwardTable2
		if err := windows.GetIpForwardTable2(spec.family, &table); err != nil {
			return nil, err
		}
		if table == nil {
			continue
		}
		rows := table.Rows()
		for _, row := range rows {
			if row.DestinationPrefix.PrefixLength == 0 {
				out[row.InterfaceIndex] |= spec.bit
			}
		}
		windows.FreeMibTable(unsafe.Pointer(table))
	}
	return out, nil
}
