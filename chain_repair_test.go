package main

import (
	"context"
	"encoding/base64"
	"encoding/pem"
	"os"
	"strings"
	"testing"

	"github.com/xhwarp/warp-client/internal/core"
)

// validateRenderedWithCore 只在显式提供真实 mihomo 路径时执行 -t 纯解析校验。
// 它不启动代理端口、不联网，用于把“字符串形状正确”提升为核心确实接受配置。
func validateRenderedWithCore(t *testing.T, cfg []byte) {
	t.Helper()
	bin := os.Getenv("WARP_TEST_MIHOMO")
	if bin == "" {
		return
	}
	if err := core.TestConfig(bin, t.TempDir(), cfg); err != nil {
		t.Fatalf("真实 mihomo 拒绝了重建的链配置：%v\n%s", err, cfg)
	}
}

// TestChainRepairOptionsRoundTrip 验证 state 中保存的四种 GOOL 配对与
// MASQUE in MASQUE 能恢复成修复 options；自动外层允许重选，固定外层不丢失。
func TestChainRepairOptionsRoundTrip(t *testing.T) {
	t.Setenv("WARP_CLIENT_HOME", t.TempDir())
	pairs := [][2]string{
		{protoWG, protoWG},
		{protoWG, protoAWG},
		{protoAWG, protoWG},
		{protoAWG, protoAWG},
	}
	for _, pair := range pairs {
		t.Run("GOOL-"+pair[0]+"+"+pair[1], func(t *testing.T) {
			st := clientState{
				Proto:           protoWWarp,
				OuterProto:      pair[0],
				InnerProto:      pair[1],
				OuterEndpoint:   "162.159.192.1:2408",
				OuterAutoPicked: true,
				Connected:       true,
				MixedPort:       39001,
				APIPort:         39002,
			}
			if err := saveState(st); err != nil {
				t.Fatalf("保存链状态：%v", err)
			}
			back, err := loadState()
			if err != nil {
				t.Fatalf("读回链状态：%v", err)
			}
			if back.OuterProto != pair[0] || back.InnerProto != pair[1] || back.OuterEndpoint != st.OuterEndpoint || !back.OuterAutoPicked {
				t.Fatalf("state.json 未完整持久化链拓扑：%+v", back)
			}
			o := optionsFromState(back)
			if o.sessionProto != protoWWarp || o.outerProto != pair[0] || o.innerProto != pair[1] {
				t.Fatalf("修复 options 丢失 GOOL 配对：%+v", o)
			}
			if o.through != "" || !o.outerAutoPicked {
				t.Fatalf("自动选择的外层应在修复时允许重选：through=%q auto=%v", o.through, o.outerAutoPicked)
			}

			st.OuterAutoPicked = false
			st.OuterEndpoint = "162.159.192.2:500"
			if err := saveState(st); err != nil {
				t.Fatalf("保存固定外层状态：%v", err)
			}
			back, err = loadState()
			if err != nil {
				t.Fatalf("读回固定外层状态：%v", err)
			}
			fixed := optionsFromState(back)
			if fixed.through != st.OuterEndpoint || fixed.outerAutoPicked {
				t.Fatalf("固定外层端点不应被清除：through=%q auto=%v", fixed.through, fixed.outerAutoPicked)
			}
		})
	}

	mm := optionsFromState(clientState{
		Proto:           protoMASQUEMASQUE,
		OuterEndpoint:   "162.159.198.2:443",
		OuterAutoPicked: true,
		Connected:       true,
	})
	if mm.sessionProto != protoMASQUEMASQUE || mm.outerProto != protoMASQUE || mm.innerProto != protoMASQUE {
		t.Fatalf("修复 options 丢失 MASQUE in MASQUE 拓扑：%+v", mm)
	}
	if mm.through != "" || !mm.outerAutoPicked {
		t.Fatalf("自动 MASQUE 外层应允许重选：through=%q auto=%v", mm.through, mm.outerAutoPicked)
	}
}

