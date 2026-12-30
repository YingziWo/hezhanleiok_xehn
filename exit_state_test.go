package main

import "testing"

func TestClearIncompatibleExitsForChainedProtocols(t *testing.T) {
	for _, proto := range []string{protoWWarp, protoMASQUEMASQUE} {
		m := &natModel{
			set:     clientSettings{ConnMode: "warp"},
			openvpn: true,
			psiphon: false,
			proto:   protoAWG,
		}
		if !m.clearIncompatibleExits(proto) {
			t.Fatalf("%s 应清掉旧出口意图", proto)
		}
		if m.openvpn || m.psiphon {
			t.Fatalf("%s 仍残留出口开关：%+v", proto, m)
		}
	}

	plain := &natModel{set: clientSettings{ConnMode: "warp"}, openvpn: true}
	if plain.clearIncompatibleExits(protoWG) || !plain.openvpn {
		t.Fatal("普通底座选择不应清掉出口")
	}
	subscription := &natModel{set: clientSettings{ConnMode: "subscription"}, psiphon: true}
	if subscription.clearIncompatibleExits(protoWWarp) || !subscription.psiphon {
		t.Fatal("订阅模式的 exit 选择不能因遗留 WARP proto 被清除")
	}
}

// TestProtocolActionClearsAndPersistsExits 调用真实界面 action 的纯状态部分：
// 从 AWG+OpenVPN 选择 GOOL 后，内存模型与刚写出的设置都必须不再带出口。
// 不设置 connected，因此不会启动真实重连、核心或任何端口。
func TestProtocolActionClearsAndPersistsExits(t *testing.T) {
	t.Setenv("WARP_CLIENT_HOME", t.TempDir())
	m := newNatModel()
	m.proto = protoAWG
	m.openvpn = true
	m.psiphon = false
	m.set.ConnMode = "warp"
	m.set.IPFamily = famV4
	u := &natUI{m: m}
	u.action("proto:" + protoWWarp)
	if m.proto != protoWWarp {
		t.Fatalf("proto=%q，期望 wwarp", m.proto)
	}
	if m.openvpn || m.psiphon {
		t.Fatalf("切换到链式后仍残留出口：openvpn=%v psiphon=%v", m.openvpn, m.psiphon)
	}
	saved := loadSettings()
	if saved.Proto != protoWWarp || saved.OpenVPN || saved.Psiphon {
		t.Fatalf("持久化设置仍含不兼容出口：proto=%q openvpn=%v psiphon=%v", saved.Proto, saved.OpenVPN, saved.Psiphon)
	}
}

func TestSettingsNormalizeDropsExitsForChainedWARP(t *testing.T) {
	for _, proto := range []string{protoWWarp, protoMASQUEMASQUE} {
		s := defaultSettings()
		s.Proto = proto
		s.OpenVPN = true
		s.Psiphon = true
		s.IPFamily = famBoth
		s.normalize()
		if s.OpenVPN || s.Psiphon {
			t.Fatalf("%s 的旧设置仍保留出口：openvpn=%v psiphon=%v", proto, s.OpenVPN, s.Psiphon)
		}
		if s.IPFamily != famV4 {
			t.Fatalf("%s 的地址族未回落到 IPv4：%q", proto, s.IPFamily)
		}
	}

	sub := defaultSettings()
	sub.ConnMode = "subscription"
	sub.Proto = protoWWarp
	sub.Psiphon = true
	sub.normalize()
	if !sub.Psiphon {
		t.Fatal("订阅模式 Psiphon 出口不应被 WARP 链规则清除")
	}
}

// TestDisplayedExitUsesStableSessionState 验证首页提示在会话稳定时听实际
// state，而不是听可能过期的 UI 意图；切换过程中则显示用户刚选择的目标。
func TestDisplayedExitUsesStableSessionState(t *testing.T) {
	m := &natModel{
		connected: true,
		openvpn:   true,
		psiphon:   false,
		status: clientState{
			Connected:   true,
			OpenVPNMode: false,
			PsiphonMode: false,
		},
	}
	if got := m.displayedExitSelection(); got != exitSelectionDirect {
		t.Fatalf("裸底座实际会话应显示直连出口，得到 %v", got)
	}
	m.status.PsiphonMode = true
	if got := m.displayedExitSelection(); got != exitSelectionPsiphon {
		t.Fatalf("实际 Psiphon 会话应显示 Psiphon，得到 %v", got)
	}
	m.status.OpenVPNMode = true
	if got := m.displayedExitSelection(); got != exitSelectionOpenVPN {
		t.Fatalf("实际 OpenVPN 会话应显示 VPN Gate，得到 %v", got)
	}
	m.working = true
	m.openvpn = false
	m.status.OpenVPNMode = true
	if got := m.displayedExitSelection(); got != exitSelectionDirect {
		t.Fatalf("重连进行中应显示新目标而非旧会话，得到 %v", got)
	}
}
