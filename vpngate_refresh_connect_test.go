package main

import (
	"strings"
	"testing"
)

func TestVPNGateAutoRankRefreshBlocksConnectOnlyWhileProbeActive(t *testing.T) {
	udpSpeed := clientSettings{OpenVPNUDPOnly: true, EndpointRank: rankSpeed}
	cases := []struct {
		name      string
		poolBusy  bool
		probeBusy bool
		settings  clientSettings
		want      bool
	}{
		{name: "自动排序刷新进行中", poolBusy: true, probeBusy: true, settings: udpSpeed, want: true},
		{name: "普通列表刷新不阻塞", poolBusy: true, probeBusy: false, settings: udpSpeed, want: false},
		{name: "已经刷新完不阻塞", poolBusy: false, probeBusy: false, settings: udpSpeed, want: false},
		{name: "关闭速度排序不阻塞", poolBusy: true, probeBusy: true, settings: clientSettings{OpenVPNUDPOnly: true, EndpointRank: rankPing}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := vpnGateRefreshBlocksConnect(tc.poolBusy, tc.probeBusy, tc.settings); got != tc.want {
				t.Fatalf("vpnGateRefreshBlocksConnect=%v, want %v", got, tc.want)
			}
		})
	}
}

func TestConnectIsRejectedWhileUDPAutoRankRefreshRuns(t *testing.T) {
	m := newNatModel()
	m.set.OpenVPNUDPOnly = true
	m.set.EndpointRank = rankSpeed
	m.vpnPoolBusy = true
	m.vpnProbeBusy = true
	u := &natUI{m: m}

	u.doConnect()
	if m.connecting || m.working {
		t.Fatalf("刷新自动测速期间仍启动了连接：connecting=%v working=%v", m.connecting, m.working)
	}
	if len(m.logs) == 0 || !strings.Contains(m.logs[len(m.logs)-1].text, "请完成后再连接") {
		t.Fatalf("连接被拦截时没有给出原因：%+v", m.logs)
	}
}

func TestVPNGateRefreshIsRejectedWhileConnectActive(t *testing.T) {
	m := newNatModel()
	m.connecting = true
	m.working = true
	u := &natUI{m: m}

	u.refreshVPNGatePool(true)
	if m.vpnPoolBusy {
		t.Fatal("连接进行中仍启动了 VPN Gate 刷新")
	}
	if len(m.logs) == 0 || !strings.Contains(m.logs[len(m.logs)-1].text, "请完成后再刷新 VPN Gate 节点") {
		t.Fatalf("刷新被拦截时没有给出原因：%+v", m.logs)
	}
}
