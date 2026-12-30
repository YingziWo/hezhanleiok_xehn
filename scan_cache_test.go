package main

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/xhwarp/warp-client/internal/cache"
)

// TestScanCacheIdentitySeparatesProtocolCombinations 覆盖四种 GOOL、
// MASQUE in MASQUE、普通协议、旧式 -through 和地址族，确保任何一组都不会
// 因旧逻辑中的统一 wwarp 键而互相覆盖。
func TestScanCacheIdentitySeparatesProtocolCombinations(t *testing.T) {
	tests := []struct {
		name       string
		opts       options
		wantID     scanCacheIdentity
		wantKey    string
		wantIntent scanCacheIdentity
	}{
		{
			name:       "GOOL-AWG-over-WG",
			opts:       resolvedChainOptions(protoWWarp, protoAWG, protoWG, false),
			wantID:     scanCacheIdentity{UserProto: protoWWarp, OuterProto: protoAWG, InnerProto: protoWG},
			wantKey:    "scan-v2-user-wwarp-outer-awg-inner-wg-v4",
			wantIntent: scanIntentIdentity(protoWWarp, protoAWG, protoWG, false),
		},
		{
			name:       "GOOL-AWG-over-AWG",
			opts:       resolvedChainOptions(protoWWarp, protoAWG, protoAWG, false),
			wantID:     scanCacheIdentity{UserProto: protoWWarp, OuterProto: protoAWG, InnerProto: protoAWG},
			wantKey:    "scan-v2-user-wwarp-outer-awg-inner-awg-v4",
			wantIntent: scanIntentIdentity(protoWWarp, protoAWG, protoAWG, false),
		},
		{
			name:       "GOOL-WG-over-WG",
			opts:       resolvedChainOptions(protoWWarp, protoWG, protoWG, false),
			wantID:     scanCacheIdentity{UserProto: protoWWarp, OuterProto: protoWG, InnerProto: protoWG},
			wantKey:    "scan-v2-user-wwarp-outer-wg-inner-wg-v4",
			wantIntent: scanIntentIdentity(protoWWarp, protoWG, protoWG, false),
		},
		{
			name:       "GOOL-WG-over-AWG",
			opts:       resolvedChainOptions(protoWWarp, protoWG, protoAWG, false),
			wantID:     scanCacheIdentity{UserProto: protoWWarp, OuterProto: protoWG, InnerProto: protoAWG},
			wantKey:    "scan-v2-user-wwarp-outer-wg-inner-awg-v4",
			wantIntent: scanIntentIdentity(protoWWarp, protoWG, protoAWG, false),
		},
		{
			name:       "MASQUE-in-MASQUE",
			opts:       resolvedChainOptions(protoMASQUEMASQUE, protoMASQUE, protoMASQUE, false),
			wantID:     scanCacheIdentity{UserProto: protoMASQUEMASQUE, OuterProto: protoMASQUE, InnerProto: protoMASQUE},
			wantKey:    "scan-v2-user-masque-mm-outer-masque-inner-masque-v4",
			wantIntent: scanIntentIdentity(protoMASQUEMASQUE, protoWG, protoWG, false),
		},
		{
			name:       "plain-AWG-v4",
			opts:       plainScanOptions(protoAWG, false),
			wantID:     plainScanIdentity(protoAWG, false),
			wantKey:    "scan-v2-user-awg-outer-none-inner-none-v4",
			wantIntent: scanIntentIdentity(protoAWG, protoWG, protoAWG, false),
		},
		{
			name:       "plain-MASQUE-v6",
			opts:       plainScanOptions(protoMASQUE, true),
			wantID:     plainScanIdentity(protoMASQUE, true),
			wantKey:    "scan-v2-user-masque-outer-none-inner-none-v6",
			wantIntent: scanIntentIdentity(protoMASQUE, protoWG, protoWG, true),
		},
		{
			name: "legacy-through",
			opts: options{
				proto: protoAWG, sessionProto: protoAWG, innerProto: protoWG,
				through: "162.159.192.1:2408",
			},
			wantID:  scanCacheIdentity{UserProto: protoAWG, OuterProto: protoAWG, InnerProto: protoWG},
			wantKey: "scan-v2-user-awg-outer-awg-inner-wg-v4",
		},
	}

	seen := map[string]string{}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := scanIdentityForOptions(tc.opts, tc.wantID.IPv6)
			if got != tc.wantID {
				t.Fatalf("扫描身份不匹配：got=%+v want=%+v", got, tc.wantID)
			}
			if key := scanCacheKey(got); key != tc.wantKey {
				t.Fatalf("缓存键不匹配：got=%q want=%q", key, tc.wantKey)
			}
			if tc.wantIntent.UserProto != "" && scanCacheKey(tc.wantIntent) != tc.wantKey {
				t.Fatalf("界面意图与扫描入口身份不一致：intent=%+v resolved=%+v", tc.wantIntent, got)
			}
			key := scanCacheKey(got)
			if other, exists := seen[key]; exists {
				t.Fatalf("%s 与 %s 共用缓存键 %q", tc.name, other, key)
			}
			seen[key] = tc.name
		})
	}
}