func TestOldChainStateUsesSettingsPairFallback(t *testing.T) {
	t.Setenv("WARP_CLIENT_HOME", t.TempDir())
	s := defaultSettings()
	s.OuterProto = protoAWG
	s.InnerProto = protoWG
	if err := saveSettings(s); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	// 模拟升级前的状态：只有用户协议名，没有新增拓扑字段。
	o := optionsFromState(clientState{Proto: protoWWarp, Connected: true})
	if o.outerProto != protoAWG || o.innerProto != protoWG {
		t.Fatalf("旧 GOOL 状态未从设置恢复配对：outer=%q inner=%q", o.outerProto, o.innerProto)
	}
	if o.through != "" || !o.outerAutoPicked {
		t.Fatalf("旧状态缺少外层端点时应重新自动选择：through=%q auto=%v", o.through, o.outerAutoPicked)
	}
}

func saveRenderGlobals(t *testing.T) {
	t.Helper()
	priv, pub := warpPrivateKey, warpPublicKey
	v4, v6 := warpAddress, warpAddressV6
	ma, oa, oldOuter := masqueAcct, outerAcct, outer
	t.Cleanup(func() {
		warpPrivateKey, warpPublicKey = priv, pub
		warpAddress, warpAddressV6 = v4, v6
		masqueAcct, outerAcct, outer = ma, oa, oldOuter
	})
}

