package main

import "testing"

func TestLatencyProxyGroupMatchesRenderedExit(t *testing.T) {
	cases := []struct {
		name string
		st   clientState
		want string
	}{
		{"普通WARP", clientState{Proto: protoAWG}, "WARP"},
		{"OpenVPN", clientState{OpenVPNMode: true}, mihomoOpenVPNGroup},
		{"Psiphon", clientState{PsiphonMode: true}, mihomoExitGroup},
		{"订阅", clientState{SubMode: true}, subExitGroup},
		{"订阅OpenVPN", clientState{SubMode: true, OpenVPNMode: true}, mihomoOpenVPNGroup},
		{"订阅Psiphon", clientState{SubMode: true, PsiphonMode: true}, mihomoExitGroup},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if got := latencyProxyGroup(tt.st); got != tt.want {
				t.Fatalf("延迟探测组=%q，期望 %q", got, tt.want)
			}
		})
	}
}
