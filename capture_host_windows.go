package main

import (
	"fmt"
	"net"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// verifyRunningTunAdapter 在连接返回成功前向操作系统确认本次 TUN 适配器确实
// 已运行，并核对默认路由指向该接口。这里使用标准网络接口表和只读转发表，
// 不依赖可能因系统版本或本地化差异返回非零的 pnputil 文本输出，也不会修改、
// 重启或删除任何适配器。
func verifyRunningTunAdapter(name string) error {
	name = strings.TrimSpace(name)
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return fmt.Errorf("查找 TUN 接口 %q 失败：%w", name, err)
	}
	if iface.Flags&net.FlagUp == 0 {
		return fmt.Errorf("TUN 接口 %q 存在但未处于 Up 状态", name)
	}
	routes, err := hostForwardRoutes()
	if err != nil {
		return fmt.Errorf("读取系统转发表失败：%w", err)
	}
	return confirmTunDefaultRoutes(uint32(iface.Index), routes)
}

// hostForwardRoutes 只读获取 IPv4 与 IPv6 转发表，提取接口索引、地址族和前缀。
func hostForwardRoutes() ([]routeObservation, error) {
	var out []routeObservation
	for _, family := range []uint16{routeFamilyIPv4, routeFamilyIPv6} {
		rows, err := forwardRoutesForFamily(family)
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
	}
	return out, nil
}

func forwardRoutesForFamily(family uint16) ([]routeObservation, error) {
	var table *windows.MibIpForwardTable2
	if err := windows.GetIpForwardTable2(family, &table); err != nil {
		return nil, err
	}
	if table == nil {
		return nil, fmt.Errorf("系统返回空的转发表")
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))
	rows := table.Rows()
	out := make([]routeObservation, 0, len(rows))
	for _, row := range rows {
		out = append(out, routeObservation{
			interfaceIndex: row.InterfaceIndex,
			family:         row.DestinationPrefix.Prefix.Family,
			prefixLength:   row.DestinationPrefix.PrefixLength,
		})
	}
	return out, nil
}