func resolvedChainOptions(user, outer, inner string, ipv6 bool) options {
	opts := defaultConnectOptions(user, false, false)
	opts.sessionProto = user
	opts.outerProto = outer
	opts.innerProto = inner
	opts.through = "162.159.192.1:2408"
	// resolveChainOptions 完成后 opts.proto 是实际承运的外层协议。
	opts.proto = outer
	if ipv6 {
		opts.ipv6 = true
	}
	return opts
}

func plainScanOptions(proto string, ipv6 bool) options {
	opts := defaultConnectOptions(proto, false, false)
	opts.sessionProto = proto
	opts.ipv6 = ipv6
	return opts
}

// TestScanCacheRoundTripAndMetadataValidation 验证真实 JSON 存储往返，
// 并逐项篡改版本、三轮协议元数据和地址族，确保错误记录绝不会命中。
func TestScanCacheRoundTripAndMetadataValidation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cache.json")
	store, err := cache.Open(cache.Options{Path: path, TTL: time.Hour})
	if err != nil {
		t.Fatalf("打开缓存：%v", err)
	}

	target := scanIdentityForOptions(resolvedChainOptions(protoWWarp, protoAWG, protoWG, false), false)
	combos := []scanCacheIdentity{
		target,
		scanIdentityForOptions(resolvedChainOptions(protoWWarp, protoAWG, protoAWG, false), false),
		scanIdentityForOptions(resolvedChainOptions(protoWWarp, protoWG, protoWG, false), false),
		scanIdentityForOptions(resolvedChainOptions(protoWWarp, protoWG, protoAWG, false), false),
		scanIdentityForOptions(resolvedChainOptions(protoMASQUEMASQUE, protoMASQUE, protoMASQUE, false), false),
		plainScanIdentity(protoAWG, false),
	}
	at := time.Date(2026, 12, 27, 9, 30, 0, 0, time.UTC)
	for i, id := range combos {
		endpoint := cachedEndpoint{Endpoint: "162.159.192." + itoa(int64(i+1)) + ":2408", Working: true}
		putCachedScan(store, id, newCachedScan(id, []cachedEndpoint{endpoint}, at))
	}

	reloaded, err := cache.Open(cache.Options{Path: path, TTL: time.Hour})
	if err != nil {
		t.Fatalf("重新打开缓存：%v", err)
	}
	for i, id := range combos {
		cs, ok := loadCachedScan(reloaded, id)
		if !ok {
			t.Fatalf("组合 %+v 未命中自身缓存", id)
		}
		wantEndpoint := "162.159.192." + itoa(int64(i+1)) + ":2408"
		if len(cs.Results) != 1 || cs.Results[0].Endpoint != wantEndpoint {
			t.Fatalf("组合 %+v 读到了别的扫描结果：%+v", id, cs.Results)
		}
		if !cs.matchesScanIdentity(id) {
			t.Fatalf("组合 %+v 的缓存元数据不完整", id)
		}
	}

	mutations := []struct {
		name string
		edit func(*cachedScan)
	}{
		{"旧版本", func(cs *cachedScan) { cs.Version = 1 }},
		{"用户协议不符", func(cs *cachedScan) { cs.UserProto = protoMASQUEMASQUE }},
		{"旧proto别名不符", func(cs *cachedScan) { cs.Proto = protoWG }},
		{"外层协议不符", func(cs *cachedScan) { cs.OuterProto = protoWG }},
		{"内层协议不符", func(cs *cachedScan) { cs.InnerProto = protoAWG }},
		{"地址族不符", func(cs *cachedScan) { cs.IPv6 = true }},
	}
	for _, tc := range mutations {
		t.Run(tc.name, func(t *testing.T) {
			cs := newCachedScan(target, []cachedEndpoint{{Endpoint: "错误元数据", Working: true}}, at)
			tc.edit(&cs)
			putCachedScan(reloaded, target, cs)
			if _, ok := loadCachedScan(reloaded, target); ok {
				t.Fatalf("元数据%s的记录仍被当成当前组合命中", tc.name)
			}
		})
	}
}

