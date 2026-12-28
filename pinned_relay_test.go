package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pinnedTestHome(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("WARP_CLIENT_HOME", home)
}

func sampleRelay(id string) vpnGateNode {
	n := vpnGateNode{
		CountryShort: strings.ToUpper(strings.SplitN(id, "-", 2)[0]),
		IP:           strings.Split(id, "-")[1],
		Profile:      "client\nproto tcp\nremote 1.1.1.1 443\n",
	}
	// Port is the third dash-separated field.
	if f := strings.Split(id, "-"); len(f) == 3 {
		var port int
		for _, c := range f[2] {
			port = port*10 + int(c-'0')
		}
		n.Port = port
	}
	return n
}

// TestPinnedRelaySurvivesListRefresh is the core of the "I pinned a node and it
// connected to another one" report. VPN Gate rewrites its catalogue constantly,
// so the address the user pinned is routinely absent from the fetch that
// follows — the pin has to be carried by its own record, not by the list.
func TestPinnedRelaySurvivesListRefresh(t *testing.T) {
	pinnedTestHome(t)
	pin := "jp-118.240.172.98-1472"
	savePinnedRelay(sampleRelay(pin))

	// The fresh list has other relays and not the pinned one.
	fresh := []vpnGateNode{sampleRelay("jp-1.2.3.4-443"), sampleRelay("kr-5.6.7.8-995")}
	got := withPinnedRelay(fresh, pin)
	if len(got) != 3 {
		t.Fatalf("pinned relay was not re-added: got %d nodes, want 3", len(got))
	}
	found := false
	for _, n := range got {
		if n.id() == pin {
			found = true
		}
	}
	if !found {
		t.Fatalf("pinned relay %s missing from %d candidates", pin, len(got))
	}
	// And the ordering must put it first, because that is what makes the
	// connect treat the run as pinned.
	ordered := vpnGateCandidates(t.Context(), got, "", pin, 0)
	if len(ordered) == 0 || ordered[0].id() != pin {
		t.Fatalf("pinned relay is not first: %v", idsOf(ordered))
	}
}

// TestPinnedRelayIgnoresStaleRecord: a record for a different id must not leak
// into a run that pins something else.
func TestPinnedRelayIgnoresStaleRecord(t *testing.T) {
	pinnedTestHome(t)
	savePinnedRelay(sampleRelay("jp-1.2.3.4-443"))
	if _, ok := loadPinnedRelay("jp-9.9.9.9-995"); ok {
		t.Fatal("a record for another relay must not be returned")
	}
	clearPinnedRelay()
	if _, ok := loadPinnedRelay("jp-1.2.3.4-443"); ok {
		t.Fatal("clearPinnedRelay left the record behind")
	}
}

// TestPinnedRelayRecordIsValidJSON guards the on-disk shape: a corrupt record
// silently degrades to "no record", which is the bug this file exists to fix.
func TestPinnedRelayRecordIsValidJSON(t *testing.T) {
	pinnedTestHome(t)
	n := sampleRelay("jp-118.240.172.98-1472")
	savePinnedRelay(n)
	p, err := pinnedRelayPath()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var rec pinnedRelayRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatalf("record is not valid JSON: %v", err)
	}
	if rec.Node.id() != n.id() || rec.Node.Profile == "" {
		t.Fatalf("record lost fields: %+v", rec.Node)
	}
}

// TestUDPRelaysAreDemoted 固定当前的风险边界：上游 mihomo 源码已有 OpenVPN
// UDP 路径，但历史实网握手失败且尚未重新验收，因此默认过滤器移除 UDP；只有
// 明确开启实验开关后才保留并排在 TCP 后面，固定 UDP 节点可保持用户指定位置。
func TestUDPRelaysAreDemoted(t *testing.T) {
	udp := sampleRelay("jp-9.9.9.9-1912")
	udp.Proto = "udp"
	udp.Profile = "client\nproto udp\nremote 9.9.9.9 1912\n"
	tcp := sampleRelay("jp-1.2.3.4-443")
	tcp.Proto = "tcp"
	got := demoteUDPRelays([]vpnGateNode{udp, tcp}, "")
	if len(got) != 2 || got[0].id() != tcp.id() {
		t.Fatalf("UDP relay was not demoted: %v", idsOf(got))
	}
	if openvpnTransportExperimental(ovpnProtoOf(tcp)) {
		t.Fatal("TCP profile must not be marked experimental UDP")
	}
	if !openvpnTransportExperimental(ovpnProtoOf(udp)) {
		t.Fatal("UDP profile must be classified as experimental")
	}
	if openvpnTransportAllowed("udp", false) || !openvpnTransportAllowed("udp", true) {
		t.Fatal("UDP must stay disabled by default and require explicit opt-in")
	}
	if got := filterVPNGateRelaysByTransport([]vpnGateNode{udp, tcp}, false); len(got) != 1 || got[0].id() != tcp.id() {
		t.Fatalf("默认过滤器应仅保留 TCP：%v", idsOf(got))
	}
	if got := filterVPNGateRelaysByTransport([]vpnGateNode{udp, tcp}, true); len(got) != 2 {
		t.Fatalf("UDP 实验开启后应保留两类节点：%v", idsOf(got))
	}
	// A pin is exempt: the connect reports it instead of quietly moving on.
	got = demoteUDPRelays([]vpnGateNode{udp, tcp}, udp.id())
	if got[0].id() != udp.id() {
		t.Fatalf("demotion moved a pinned relay: %v", idsOf(got))
	}
}

// TestOvpnProtoOfReadsDirective covers the comment-heavy profile VPN Gate ships.
func TestOvpnProtoOfReadsDirective(t *testing.T) {
	n := vpnGateNode{Profile: "###\n# proto udp is what the comment says\nclient\ndev tun\nproto udp\nremote 1.2.3.4 1194\n"}
	if got := ovpnProtoOf(n); got != "udp" {
		t.Fatalf("proto = %q, want udp (a comment line must not win)", got)
	}
	n.Profile = "client\ndev tun\nremote 1.2.3.4 1194\n"
	if got := ovpnProtoOf(n); got != "tcp" {
		t.Fatalf("missing directive must default to tcp, got %q", got)
	}
}

func idsOf(nodes []vpnGateNode) []string {
	out := make([]string, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, n.id())
	}
	return out
}

// TestPinnedRelayPathIsUnderHome keeps the record in the app dir, next to the
// node cache, so a portable install stays self-contained.
func TestPinnedRelayPathIsUnderHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("WARP_CLIENT_HOME", home)
	p, err := pinnedRelayPath()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(p) != home {
		t.Fatalf("record path %q is not under the app home %q", p, home)
	}
}