// TestChainRepairRenderKeepsTwoOutbounds 不启动任何核心、不监听端口：
// 用占位密钥走“保存状态→修复 options→重建外层→渲染”的实际生产函数，
// 验证四种 GOOL 与 MASQUE in MASQUE 都产生两个带 dialer-proxy 的出站。
func TestChainRepairRenderKeepsTwoOutbounds(t *testing.T) {
	t.Setenv("WARP_CLIENT_HOME", t.TempDir())
	saveRenderGlobals(t)
	warpPrivateKey = probeWGPrivateKey
	warpPublicKey = probeWGPublicKey
	warpAddress = "172.16.0.2"
	warpAddressV6 = ""
	outerAcct = &account{
		PrivateKey:    probeWGPrivateKey,
		PeerPublicKey: probeWGPublicKey,
		IPv4:          "172.16.0.3",
	}
	masqueAcct = nil

	pairs := [][2]string{
		{protoWG, protoWG},
		{protoWG, protoAWG},
		{protoAWG, protoWG},
		{protoAWG, protoAWG},
	}
	for _, pair := range pairs {
		t.Run("GOOL-"+pair[0]+"+"+pair[1], func(t *testing.T) {
			outer = nil
			opts := defaultConnectOptions(protoWWarp, false, false)
			opts.sessionProto = protoWWarp
			opts.outerProto = pair[0]
			opts.innerProto = pair[1]
			// 固定端点用于纯渲染测试，避免调用会扫描网络的自动外层选择。
			opts.through = "162.159.193.10:2408"
			opts.outerAutoPicked = false
			opts.mixedPort, opts.apiPort = 39001, 39002
			if err := resolveChainOptions(context.Background(), &opts, "GOOL"); err != nil {
				t.Fatalf("解析链 options：%v", err)
			}
			if opts.proto != pair[0] || opts.through != "162.159.193.10:2408" {
				t.Fatalf("规范化结果错误：proto=%q through=%q", opts.proto, opts.through)
			}
			if err := ensureOuterForRender(opts); err != nil {
				t.Fatalf("重建外层：%v", err)
			}
			innerRun := mustParseProto(opts.innerProto)
			saved := clientState{Proto: opts.sessionProto}
			recordChainPlan(&saved, opts, innerRun.name)
			if saved.Proto != protoWWarp || saved.OuterProto != pair[0] || saved.InnerProto != pair[1] ||
				saved.OuterEndpoint != opts.through || saved.OuterAutoPicked {
				t.Fatalf("保存的链拓扑不正确：%+v", saved)
			}

			repair := optionsFromState(saved)
			if repair.sessionProto != protoWWarp || repair.through != opts.through || repair.outerAutoPicked {
				t.Fatalf("修复没有按固定拓扑恢复：%+v", repair)
			}
			if err := resolveChainOptions(context.Background(), &repair, "GOOL"); err != nil {
				t.Fatalf("修复解析链 options：%v", err)
			}
			if err := ensureOuterForRender(repair); err != nil {
				t.Fatalf("修复重建外层：%v", err)
			}
			cfg, err := renderClientConfig(repair, cachedEndpoint{Endpoint: "162.159.192.10:2408"}, innerRun)
			if err != nil {
				t.Fatalf("渲染修复配置：%v", err)
			}
			text := string(cfg)
			if got := strings.Count(text, "type: wireguard"); got != 2 {
				t.Fatalf("应有两个 wireguard 出站，实际 %d:\n%s", got, text)
			}
			outerName := mihomoName(mustParseProto(pair[0])) + mihomoOuterSuffix
			innerName := mihomoName(mustParseProto(pair[1])) + mihomoChainSuffix
			if !strings.Contains(text, outerName) || !strings.Contains(text, innerName) {
				t.Fatalf("缺少外层 %q 或内层 %q:\n%s", outerName, innerName, text)
			}
			if !strings.Contains(text, "dialer-proxy: \""+outerName+"\"") {
				t.Fatalf("内层没有指向外层 %q 的 dialer-proxy:\n%s", outerName, text)
			}
			wantAWG := 0
			if pair[0] == protoAWG {
				wantAWG++
			}
			if pair[1] == protoAWG {
				wantAWG++
			}
			if got := strings.Count(text, "amnezia-wg-option:"); got != wantAWG {
				t.Fatalf("AWG 出站数=%d，期望 %d:\n%s", got, wantAWG, text)
			}
			validateRenderedWithCore(t, cfg)
		})
	}

	t.Run("MASQUE-in-MASQUE", func(t *testing.T) {
		outer = nil
		privDER, pubDER, err := genECKeyPair()
		if err != nil {
			t.Fatalf("生成占位 EC 密钥：%v", err)
		}
		masqueAcct = &masqueAccount{
			PrivateKey:    base64.StdEncoding.EncodeToString(privDER),
			PeerPublicKey: string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER})),
			IPv4:          "172.16.0.2",
		}
		opts := defaultConnectOptions(protoMASQUEMASQUE, false, false)
		opts.sessionProto = protoMASQUEMASQUE
		opts.through = "162.159.198.2:443"
		opts.mixedPort, opts.apiPort = 39003, 39004
		if err := resolveChainOptions(context.Background(), &opts, "MASQUE in MASQUE"); err != nil {
			t.Fatalf("解析 MASQUE 链：%v", err)
		}
		if err := ensureOuterForRender(opts); err != nil {
			t.Fatalf("重建 MASQUE 外层：%v", err)
		}
		innerRun := mustParseProto(opts.innerProto)
		saved := clientState{Proto: opts.sessionProto}
		recordChainPlan(&saved, opts, innerRun.name)
		if saved.Proto != protoMASQUEMASQUE || saved.OuterProto != protoMASQUE || saved.InnerProto != protoMASQUE || saved.OuterEndpoint != opts.through {
			t.Fatalf("保存的 MASQUE 拓扑不正确：%+v", saved)
		}
		repair := optionsFromState(saved)
		if err := resolveChainOptions(context.Background(), &repair, "MASQUE in MASQUE"); err != nil {
			t.Fatalf("修复解析 MASQUE 链：%v", err)
		}
		if err := ensureOuterForRender(repair); err != nil {
			t.Fatalf("修复重建 MASQUE 外层：%v", err)
		}
		cfg, err := renderClientConfig(repair, cachedEndpoint{Endpoint: "162.159.198.1:443"}, innerRun)
		if err != nil {
			t.Fatalf("渲染 MASQUE 修复配置：%v", err)
		}
		text := string(cfg)
		if got := strings.Count(text, "type: masque"); got != 2 {
			t.Fatalf("MASQUE in MASQUE 应保留两个 masque 出站，实际 %d:\n%s", got, text)
		}
		if !strings.Contains(text, "MASQUE H3 WARP OUTER") ||
			!strings.Contains(text, "MASQUE H3 WARP-in-MASQUE") ||
			!strings.Contains(text, "dialer-proxy: \"MASQUE H3 WARP OUTER\"") {
			t.Fatalf("MASQUE 两层名称或 dialer-proxy 丢失:\n%s", text)
		}
		validateRenderedWithCore(t, cfg)
	})
}
