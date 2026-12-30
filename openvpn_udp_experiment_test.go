package main

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
)

func TestOpenVPNExperimentalUDPDefaultsOffAndPersists(t *testing.T) {
	s := defaultSettings()
	if s.OpenVPNExperimentalUDP {
		t.Fatal("UDP 实验必须默认关闭")
	}
	o := defaultConnectOptions(protoWG, false, false)
	s.apply(&o)
	if o.openvpnAllowUDP {
		t.Fatal("默认设置不应把 openvpnAllowUDP 传给连接")
	}
	s.OpenVPNExperimentalUDP = true
	s.apply(&o)
	if !o.openvpnAllowUDP {
		t.Fatal("显式开启 UDP 实验后未传给连接选项")
	}
}

func TestOpenVPNUDPFilterAndPickerOptIn(t *testing.T) {
	t.Setenv("WARP_CLIENT_HOME", t.TempDir())
	tcp := vpnGateNode{IP: "203.0.113.10", Port: 443, Proto: "tcp", CountryShort: "JP",
		Profile: "client\nproto tcp\nremote 203.0.113.10 443\n"}
	udp := vpnGateNode{IP: "203.0.113.11", Port: 1194, Proto: "udp", CountryShort: "JP",
		Profile: "client\nproto udp\nremote 203.0.113.11 1194\n"}
	m := newNatModel()
	m.proto = protoAWG
	m.vpnNodes = []vpnGateNode{tcp, udp}
	m.vpnCountries = vpnGateCountries(m.vpnNodes)
	u := &natUI{m: m}

	if got := u.vpnNodesIn("JP"); len(got) != 1 || got[0].id() != tcp.id() {
		t.Fatalf("UDP 实验关闭时选择器应只显示 TCP：%v", idsOf(got))
	}
	if got := u.vpnVisibleCountries(); len(got) != 1 || got[0].Count != 1 {
		t.Fatalf("UDP 实验关闭时国家计数应排除隐藏节点：%+v", got)
	}

	saved := defaultSettings()
	saved.OpenVPNExperimentalUDP = true
	if err := saveSettings(saved); err != nil {
		t.Fatalf("保存设置：%v", err)
	}
	m.set = loadSettings()
	if !m.set.OpenVPNExperimentalUDP {
		t.Fatal("UDP 实验开关未从设置恢复")
	}
	if got := u.vpnNodesIn("JP"); len(got) != 2 {
		t.Fatalf("UDP 实验开启后应同时显示 TCP/UDP：%v", idsOf(got))
	}
	if got := u.vpnVisibleCountries(); len(got) != 1 || got[0].Count != 2 {
		t.Fatalf("UDP 实验开启后国家计数应包含 UDP：%+v", got)
	}

	// 固定 UDP 节点后关闭实验过滤，必须同时清除 pin，避免旧设置绕过默认
	// 安全边界；重新开启开关应落盘为 true。
	savePinnedRelay(udp)
	m.set.OpenVPNNode = udp.id()
	u.action("vpnudp")
	if m.set.OpenVPNExperimentalUDP || m.set.OpenVPNNode != "" {
		t.Fatalf("关闭 UDP 实验未清理协议状态：udp=%v pin=%q", m.set.OpenVPNExperimentalUDP, m.set.OpenVPNNode)
	}
	if _, ok := loadPinnedRelay(udp.id()); ok {
		t.Fatal("关闭 UDP 实验后仍残留 UDP 固定节点记录")
	}
	u.action("vpnudp")
	if !m.set.OpenVPNExperimentalUDP {
		t.Fatal("再次点击未开启 UDP 实验")
	}
}

func TestVolunteerVPNGatePrivacyWarning(t *testing.T) {
	if volunteerExitRiskLeft != "出口资源含自愿者提供端点连接" ||
		volunteerExitRiskRight != "请注意个人隐私的保护。" {
		t.Fatalf("隐私提示文案不符合要求：left=%q right=%q", volunteerExitRiskLeft, volunteerExitRiskRight)
	}
	m := &natModel{connected: true, openvpn: true,
		status: clientState{Connected: true, OpenVPNMode: true}}
	if !m.displayedVolunteerExitRisk() {
		t.Fatal("稳定 VPN Gate 会话应显示公共中继隐私提示")
	}
	m.status.OpenVPNMode = false
	m.status.PsiphonMode = true
	if m.displayedVolunteerExitRisk() {
		t.Fatal("Psiphon 会话不应显示 VPN Gate 志愿者提示")
	}
	m = &natModel{connecting: true, openvpn: true}
	if !m.displayedVolunteerExitRisk() {
		t.Fatal("目标为 VPN Gate 的连接中也应显示隐私提示")
	}
	if strings.TrimSpace(volunteerExitRiskLeft) == "" {
		t.Fatal("左侧提示为空")
	}
}

// TestOpenVPNUDPProbeRequiresOptIn 验证手动延迟测试也遵守同一个实验开关；
// 默认路径在启动任何探针核心之前就结束，不产生网络或端口副作用。
func TestOpenVPNUDPProbeRequiresOptIn(t *testing.T) {
	cfg := DefaultProbeConfig()
	out := runOneProbe(context.Background(), cfg, ProbeNode{ID: "jp-udp", Proto: "udp"}, 0, 0, &atomic.Int64{})
	if out.Err == nil || !strings.Contains(out.Err.Error(), "UDP实验") {
		t.Fatalf("默认延迟测试未拦截 UDP：%+v", out)
	}
}
