package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOpenVPNUDPOnlyDefaultsOffAndPersists(t *testing.T) {
	s := defaultSettings()
	if s.OpenVPNUDPOnly {
		t.Fatal("正式 UDP 模式也必须默认关闭")
	}
	o := defaultConnectOptions(protoWG, false, false)
	s.apply(&o)
	if o.openvpnAllowUDP {
		t.Fatal("默认设置不应把 openvpnAllowUDP 传给连接")
	}
	s.OpenVPNUDPOnly = true
	s.apply(&o)
	if !o.openvpnAllowUDP {
		t.Fatal("显式开启 UDP 模式后未传给连接选项")
	}
}

func TestOpenVPNUDPOnlyPickerAndDedicatedPool(t *testing.T) {
	t.Setenv("WARP_CLIENT_HOME", t.TempDir())
	tcp := vpnGateNode{IP: "203.0.113.10", Port: 443, Proto: "tcp", CountryShort: "JP",
		Profile: "client\nproto tcp\nremote 203.0.113.10 443\n"}
	udp := vpnGateNode{IP: "203.0.113.11", Port: 1194, Proto: "udp", CountryShort: "JP",
		Profile: "client\nproto udp\nremote 203.0.113.11 1194\n"}
	saveVPNGateCache([]vpnGateNode{tcp, udp})
	m := newNatModel()
	m.proto = protoAWG
	// 本用例只验证“筛选并写专用文件”；关闭速度排序，避免触发新的后台自动测速刷新。
	// 自动测速与开关联动另由 vpngate_udp_rank_test.go 的纯逻辑用例覆盖。
	m.set.EndpointRank = rankPing
	m.vpnNodes = []vpnGateNode{tcp, udp}
	m.vpnCountries = vpnGateCountries(m.vpnNodes)
	u := &natUI{m: m}

	if got := u.vpnNodesIn("JP"); len(got) != 1 || got[0].id() != tcp.id() {
		t.Fatalf("UDP 模式关闭时选择器应只显示 TCP：%v", idsOf(got))
	}
	if got := u.vpnVisibleCountries(); len(got) != 1 || got[0].Count != 1 {
		t.Fatalf("UDP 模式关闭时国家计数应排除隐藏节点：%+v", got)
	}

	// 打开正式模式：先从已扫描的混合列表剔除 TCP，再把 UDP 结果写入专用
	// 文件并切换当前选择器到该专用池。
	u.action("vpnudp")
	if !m.set.OpenVPNUDPOnly {
		t.Fatal("UDP 模式开关未开启并持久化")
	}
	if got := u.vpnNodesIn("JP"); len(got) != 1 || got[0].id() != udp.id() {
		t.Fatalf("UDP 模式开启后选择器应只显示 UDP：%v", idsOf(got))
	}
	if got := u.vpnVisibleCountries(); len(got) != 1 || got[0].Count != 1 {
		t.Fatalf("UDP 模式开启后国家计数应只包含 UDP：%+v", got)
	}
	if got, _ := loadVPNGateCacheFor(true); len(got) != 1 || got[0].id() != udp.id() {
		t.Fatalf("专用 UDP 端点文件内容错误：%v", idsOf(got))
	}
	udpPath, err := vpnGateCachePathFor(true)
	if err != nil {
		t.Fatalf("解析专用 UDP 文件路径：%v", err)
	}
	raw, err := os.ReadFile(udpPath)
	if err != nil {
		t.Fatalf("专用 UDP 端点文件未创建：%v", err)
	}
	if !strings.Contains(string(raw), `"scope": "udp"`) || strings.Contains(string(raw), tcp.IP) {
		t.Fatalf("专用 UDP 文件未限定 UDP scope 或混入 TCP：%s", raw)
	}

	// UDP pin 在当前模式有效；切换传输模式时必须清除，防止另一协议池继承。
	savePinnedRelay(udp)
	m.set.OpenVPNNode = udp.id()
	u.action("vpnudp")
	if m.set.OpenVPNUDPOnly || m.set.OpenVPNNode != "" {
		t.Fatalf("关闭 UDP 模式未清理协议状态：udp=%v pin=%q", m.set.OpenVPNUDPOnly, m.set.OpenVPNNode)
	}
	if _, ok := loadPinnedRelay(udp.id()); ok {
		t.Fatal("关闭 UDP 模式后仍残留 UDP 固定节点记录")
	}
	u.action("vpnudp")
	if !m.set.OpenVPNUDPOnly {
		t.Fatal("再次点击未开启 UDP 模式")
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

// TestOpenVPNUDPProbeRequiresOptIn 验证手动延迟测试也遵守正式模式开关；
// 默认路径在启动任何探针核心之前就结束，不产生网络或端口副作用。
func TestOpenVPNUDPProbeRequiresOptIn(t *testing.T) {
	cfg := DefaultProbeConfig()
	out := runOneProbe(context.Background(), cfg, ProbeNode{ID: "jp-udp", Proto: "udp"}, 0, 0, &atomic.Int64{})
	if out.Err == nil || !strings.Contains(out.Err.Error(), "UDP模式") {
		t.Fatalf("默认延迟测试未拦截 UDP：%+v", out)
	}
}

// TestOpenVPNTCPPortProbeExcludedForUDP 固定本次现场缺陷的判定边界：
// 现有 probeRelayThroughCarrier 走的是 TCP SOCKS CONNECT，只能辅助判断
// TCP 中继；UDP 中继即使 TCP 端口可连，也不能据此提前停止其余底座或
// 缩短后续握手窗口。真实可用性必须由 OpenVPN UDP 握手与数据面决定。
func TestOpenVPNTCPPortProbeExcludedForUDP(t *testing.T) {
	if !openvpnTCPPortProbeApplies("tcp") || !openvpnTCPPortProbeApplies(" TCP ") {
		t.Fatal("TCP 中继应继续允许现有 TCP 端口探测")
	}
	if openvpnTCPPortProbeApplies("udp") || openvpnTCPPortProbeApplies(" UDP ") {
		t.Fatal("UDP 中继不得用 TCP 端口探测判定可用性或提前停止轮换")
	}
}

// TestOpenVPNPinnedUDPCannotStopAfterTCPProbe 直接锁住现场缺陷的停止条件：
// AWG、WireGuard、MASQUE H3 的 UDP 固定中继即使 TCP 端口可连且已经多次
// 失败，也不能提前结束；只有 TCP 中继在两个底座探测成功后才允许沿用旧优化。
func TestOpenVPNPinnedUDPCannotStopAfterTCPProbe(t *testing.T) {
	for _, proto := range []string{"udp", "UDP", " udp "} {
		for _, reachable := range []bool{false, true} {
			for _, tried := range []int{1, 2, 3, 5, 10} {
				if openvpnPinnedCanStopAfterTCPProbe(proto, reachable, tried) {
					t.Fatalf("UDP 固定中继不得提前停止：proto=%q reachable=%v tried=%d", proto, reachable, tried)
				}
			}
		}
	}
	if openvpnPinnedCanStopAfterTCPProbe("tcp", false, 2) {
		t.Fatal("TCP 端口探测未成功时不得提前停止")
	}
	if openvpnPinnedCanStopAfterTCPProbe("tcp", true, 1) {
		t.Fatal("TCP 中继只尝试一个底座时不得提前停止")
	}
	if !openvpnPinnedCanStopAfterTCPProbe("tcp", true, 2) {
		t.Fatal("TCP 中继在两个底座均已确认端口可达后应保留旧优化")
	}
}

// TestOpenVPNPostHandshakeFailureProvesPath 锁定 p1.04 回归：真实 OpenVPN
// 握手成功后即使数据面失败，也必须把路径证据传给候选循环以缩短后续等待；
// 普通错误和仅 TCP 端口探测结果不能被误认为真实握手。
func TestOpenVPNPostHandshakeFailureProvesPath(t *testing.T) {
	plain := errors.New("普通握手超时")
	if openvpnFailureProvesHandshake(plain) {
		t.Fatal("普通错误不应证明 OpenVPN 路径")
	}
	proved := &openvpnPostHandshakeError{err: plain}
	if !openvpnFailureProvesHandshake(proved) {
		t.Fatal("真实握手后的数据面失败应证明路径")
	}
	if !openvpnFailureProvesHandshake(fmt.Errorf("外层包装: %w", proved)) {
		t.Fatal("errors.As 应识别被 %w 包装的真实握手证据")
	}
	if proved.Error() != plain.Error() || !errors.Is(proved, plain) {
		t.Fatal("握手证据错误应保留原始错误文本与展开链")
	}
}

// TestOpenVPNUDPOnlyLegacySettingMigration 验证旧“UDP实验”开启状态迁移到
// 正式 openvpn_udp_only，旧键不再写回；默认关闭状态保持关闭。
func TestOpenVPNUDPOnlyLegacySettingMigration(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("WARP_CLIENT_HOME", dir)
	p, err := settingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"schema_version":2,"openvpn_experimental_udp":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var got clientSettings
	logs := captureSettingsLog(t, func() { got = loadSettings() })
	if !got.OpenVPNUDPOnly || got.OpenVPNExperimentalUDP {
		t.Fatalf("旧 UDP 开关未迁移到正式字段：%+v", got)
	}
	if got.SchemaVersion != settingsSchemaVersion || !strings.Contains(logs, "openvpn_udp_only=true") {
		t.Fatalf("迁移版本或日志错误：version=%d logs=%q", got.SchemaVersion, logs)
	}
	if err := saveSettings(got); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"openvpn_udp_only": true`) || strings.Contains(string(raw), "openvpn_experimental_udp") {
		t.Fatalf("保存结果仍带旧实验键或缺少正式键：%s", raw)
	}
}

// TestVPNGateUDPDedicatedCacheRejectsTCP 验证专用文件在读取后也会二次过滤，
// 即使文件被手工改成 scope=udp 并塞入 TCP 节点，TCP 也不会进入连接池。
func TestVPNGateUDPDedicatedCacheRejectsTCP(t *testing.T) {
	t.Setenv("WARP_CLIENT_HOME", t.TempDir())
	tcp := vpnGateNode{IP: "203.0.113.20", Port: 443, Proto: "tcp",
		Profile: "client\nproto tcp\nremote 203.0.113.20 443\n"}
	udp := vpnGateNode{IP: "203.0.113.21", Port: 1194, Proto: "udp",
		Profile: "client\nproto udp\nremote 203.0.113.21 1194\n"}
	saveVPNGateCacheFor([]vpnGateNode{tcp, udp}, time.Now(), true)
	got, _ := loadVPNGateCacheFor(true)
	if len(got) != 1 || got[0].id() != udp.id() {
		t.Fatalf("专用池保存/读取后应只剩 UDP：%v", idsOf(got))
	}
	udpPath, err := vpnGateCachePathFor(true)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(udpPath, []byte(`{"scope":"udp","at":"2026-12-30T00:00:00Z","nodes":[`+
		`{"ip":"203.0.113.20","port":443,"proto":"tcp","profile":"client\\nproto tcp\\n"},`+
		`{"ip":"203.0.113.21","port":1194,"proto":"udp","profile":"client\\nproto udp\\n"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, _ = loadVPNGateCacheFor(true)
	if len(got) != 1 || got[0].id() != udp.id() {
		t.Fatalf("读取时未过滤篡改文件中的 TCP：%v", idsOf(got))
	}
}

// TestOpenVPNUDPOnlyPinIsSoft 验证正式仅 UDP 模式下固定节点只是首选，
// 失败后可轮换同池其他 UDP；普通 TCP 模式继续硬固定。
func TestOpenVPNUDPOnlyPinIsSoft(t *testing.T) {
	if openvpnPinIsHard(true, true) {
		t.Fatal("UDP 模式固定节点不得锁死为唯一出口")
	}
	if !openvpnPinIsHard(true, false) {
		t.Fatal("普通模式应保留固定节点的原有硬固定语义")
	}
	if openvpnPinIsHard(false, false) || openvpnPinIsHard(false, true) {
		t.Fatal("未选中固定节点时不应标记硬固定")
	}
}

// TestOpenVPNSlowFallbackKeepsFastestVerified 验证自动模式不会因速度门槛
// 丢掉唯一可用连接：多个已验证的慢候选中保留速度最高者作为最后兜底。
func TestOpenVPNSlowFallbackKeepsFastestVerified(t *testing.T) {
	ce := cachedEndpoint{Endpoint: "162.159.192.1:2408"}
	n1 := vpnGateNode{IP: "203.0.113.31", Port: 1194, Proto: "udp"}
	n2 := vpnGateNode{IP: "203.0.113.32", Port: 1194, Proto: "udp"}
	got := pickOpenVPNSlowFallback(nil, ce, n1, 90*1024)
	if got == nil || got.node.id() != n1.id() || got.bps != 90*1024 {
		t.Fatalf("首个慢候选未记录：%+v", got)
	}
	got = pickOpenVPNSlowFallback(got, ce, n2, 123*1024)
	if got.node.id() != n2.id() || got.bps != 123*1024 {
		t.Fatalf("更快的已验证慢候选未替换：%+v", got)
	}
	got = pickOpenVPNSlowFallback(got, ce, n1, 80*1024)
	if got.node.id() != n2.id() || got.bps != 123*1024 {
		t.Fatalf("较慢候选不应覆盖最佳兜底：%+v", got)
	}
}
