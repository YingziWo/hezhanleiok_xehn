package main

import "strings"

type dnsGuardUIState uint8

const (
	dnsGuardUIOff dnsGuardUIState = iota
	dnsGuardUIPending
	dnsGuardUIUnneeded
	dnsGuardUIActive
	dnsGuardUIFailed
	dnsGuardUIResidual
)

// classifyDNSGuardUI 只依赖可观察证据：快照是否存在、当前是否已连接 TUN、
// CaptureWarn 是否带 DNS 守护原因。设置页据此显示“已生效/未生效/有残留”，
// 不在绘制线程里重新探测或修改宿主。
func classifyDNSGuardUI(snapshotPresent, connected, tun bool, captureWarn string) dnsGuardUIState {
	hasDNSWarn := strings.Contains(captureWarn, "DNS 守护")
	if snapshotPresent {
		if connected && tun && !hasDNSWarn {
			return dnsGuardUIActive
		}
		return dnsGuardUIResidual
	}
	if connected && tun {
		if hasDNSWarn {
			return dnsGuardUIFailed
		}
		return dnsGuardUIUnneeded
	}
	if tun {
		return dnsGuardUIPending
	}
	return dnsGuardUIOff
}
