package main

import "testing"

// TestOptionsFromStateKeepsPsiphonExit 验证所有修复所有权人共用的状态重建
// 不再丢失 Psiphon 出口。否则 GUI 在独立 guard 缺席时接管修复，会把原本
// AWG/WG/MASQUE+Psiphon 的会话重建为裸底座，静默改变最终出口。
func TestOptionsFromStateKeepsPsiphonExit(t *testing.T) {
	t.Setenv("WARP_CLIENT_HOME", t.TempDir())
	for _, proto := range []string{protoWG, protoAWG, protoMASQUE, protoMASQUEH2} {
		t.Run(proto, func(t *testing.T) {
			st := clientState{
				Proto:            proto,
				Connected:        true,
				PsiphonMode:      true,
				PsiphonRegion:    "SG",
				PsiphonPID:       4321,
				PsiphonSocksPort: 40001,
				MixedPort:        39001,
				APIPort:          39002,
				Family:           famV4,
			}
			o := optionsFromState(st)
			if !o.psiphonMode {
				t.Fatal("修复 options 丢掉 psiphonMode，修复后会变成裸 WARP 出口")
			}
			if o.psiphonRegion != "SG" {
				t.Fatalf("psiphonRegion=%q，期望保留 SG", o.psiphonRegion)
			}
			if o.openvpnMode {
				t.Fatal("Psiphon 会话不应被误认成 OpenVPN")
			}
			if o.proto != proto {
				t.Fatalf("底层协议=%q，期望 %q", o.proto, proto)
			}
			if o.mixedPort != st.MixedPort || o.apiPort != st.APIPort {
				t.Fatalf("端口未保留：mixed=%d api=%d", o.mixedPort, o.apiPort)
			}
		})
	}
}

func TestOptionsFromStateDoesNotInventPsiphonExit(t *testing.T) {
	t.Setenv("WARP_CLIENT_HOME", t.TempDir())
	o := optionsFromState(clientState{
		Proto:         protoAWG,
		Connected:     true,
		PsiphonRegion: "JP", // 仅有旧地区偏好，不应因此开启出口
	})
	if o.psiphonMode {
		t.Fatal("普通 WARP 会话不能因残留地区字段被误改成 Psiphon")
	}
	if o.psiphonRegion != "JP" {
		t.Fatalf("地区偏好不应被清除，得到 %q", o.psiphonRegion)
	}
}
