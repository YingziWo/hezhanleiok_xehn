package main

type exitSelection uint8

const (
	exitSelectionDirect exitSelection = iota
	exitSelectionPsiphon
	exitSelectionOpenVPN
)

func exitSelectionFromFlags(openvpn, psiphon bool) exitSelection {
	if openvpn {
		return exitSelectionOpenVPN
	}
	if psiphon {
		return exitSelectionPsiphon
	}
	return exitSelectionDirect
}

// clearIncompatibleExits 在 WARP 模式选中链式协议时清除不能叠加的出口意图。
// 订阅模式不使用 WARP 协议枚举作为底座，因此保留其出口选择。
func (m *natModel) clearIncompatibleExits(proto string) bool {
	if m == nil || m.set.ConnMode == "subscription" || !protoChained(proto) {
		return false
	}
	changed := m.openvpn || m.psiphon
	m.openvpn = false
	m.psiphon = false
	return changed
}

// displayedExitSelection 决定首页出口提示应展示什么。连接稳定时以 state
// 记录的实际会话出口为准，避免意图字段或旧 UI 标志把裸隧道说成仍在走
// VPN Gate/Psiphon；切换进行中则展示用户刚选的目标出口。
func (m *natModel) displayedExitSelection() exitSelection {
	if m == nil {
		return exitSelectionDirect
	}
	if m.connected && m.status.Connected && !m.working && !m.connecting {
		return exitSelectionFromFlags(m.status.OpenVPNMode, m.status.PsiphonMode)
	}
	return exitSelectionFromFlags(m.openvpn, m.psiphon)
}

// displayedVolunteerExitRisk 只在首页计时阶段实际展示 VPN Gate 出口时
// 返回 true。稳定态听 state，切换中听新目标；裸 WARP 和 Psiphon 不显示
// VPN Gate 的志愿者中继隐私提示。
func (m *natModel) displayedVolunteerExitRisk() bool {
	return m != nil && m.displayedExitSelection() == exitSelectionOpenVPN
}