// TestScanCacheRejectsLegacyFormat 模拟升级前留下的 scan-wwarp-v4 与无版本
// 记录，确认它们既不会命中新键，也不会在伪造新键时绕过元数据校验。
func TestScanCacheRejectsLegacyFormat(t *testing.T) {
	store, err := cache.Open(cache.Options{Path: filepath.Join(t.TempDir(), "cache.json"), TTL: time.Hour})
	if err != nil {
		t.Fatalf("打开缓存：%v", err)
	}
	legacy := struct {
		Proto   string           `json:"proto"`
		IPv6    bool             `json:"ipv6"`
		At      time.Time        `json:"at"`
		Results []cachedEndpoint `json:"results"`
	}{Proto: protoWWarp, IPv6: false, At: time.Now(), Results: []cachedEndpoint{{Endpoint: "162.159.192.9:2408", Working: true}}}
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("编码旧记录：%v", err)
	}

	id := scanIntentIdentity(protoWWarp, protoAWG, protoWG, false)
	if key := scanCacheKey(id); key == "scan-wwarp-v4" {
		t.Fatalf("新键仍与旧格式冲突：%q", key)
	}
	if err := store.Put("scan-wwarp-v4", raw); err != nil {
		t.Fatalf("写入旧键：%v", err)
	}
	if _, ok := loadCachedScan(store, id); ok {
		t.Fatal("旧 scan-wwarp-v4 记录不应命中新身份")
	}
	if err := store.Put(scanCacheKey(id), raw); err != nil {
		t.Fatalf("把旧格式写入新键：%v", err)
	}
	if _, ok := loadCachedScan(store, id); ok {
		t.Fatal("缺少 version 与三维协议元数据的旧记录不应命中")
	}
}

// TestOuterEndpointScanUsesPlainIdentity 防止挑外层时仍带着 GOOL 的
// sessionProto/outerProto/innerProto，导致外层端点被写进内层组合缓存。
func TestOuterEndpointScanUsesPlainIdentity(t *testing.T) {
	opts := resolvedChainOptions(protoWWarp, protoAWG, protoWG, false)
	opts.scanNow = true
	opts.pick = "162.159.192.7:2408"
	outerOpts := outerEndpointScanOptions(opts)
	if outerOpts.proto != protoAWG || outerOpts.sessionProto != protoAWG ||
		outerOpts.outerProto != "" || outerOpts.innerProto != "" || outerOpts.through != "" {
		t.Fatalf("外层扫描选项仍残留链身份：%+v", outerOpts)
	}
	if !outerOpts.scanNow || outerOpts.pick != "" {
		t.Fatalf("外层扫描丢掉了重扫语义或错误保留内层端点：%+v", outerOpts)
	}
	if got, want := scanIdentityForOptions(outerOpts, false), plainScanIdentity(protoAWG, false); got != want {
		t.Fatalf("外层扫描身份应为普通协议：got=%+v want=%+v", got, want)
	}
}
