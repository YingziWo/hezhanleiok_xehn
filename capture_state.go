package main

import (
	"fmt"
	"strings"
	"sync"
)

// tunLaunchMonitor 收集 mihomo 启动 TUN 入站时的失败日志。
//
// mihomo 创建 TUN 失败后仍可能继续提供 mixed-port，因此控制器就绪和隧道
// 数据面验证都可能通过。这里只做线程安全的日志观察，最终结论由
// classifyHostCapture 与适配器运行状态共同决定。
type tunLaunchMonitor struct {
	mu      sync.Mutex
	failure string
}

func (m *tunLaunchMonitor) observe(line string) {
	if m == nil {
		return
	}
	if !strings.Contains(line, "Start TUN listening error") &&
		!strings.Contains(line, "configure tun interface") {
		return
	}
	m.mu.Lock()
	m.failure = line
	m.mu.Unlock()
}

func (m *tunLaunchMonitor) failureLine() string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.failure
}

// hostCaptureInput 是一次连接结束后用于判断宿主机接管是否成功的全部证据。
// 它与系统调用分离，便于用纯单元测试覆盖每一条降级路径。
type hostCaptureInput struct {
	tunMode       bool
	noProxy       bool
	proxyErr      string
	tunLogErr     string
	tunAdapterErr string
	dnsGuardErr   string
}

type hostCaptureDecision struct {
	ready bool
	warn  string
}

// classifyHostCapture 区分“隧道已经承载流量”和“宿主机已被所选方式接管”。
//
// 系统代理只有写入并读回成功才算有效；TUN 必须同时没有启动失败日志、
// 存在运行中的 WinTUN 适配器，并且启用了 DNS 守护时守护成功。任何证据
// 缺失都按降级处理，避免界面把未经确认的接管显示为普通已连接。
func classifyHostCapture(in hostCaptureInput) hostCaptureDecision {
	if in.tunMode {
		switch {
		case in.tunLogErr != "":
			return hostCaptureDecision{warn: "TUN 网卡未就绪：" + in.tunLogErr}
		case in.tunAdapterErr != "":
			return hostCaptureDecision{warn: "TUN 接管未确认：" + in.tunAdapterErr}
		case in.dnsGuardErr != "":
			return hostCaptureDecision{warn: "DNS 守护未完全生效：" + in.dnsGuardErr}
		default:
			return hostCaptureDecision{ready: true}
		}
	}
	if in.noProxy {
		return hostCaptureDecision{warn: "未启用系统代理或 TUN，应用需手动使用本地代理端口"}
	}
	if in.proxyErr != "" {
		return hostCaptureDecision{warn: "系统代理未接管：" + in.proxyErr}
	}
	return hostCaptureDecision{ready: true}
}

const (
	routeFamilyIPv4 uint16 = 2
	routeFamilyIPv6 uint16 = 23
)

// routeObservation 是核对默认路由归属所需的最小转发表字段。
type routeObservation struct {
	interfaceIndex uint32
	family         uint16
	prefixLength   uint8
}

// confirmTunDefaultRoutes 要求本次 TUN 接口拥有 IPv4 默认路由；如果系统存在
// IPv6 默认路由，则它也必须有一份指向本次 TUN，否则 IPv6 会绕过隧道。
// 纯 IPv4 主机没有任何 IPv6 默认路由时属于正常环境，不能仅因缺少 IPv6 路由
// 就把已经工作的 TUN 接管误判为失败。
func confirmTunDefaultRoutes(interfaceIndex uint32, routes []routeObservation) error {
	if interfaceIndex == 0 {
		return fmt.Errorf("TUN 接口索引无效")
	}
	var tunV4, tunV6, otherV6 bool
	for _, route := range routes {
		if route.prefixLength != 0 {
			continue
		}
		if route.interfaceIndex == interfaceIndex {
			switch route.family {
			case routeFamilyIPv4:
				tunV4 = true
			case routeFamilyIPv6:
				tunV6 = true
			}
			continue
		}
		if route.family == routeFamilyIPv6 {
			otherV6 = true
		}
	}
	switch {
	case !tunV4:
		return fmt.Errorf("本次 TUN 接口缺少 IPv4 默认路由")
	case otherV6 && !tunV6:
		return fmt.Errorf("系统存在 IPv6 默认路由，但本次 TUN 接口没有承接 IPv6 默认路由")
	default:
		return nil
	}
}

type connectFace uint8

const (
	connectFaceIdle connectFace = iota
	connectFaceConnecting
	connectFaceConnected
	connectFaceDegraded
	connectFaceCancelling
	connectFaceDisconnecting
)

type connectFaceInput struct {
	connected    bool
	connecting   bool
	working      bool
	cancelling   bool
	captureReady bool
	proxyLost    bool
}

// classifyConnectFace 把后台状态映射为按钮与侧栏共用的唯一显示状态。
// 绿色只属于隧道已验证且宿主机接管仍有效的 connectFaceConnected。
func classifyConnectFace(in connectFaceInput) connectFace {
	active := in.connecting || in.working
	switch {
	case active && in.cancelling:
		return connectFaceCancelling
	case active && !in.connecting:
		return connectFaceDisconnecting
	case active:
		return connectFaceConnecting
	case in.connected && (!in.captureReady || in.proxyLost):
		return connectFaceDegraded
	case in.connected:
		return connectFaceConnected
	default:
		return connectFaceIdle
	}
}
