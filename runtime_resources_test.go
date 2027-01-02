package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xhwarp/warp-client/internal/core"
)

func TestRuntimeResourcesMissingCreatesDefaultsAndIsStable(t *testing.T) {
	path := filepath.Join(t.TempDir(), runtimeResourcesFileName)
	snap, report := loadRuntimeResourcesAt(path)
	if report.Err != nil || !report.Created || report.Rewritten {
		t.Fatalf("首次加载报告不符：%+v", report)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("生成文件不是合法 JSON：%v\n%s", err, raw)
	}
	if doc["schema_version"] != float64(runtimeResourcesSchemaVersion) {
		t.Fatalf("schema_version=%v", doc["schema_version"])
	}
	if !reflect.DeepEqual(snap.sources, defaultRuntimeSourceResources()) {
		t.Fatalf("快照不等于内嵌默认：%+v", snap.sources)
	}
	if !reflect.DeepEqual(snap.network, defaultRuntimeNetworkResources()) {
		t.Fatalf("端口快照不等于内嵌默认：%+v", snap.network)
	}
	if snap.IPv6ScanSeed() != defaultRuntimeNetworkResources().IPv6ScanSeed {
		t.Fatalf("IPv6 扫描种子不等于内嵌默认：%q", snap.IPv6ScanSeed())
	}
	if snap.WarpTunables() != defaultRuntimeWarpTunables() {
		t.Fatalf("WARP 调优快照不等于内嵌默认：%+v", snap.WarpTunables())
	}
	if snap.VPNGateTunables() != defaultRuntimeVPNGateTunables() {
		t.Fatalf("VPN Gate 调优快照不等于内嵌默认：%+v", snap.VPNGateTunables())
	}
	if snap.OpenVPNConnectTunables() != defaultRuntimeOpenVPNConnectTunables() {
		t.Fatalf("OpenVPN 主连接调优快照不等于内嵌默认：%+v", snap.OpenVPNConnectTunables())
	}
	if snap.PsiphonConnectTunables() != defaultRuntimePsiphonConnectTunables() {
		t.Fatalf("Psiphon 连接调优快照不等于内嵌默认：%+v", snap.PsiphonConnectTunables())
	}
	if snap.HealthGuardTunables() != defaultRuntimeHealthGuardTunables() {
		t.Fatalf("健康守护调优快照不等于内嵌默认：%+v", snap.HealthGuardTunables())
	}
	if snap.RankingTunables() != defaultRuntimeRankingTunables() {
		t.Fatalf("排序测速调优快照不等于内嵌默认：%+v", snap.RankingTunables())
	}
	if snap.SubscriptionTunables() != defaultRuntimeSubscriptionTunables() {
		t.Fatalf("订阅调优快照不等于内嵌默认：%+v", snap.SubscriptionTunables())
	}
	if snap.OpenVPNProbeTunables() != defaultRuntimeOpenVPNProbeTunables() {
		t.Fatalf("OpenVPN 探针调优快照不等于内嵌默认：%+v", snap.OpenVPNProbeTunables())
	}
	if got := snap.ThroughputPrimaryURL(); !strings.Contains(got, "%d") {
		t.Fatalf("吞吐主地址丢失字节占位符：%q", got)
	}

	_, report2 := loadRuntimeResourcesAt(path)
	if report2.Err != nil || report2.Created || report2.Rewritten || report2.Customized || len(report2.RepairedFields) != 0 {
		t.Fatalf("稳定文件不应被重写：%+v", report2)
	}
	raw2, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != string(raw2) {
		t.Fatal("第二次加载改变了稳定文件内容")
	}
}

func TestRuntimeResourcesReadmeIsBilingualTopLevelAndSilentMigration(t *testing.T) {
	defaults, err := runtimeResourcesDefaultBytes()
	if err != nil {
		t.Fatal(err)
	}
	text := string(defaults)
	if !strings.Contains(text, "\"zh-CN\"") || !strings.Contains(text, "\"en\"") || !strings.Contains(text, "不允许：不要写入账号、私钥、令牌") {
		t.Fatalf("默认文件缺少双语说明：%s", defaults)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(defaults, &doc); err != nil {
		t.Fatal(err)
	}
	delete(doc, "_readme")
	without, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), runtimeResourcesFileName)
	if err := os.WriteFile(path, append(without, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	_, report := loadRuntimeResourcesAt(path)
	if report.Err != nil || report.Rewritten || report.Customized {
		t.Fatalf("补写说明元数据不应被当成用户篡改或字段修复：%+v", report)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(after), "\"_readme\"") || !strings.Contains(string(after), "\"zh-CN\"") {
		t.Fatal("旧文件启动后未在开头补入双语说明")
	}
}

func TestRuntimeResourcesFieldRepairPreservesValidAndUnknownFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), runtimeResourcesFileName)
	input := `{
  "schema_version": 1,
  "network": {"warp_primary_ports": [2408, 2408, 0, 70000], "future_field": "keep-network"},
  "future_top": {"enabled": true},
  "sources": {
    "vpngate_api_url": " https://mirror.example/vpngate ",
    "vpngate_pool_urls": ["ftp://invalid.example/pool", "https://mirror.example/pool", "https://mirror.example/pool", "http://insecure.example/pool"],
    "ip_api_batch_url": "http://ip-api.com/batch?fields=query",
    "ipwho_base_url": "http://evil.example/classify",
    "data_plane_urls": ["https://probe.example/meta"],
    "throughput_primary_url": "https://speed.example/down?bytes=100",
    "throughput_fallback_urls": [],
    "future_source": {"mode": "preserve-me"}
  }
}`
	if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, report := loadRuntimeResourcesAt(path)
	if report.Err != nil || !report.Rewritten {
		t.Fatalf("应字段级修复并写回：%+v", report)
	}
	if got := snap.VPNGateAPIURL(); got != "https://mirror.example/vpngate" {
		t.Fatalf("合法自定义 API 地址未保留：%v", got)
	}
	if got := snap.VPNGatePoolURLs(); !reflect.DeepEqual(got, []string{"https://mirror.example/pool"}) {
		t.Fatalf("pool 列表应只保留去重后的合法 HTTPS 项：%v", got)
	}
	if got := snap.IPAPIBatchURL(); got != "http://ip-api.com/batch?fields=query" {
		t.Fatalf("分类服务应保留 ip-api 兼容项并丢弃其他 HTTP 项：%v", got)
	}
	if got := snap.IPWhoBaseURL(); got != defaultRuntimeSourceResources().IPWhoBaseURL {
		t.Fatalf("非法 ipwho HTTP 地址应回落默认 HTTPS：%q", got)
	}
	if got := snap.ThroughputPrimaryURL(); got != defaultRuntimeSourceResources().ThroughputPrimaryURL {
		t.Fatalf("缺少 %%d 的主吞吐地址应回落默认，得到 %q", got)
	}
	if got := snap.ThroughputFallbackURLs(); !reflect.DeepEqual(got, defaultRuntimeSourceResources().ThroughputFallbackURLs) {
		t.Fatalf("空回退列表应回落默认：%v", got)
	}
	if got := snap.WarpPrimaryPorts(); !reflect.DeepEqual(got, []int{2408}) {
		t.Fatalf("合法自定义 WARP 主端口未保留：%v", got)
	}
	if got := snap.WarpExtendedPorts(); !reflect.DeepEqual(got, defaultRuntimeNetworkResources().WarpExtendedPorts) {
		t.Fatalf("缺失的 WARP 扩展端口应回落默认")
	}
	if got := snap.MasquePorts(); !reflect.DeepEqual(got, defaultRuntimeNetworkResources().MasquePorts) {
		t.Fatalf("缺失的 MASQUE 端口应回落默认：%v", got)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(doc["future_top"]), "enabled") || !strings.Contains(string(doc["network"]), "future_field") {
		t.Fatalf("顶层未知字段被写回丢失：%s", raw)
	}
	var sources map[string]json.RawMessage
	if err := json.Unmarshal(doc["sources"], &sources); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sources["future_source"]), "preserve-me") {
		t.Fatalf("sources 未知字段被写回丢失：%s", raw)
	}
	if len(report.RepairedFields) == 0 {
		t.Fatal("报告没有列出修复字段")
	}
}

func TestRuntimeResourcesCorruptFileIsBackedUpBeforeRebuild(t *testing.T) {
	path := filepath.Join(t.TempDir(), runtimeResourcesFileName)
	broken := []byte(`{"schema_version":1,"sources":`)
	if err := os.WriteFile(path, broken, 0o600); err != nil {
		t.Fatal(err)
	}
	snap, report := loadRuntimeResourcesAt(path)
	if report.Err != nil || report.BackupPath == "" || !report.Rewritten {
		t.Fatalf("损坏文件应备份并重建：%+v", report)
	}
	backup, err := os.ReadFile(report.BackupPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(backup) != string(broken) {
		t.Fatalf("损坏备份内容不一致：%q", backup)
	}
	if !reflect.DeepEqual(snap.sources, defaultRuntimeSourceResources()) {
		t.Fatalf("重建后未使用默认快照：%+v", snap.sources)
	}
	var doc map[string]any
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("重建文件仍非法：%v", err)
	}
}

func TestRuntimeResourcesNewerSchemaIsNotOverwritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), runtimeResourcesFileName)
	original := []byte("{\n  \"schema_version\": 2,\n  \"future\": true\n}")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	snap, report := loadRuntimeResourcesAt(path)
	if !report.NewerSchema || !errors.Is(report.Err, errRuntimeResourcesNewerSchema) {
		t.Fatalf("新版 schema 应明确拒绝旧程序改写：%+v", report)
	}
	if report.Rewritten || report.Created {
		t.Fatalf("新版文件不得被重写：%+v", report)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(original) {
		t.Fatal("新版 schema 文件内容被改变")
	}
	if !reflect.DeepEqual(snap.sources, defaultRuntimeSourceResources()) {
		t.Fatalf("新版 schema 下应先使用内嵌默认快照：%+v", snap.sources)
	}
}

func TestRuntimeResourcesValidButUnreachableURLIsNotRewritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), runtimeResourcesFileName)
	defaults, err := runtimeResourcesDefaultBytes()
	if err != nil {
		t.Fatal(err)
	}
	custom := strings.Replace(string(defaults), "https://www.vpngate.net/api/iphone/", "https://unreachable.invalid/vpngate", 1)
	if err := os.WriteFile(path, []byte(custom), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, report := loadRuntimeResourcesAt(path)
	if report.Err != nil || report.Rewritten {
		t.Fatalf("合法但不可达 URL 不应被重写：%+v", report)
	}
	if got := snap.VPNGateAPIURL(); got != "https://unreachable.invalid/vpngate" {
		t.Fatalf("合法自定义 URL 未保留：%v", got)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != custom {
		t.Fatal("合法文件内容被改变")
	}
}

func TestRuntimeResourcesAccessorsReturnDefensiveCopies(t *testing.T) {
	snap := defaultRuntimeResourcesSnapshot()
	want := append([]string(nil), snap.DataPlaneURLs()...)
	got := snap.DataPlaneURLs()
	got[0] = "https://mutated.invalid/"
	if after := snap.DataPlaneURLs(); !reflect.DeepEqual(after, want) {
		t.Fatalf("修改访问器返回值污染了快照：%v", after)
	}
	wantPorts := append([]int(nil), snap.WarpPrimaryPorts()...)
	ports := snap.WarpPrimaryPorts()
	ports[0] = 1
	if after := snap.WarpPrimaryPorts(); !reflect.DeepEqual(after, wantPorts) {
		t.Fatalf("修改端口访问器返回值污染了快照：%v", after)
	}
}

func TestRuntimeResourcesInvalidSourcesSectionFallsBackPerField(t *testing.T) {
	path := filepath.Join(t.TempDir(), runtimeResourcesFileName)
	input := []byte(`{"schema_version":1,"sources":"invalid","future_top":"keep"}`)
	if err := os.WriteFile(path, input, 0o600); err != nil {
		t.Fatal(err)
	}
	snap, report := loadRuntimeResourcesAt(path)
	if report.Err != nil || !report.Rewritten {
		t.Fatalf("错误 sources 段落应字段级重建：%+v", report)
	}
	if !reflect.DeepEqual(snap.sources, defaultRuntimeSourceResources()) {
		t.Fatalf("错误 sources 未回落默认：%+v", snap.sources)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"future_top": "keep"`) {
		t.Fatalf("修复 sources 时丢失顶层未知字段：%s", raw)
	}
}

func customRuntimeSourceResources() runtimeSourceResources {
	return runtimeSourceResources{
		VPNGateAPIURL:        "https://mirror.example:8443/custom/api?x=1",
		VPNGatePoolURLs:      []string{"https://pool.example/nodes.json"},
		IPAPIBatchURL:        "https://classify.example/batch",
		IPWhoBaseURL:         "https://who.example/",
		DataPlaneURLs:        []string{"https://probe.example/meta", "https://probe.example/ip"},
		ThroughputPrimaryURL: "https://speed.example/down?bytes=%d",
		ThroughputFallbackURLs: []string{
			"https://speed.example/fallback.js",
		},
		OpenVPNProbeURL:       "http://www.gstatic.com/generate_204?probe=custom",
		LatencyProbeURL:       "https://latency.example/generate_204",
		CoreLatencyProbeURL:   "http://www.gstatic.com/generate_204?core=custom",
		DNSProbeURL:           "https://dns.example/resolve",
		IPv6TraceProbeURL:     "https://[2606:4700:4700::1001]/cdn-cgi/trace",
		IPv6FallbackProbeURL:  "https://v6.example/ip",
		WarpRegistrationURL:   "https://api.cloudflareclient.com/v0a4abc/reg",
		MasqueRegistrationURL: "https://api.cloudflareclient.com/v0a9f01/reg",
		MasqueConnectURI:      "https://cloudflareaccess.com",
		GeoDataSourceOrder:    []string{"github.com", "jsDelivr"},
		DNSResolvers: runtimeDNSResolverResources{
			DomesticResolverIPs:  []string{"9.9.9.9", "2620:fe::fe"},
			DomesticDoHURLs:      []string{"https://9.9.9.9/dns-query"},
			DomesticBootstrapIPs: []string{"9.9.9.9"},
			ForeignDoHIPv4URLs:   []string{"https://8.8.4.4/dns-query"},
			ForeignDoHIPv6URLs:   []string{"https://[2001:4860:4860::8844]/dns-query"},
			DomesticDNSDomains:   []string{"dns.example.com"},
		},
	}
}

func TestApplyRuntimeSourceResourcesUpdatesUpstreamConsumers(t *testing.T) {
	defer applyRuntimeSourceResources(defaultRuntimeResourcesSnapshot())
	applyRuntimeSourceResources(runtimeResourcesSnapshot{
		sources: cloneRuntimeSourceResources(customRuntimeSourceResources()),
		network: runtimeNetworkResources{
			WarpPrimaryPorts:  []int{2500},
			WarpExtendedPorts: []int{5000, 5001},
			MasquePorts:       []int{444, 8444},
			IPv6ScanSeed:      "[2606:4700:d0::a29f:c002]:2409",
		},
		tunables: runtimeTunablesResources{Warp: runtimeWarpTunables{
			ConnectMaxAttempts:         7,
			ConnectEarlyStop:           5,
			VerifyRetryDelaySeconds:    3,
			WarpMinBps:                 512 * 1024,
			WarpSpeedRetries:           3,
			WarpConfirmBytes:           8 << 20,
			WarpConfirmTimeoutSeconds:  18,
			MasqueColdProbeTimeoutSec:  10,
			MasqueColdProbeBudgetSec:   16,
			TunAdapterReadyWaitSeconds: 25,
			TunAdapterPollMS:           300,
		}, VPNGate: runtimeVPNGateTunables{
			CacheTTLSeconds:          7200,
			MaxNodes:                 500,
			ParseCap:                 900,
			ConnectNodes:             40,
			SubFronts:                5,
			FetchTimeoutSeconds:      8,
			ProxyFetchTimeoutSeconds: 30,
			EnrichTimeoutSeconds:     4,
			ProbeJobs:                12,
			ProbeTimeoutSeconds:      4,
			FailTTLSeconds:           900,
			LastTTLSeconds:           7200,
			SpeedTTLSeconds:          7200,
			RaceGraceMS:              2500,
			CloudTimeoutSeconds:      7,
			CloudMaxAgeSeconds:       7200,
		}, OpenVPN: runtimeOpenVPNConnectTunables{
			MaxAttempts:               8,
			HandshakeTimeoutSeconds:   45,
			WarmupGraceSeconds:        3,
			ProvenWarmupWindowSeconds: 15,
			SpeedProbeBytes:           1 << 20,
			SpeedProbeTimeoutSeconds:  25,
			MinBps:                    200 * 1024,
			SpeedRetries:              4,
		}, Psiphon: runtimePsiphonConnectTunables{
			TunnelWaitSeconds:        45,
			SocksWaitSeconds:         9,
			UnderlayProbeTimeout:     20,
			SpeedProbeBytes:          2 << 20,
			SpeedProbeTimeoutSeconds: 15,
			MinBps:                   220 * 1024,
			SpeedRetries:             3,
		}, Health: runtimeHealthGuardTunables{
			IntervalSeconds:     25,
			FailLimit:           5,
			ProbeTimeoutSeconds: 8,
			ProbeBudgetSeconds:  26,
		}, Ranking: runtimeRankingTunables{
			EndpointRankProbeCount: 6,
			MasqueRankProbeCount:   12,
			SpeedTierRatio:         2.25,
			RankSegmentMS:          750,
		}, Subscription: runtimeSubscriptionTunables{
			FetchTimeoutSeconds: 15,
			TotalTimeoutSeconds: 60,
			MaxAttempts:         4,
			RetryDelayMS:        900,
			DelayTestTimeoutMS:  7500,
		}, OpenVPNProbe: runtimeOpenVPNProbeTunables{
			HandshakeAttemptSeconds: 18,
			ReachTimeoutSeconds:     5,
			MinSampleBytes:          4096,
			DownloadWindowSeconds:   8,
			SampleWarmupMS:          300,
			SampleSegmentMS:         200,
			BytesPerNode:            1 << 20,
			TotalBytes:              32 << 20,
			TotalBytesCeiling:       128 << 20,
			PerNodeTimeoutSeconds:   40,
			Concurrency:             12,
			UDPAutoRankConcurrency:  5,
			ProbeMixedPort:          47900,
			ProbeAPIPort:            49100,
		}},
	})

	if vpnGateAPIURL != "https://mirror.example:8443/custom/api?x=1" || vpnGateHost != "mirror.example" ||
		vpnGateAPIPort != 8443 || vpnGateAPIHostHeader != "mirror.example:8443" || vpnGateAPIRequestURI != "/custom/api?x=1" {
		t.Fatalf("VPN Gate API 派生字段错误：url=%q host=%q port=%d header=%q uri=%q",
			vpnGateAPIURL, vpnGateHost, vpnGateAPIPort, vpnGateAPIHostHeader, vpnGateAPIRequestURI)
	}
	if got := vpnGatePoolURLs; !reflect.DeepEqual(got, []string{"https://pool.example/nodes.json"}) {
		t.Fatalf("pool 镜像未更新：%v", got)
	}
	if ipAPIEndpoint != "https://classify.example/batch" || ipWhoEndpoint != "https://who.example/" {
		t.Fatalf("分类服务未更新：ip-api=%q ipwho=%q", ipAPIEndpoint, ipWhoEndpoint)
	}
	if got := dataPlaneSources; !reflect.DeepEqual(got, []string{"https://probe.example/meta", "https://probe.example/ip"}) {
		t.Fatalf("数据面源未更新：%v", got)
	}
	if throughputPrimaryFmt != "https://speed.example/down?bytes=%d" ||
		!reflect.DeepEqual(throughputFallbackURLs, []string{"https://speed.example/fallback.js"}) {
		t.Fatalf("吞吐源未更新：primary=%q fallback=%v", throughputPrimaryFmt, throughputFallbackURLs)
	}
	if probeHandshakeURL != "http://www.gstatic.com/generate_204?probe=custom" ||
		subDelayTestURL != "https://latency.example/generate_204" ||
		coreLatencyProbeURL != "http://www.gstatic.com/generate_204?core=custom" ||
		dnsTunnelProbeURL != "https://dns.example/resolve" ||
		ipv6TraceProbeURL != "https://[2606:4700:4700::1001]/cdn-cgi/trace" ||
		ipv6FallbackProbeURL != "https://v6.example/ip" {
		t.Fatalf("R14 探测源未正确映射：openvpn=%q latency=%q core=%q dns=%q v6trace=%q v6fallback=%q",
			probeHandshakeURL, subDelayTestURL, coreLatencyProbeURL,
			dnsTunnelProbeURL, ipv6TraceProbeURL, ipv6FallbackProbeURL)
	}
	if regBaseURL != "https://api.cloudflareclient.com/v0a4abc/reg" ||
		apiReachURL != "https://api.cloudflareclient.com/" ||
		masqueRegURL != "https://api.cloudflareclient.com/v0a9f01/reg" ||
		masqueConnectURI != "https://cloudflareaccess.com" {
		t.Fatalf("受信注册入口未正确映射：reg=%q reach=%q masque=%q uri=%q",
			regBaseURL, apiReachURL, masqueRegURL, masqueConnectURI)
	}
	if got := core.GeoDataSourceLabels(); !reflect.DeepEqual(got, []string{"github.com", "jsDelivr"}) {
		t.Fatalf("Geo 镜像顺序未应用：%v", got)
	}
	if !reflect.DeepEqual(domesticResolverIPs, []string{"9.9.9.9", "2620:fe::fe"}) ||
		!domesticResolvers["9.9.9.9"] || !domesticResolvers["2620:fe::fe"] ||
		!reflect.DeepEqual(defaultDomesticDNS, []string{"https://9.9.9.9/dns-query"}) ||
		!reflect.DeepEqual(plainDomesticBootstrap, []string{"9.9.9.9"}) ||
		!reflect.DeepEqual(foreignDoHIPv4URLs, []string{"https://8.8.4.4/dns-query"}) ||
		!reflect.DeepEqual(foreignDoHIPv6URLs, []string{"https://[2001:4860:4860::8844]/dns-query"}) ||
		!reflect.DeepEqual(cnDNSDomains, []string{"dns.example.com"}) {
		t.Fatalf("DNS解析器资源未正确映射：ips=%v map=%v domestic=%v bootstrap=%v v4=%v v6=%v domains=%v",
			domesticResolverIPs, domesticResolvers, defaultDomesticDNS, plainDomesticBootstrap,
			foreignDoHIPv4URLs, foreignDoHIPv6URLs, cnDNSDomains)
	}
	if !reflect.DeepEqual(primaryWarpPorts, []int{2500}) || !reflect.DeepEqual(extendedWarpPorts, []int{5000, 5001}) ||
		!reflect.DeepEqual(warpPorts, []int{2500}) || throughDefaultPort != 2500 {
		t.Fatalf("WARP 端口映射错误：primary=%v extended=%v warp=%v default=%d", primaryWarpPorts, extendedWarpPorts, warpPorts, throughDefaultPort)
	}
	if ipv6ScanSeed != "[2606:4700:d0::a29f:c002]:2409" {
		t.Fatalf("IPv6 扫描种子未更新：%q", ipv6ScanSeed)
	}
	if !reflect.DeepEqual(masqueEndpointPorts, []int{444, 8444}) || masqueRoundTargets != len(masquePoolsV4)*2 {
		t.Fatalf("MASQUE 端口映射错误：ports=%v round=%d", masqueEndpointPorts, masqueRoundTargets)
	}
	if connectMaxAttempts != 7 || connectEarlyStop != 5 || verifyRetryDelay != 3*time.Second ||
		warpMinBps != 512*1024 || warpSpeedRetries != 3 || warpConfirmBytes != 8<<20 ||
		warpConfirmTimeout != 18*time.Second || masqueColdProbeTimeout != 10*time.Second ||
		masqueColdProbeBudget != 16*time.Second || tunAdapterReadyWait != 25*time.Second ||
		tunAdapterPoll != 300*time.Millisecond {
		t.Fatalf("WARP 调优参数未正确映射：attempts=%d early=%d retry=%v min=%d speedRetries=%d confirm=%d/%v masque=%v/%v tun=%v/%v",
			connectMaxAttempts, connectEarlyStop, verifyRetryDelay, warpMinBps, warpSpeedRetries,
			warpConfirmBytes, warpConfirmTimeout, masqueColdProbeTimeout, masqueColdProbeBudget, tunAdapterReadyWait, tunAdapterPoll)
	}
	if vpnGateCacheTTL != 7200*time.Second || vpnGateMaxNodes != 500 || vpnGateParseCap != 900 ||
		vpnGateConnectNodes != 40 || vpnGateSubFronts != 5 || vpnGateFetchTimeout != 8*time.Second ||
		vpnGateProxyFetchTimeout != 30*time.Second || vpnGateEnrichTimeout != 4*time.Second ||
		vpnGateProbeJobs != 12 || vpnGateProbeTimeout != 4*time.Second || vpnGateFailTTL != 900*time.Second ||
		vpnGateLastTTL != 7200*time.Second || vpnGateSpeedTTL != 7200*time.Second ||
		vpnGateRaceGrace != 2500*time.Millisecond || vpnGateCloudTimeout != 7*time.Second ||
		vpnGateCloudMaxAge != 7200*time.Second {
		t.Fatalf("VPN Gate 调优参数未正确映射：cache=%v max=%d parse=%d connect=%d fronts=%d fetch=%v proxy=%v enrich=%v jobs=%d probe=%v fail=%v last=%v speed=%v race=%v cloud=%v age=%v",
			vpnGateCacheTTL, vpnGateMaxNodes, vpnGateParseCap, vpnGateConnectNodes, vpnGateSubFronts,
			vpnGateFetchTimeout, vpnGateProxyFetchTimeout, vpnGateEnrichTimeout, vpnGateProbeJobs,
			vpnGateProbeTimeout, vpnGateFailTTL, vpnGateLastTTL, vpnGateSpeedTTL, vpnGateRaceGrace,
			vpnGateCloudTimeout, vpnGateCloudMaxAge)
	}
	if openvpnMaxAttempts != 8 || openvpnHandshakeTimeout != 45 ||
		openvpnWarmupWindow != 48*time.Second || openvpnProvenWarmupWindow != 15*time.Second ||
		openvpnWarmupProbeTimeout != 45*time.Second || openvpnSpeedProbeBytes != 1<<20 ||
		openvpnSpeedProbeTimeout != 25*time.Second || openvpnMinBps != 200*1024 ||
		openvpnSpeedRetries != 4 {
		t.Fatalf("OpenVPN 主连接参数未正确映射：attempts=%d handshake=%d warmup=%v proven=%v probe=%v bytes=%d timeout=%v min=%d retries=%d",
			openvpnMaxAttempts, openvpnHandshakeTimeout, openvpnWarmupWindow, openvpnProvenWarmupWindow,
			openvpnWarmupProbeTimeout, openvpnSpeedProbeBytes, openvpnSpeedProbeTimeout,
			openvpnMinBps, openvpnSpeedRetries)
	}
	if psiphonTunnelWait != 45*time.Second || psiphonSocksWait != 9*time.Second ||
		underlayProbeTimeout != 20*time.Second || psiphonSpeedProbeBytes != 2<<20 ||
		psiphonSpeedProbeTimeout != 15*time.Second || psiphonMinBps != 220*1024 ||
		psiphonSpeedRetries != 3 {
		t.Fatalf("Psiphon 连接参数未正确映射：tunnel=%v socks=%v underlay=%v bytes=%d timeout=%v min=%d retries=%d",
			psiphonTunnelWait, psiphonSocksWait, underlayProbeTimeout, psiphonSpeedProbeBytes,
			psiphonSpeedProbeTimeout, psiphonMinBps, psiphonSpeedRetries)
	}
	if healthInterval != 25*time.Second || healthFailLimit != 5 ||
		probeTimeout != 8*time.Second || probeBudget != 26*time.Second {
		t.Fatalf("健康守护参数未正确映射：interval=%v fail=%d timeout=%v budget=%v",
			healthInterval, healthFailLimit, probeTimeout, probeBudget)
	}
	if endpointRankProbeCount != 6 || masqueRankProbeCount != 12 ||
		speedTierRatio != 2.25 || rankSeg != 750*time.Millisecond {
		t.Fatalf("排序测速参数未正确映射：endpoint=%d masque=%d ratio=%v seg=%v",
			endpointRankProbeCount, masqueRankProbeCount, speedTierRatio, rankSeg)
	}
	if defaultFetchTimeout != 15*time.Second || subscriptionTotalTimeout != 60*time.Second ||
		subscriptionMaxAttempts != 4 || subscriptionRetryDelay != 900*time.Millisecond ||
		subDelayTimeoutMS != 7500 {
		t.Fatalf("订阅调优参数未正确映射：fetch=%v total=%v attempts=%d retry=%v delayTimeout=%d",
			defaultFetchTimeout, subscriptionTotalTimeout, subscriptionMaxAttempts,
			subscriptionRetryDelay, subDelayTimeoutMS)
	}
	if got := tuningGlobalsYAML(); !strings.Contains(got, "url: http://www.gstatic.com/generate_204?core=custom") {
		t.Fatalf("mihomo url-test 未使用运行时核心延迟目标：\n%s", got)
	}
	if probeHandshakeAttempt != 18*time.Second || probeReachTimeout != 5*time.Second || probeMinSampleBytes != 4096 ||
		probeDownloadWindow != 8*time.Second || probeSampleWarmup != 300*time.Millisecond || probeSampleSeg != 200*time.Millisecond ||
		probeBytesPerNodeDefault != 1<<20 || probeTotalBytesDefault != 32<<20 || probeTotalBytesCeiling != 128<<20 ||
		probePerNodeTimeoutDefault != 40*time.Second || probeConcurrencyDefault != 12 || udpAutoRankConcurrency != 5 ||
		defaultProbeMixedPort != 47900 || defaultProbeAPIPort != 49100 {
		t.Fatalf("OpenVPN 探针参数未正确映射：handshake=%v reach=%v min=%d window=%v warmup=%v seg=%v bytes=%d total=%d ceiling=%d perNode=%v concurrency=%d udp=%d ports=%d/%d",
			probeHandshakeAttempt, probeReachTimeout, probeMinSampleBytes, probeDownloadWindow, probeSampleWarmup, probeSampleSeg,
			probeBytesPerNodeDefault, probeTotalBytesDefault, probeTotalBytesCeiling, probePerNodeTimeoutDefault,
			probeConcurrencyDefault, udpAutoRankConcurrency, defaultProbeMixedPort, defaultProbeAPIPort)
	}
}

func TestRuntimeResourcesStartupUsesPortableAppDirOnce(t *testing.T) {
	root := t.TempDir()
	t.Setenv("WARP_CLIENT_HOME", root)
	runtimeResourcesInitOnce = sync.Once{}
	runtimeResourcesActive = runtimeResourcesSnapshot{}
	runtimeResourcesReport = runtimeResourceLoadReport{}
	defer func() {
		runtimeResourcesInitOnce = sync.Once{}
		runtimeResourcesActive = runtimeResourcesSnapshot{}
		runtimeResourcesReport = runtimeResourceLoadReport{}
		applyRuntimeSourceResources(defaultRuntimeResourcesSnapshot())
	}()

	doc := struct {
		Readme        runtimeResourceReadme    `json:"_readme"`
		SchemaVersion int                      `json:"schema_version"`
		Sources       runtimeSourceResources   `json:"sources"`
		Network       runtimeNetworkResources  `json:"network"`
		Tunables      runtimeTunablesResources `json:"tunables"`
	}{
		Readme:        defaultRuntimeResourceReadme(),
		SchemaVersion: runtimeResourcesSchemaVersion,
		Sources:       customRuntimeSourceResources(),
		Network:       defaultRuntimeNetworkResources(),
		Tunables: runtimeTunablesResources{
			Warp:         defaultRuntimeWarpTunables(),
			VPNGate:      defaultRuntimeVPNGateTunables(),
			OpenVPN:      defaultRuntimeOpenVPNConnectTunables(),
			Psiphon:      defaultRuntimePsiphonConnectTunables(),
			Health:       defaultRuntimeHealthGuardTunables(),
			Ranking:      defaultRuntimeRankingTunables(),
			Subscription: defaultRuntimeSubscriptionTunables(),
			OpenVPNProbe: defaultRuntimeOpenVPNProbeTunables(),
		},
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, runtimeResourcesFileName)
	if err := os.WriteFile(path, append(raw, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	logRuntimeResourcesReport()
	if runtimeResourcesReport.Err != nil || runtimeResourcesReport.Created || runtimeResourcesReport.Rewritten || !runtimeResourcesReport.Customized {
		t.Fatalf("稳定自定义文件不应被修复：%+v", runtimeResourcesReport)
	}
	if got := currentRuntimeResources().VPNGateAPIURL(); got != customRuntimeSourceResources().VPNGateAPIURL {
		t.Fatalf("启动快照未读取便携目录文件：%q", got)
	}
	if dataPlaneSources[0] != "https://probe.example/meta" || vpnGateHost != "mirror.example" {
		t.Fatalf("资源快照未应用到运行变量：data=%v host=%q", dataPlaneSources, vpnGateHost)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(append(raw, '\n')) {
		t.Fatal("启动初始化改变了稳定自定义文件")
	}
}

func TestRuntimeResourcesWarpTunablesValidateAndPreserveExtensions(t *testing.T) {
	path := filepath.Join(t.TempDir(), runtimeResourcesFileName)
	input := `{
  "schema_version": 1,
  "tunables": {
    "future_group": "keep-group",
    "warp": {
      "connect_max_attempts": 8,
      "connect_early_stop": 0,
      "warp_min_bps": 2048,
      "warp_speed_retries": 3,
      "warp_confirm_bytes": 1024,
      "warp_confirm_timeout_seconds": 10,
      "masque_cold_probe_timeout_seconds": 10,
      "masque_cold_probe_budget_seconds": 9,
      "tun_adapter_ready_wait_seconds": 5,
      "tun_adapter_poll_ms": 5000,
      "future_warp": "keep-warp"
    }
  }
}`
	if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, report := loadRuntimeResourcesAt(path)
	if report.Err != nil || !report.Rewritten {
		t.Fatalf("调优字段应局部修复：%+v", report)
	}
	w := snap.WarpTunables()
	if w.ConnectMaxAttempts != 8 || w.WarpMinBps != 2048 || w.WarpSpeedRetries != 3 || w.WarpConfirmTimeoutSeconds != 10 {
		t.Fatalf("合法自定义调优值未保留：%+v", w)
	}
	if w.ConnectEarlyStop != 4 || w.VerifyRetryDelaySeconds != 2 || w.WarpConfirmBytes != 24<<20 {
		t.Fatalf("非法/缺失调优字段未回落默认：%+v", w)
	}
	if w.MasqueColdProbeTimeoutSec != 9 || w.MasqueColdProbeBudgetSec != 12 ||
		w.TunAdapterReadyWaitSeconds != 20 || w.TunAdapterPollMS != 250 {
		t.Fatalf("跨字段矛盾未成对回落默认：%+v", w)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "keep-group") || !strings.Contains(string(raw), "keep-warp") {
		t.Fatalf("tunables 未知扩展字段被写回丢失：%s", raw)
	}
}

func TestRuntimeResourceRepairWarningOnlyAfterRepair(t *testing.T) {
	prevLang := uiLang
	defer func() { uiLang = prevLang }()
	uiLang = langZH
	u := &natUI{m: newNatModel()}
	u.addRuntimeResourceModificationWarning(false)
	if len(u.m.logs) != 0 {
		t.Fatalf("首次创建或稳定文件不应显示篡改告警：%+v", u.m.logs)
	}
	u.addRuntimeResourceModificationWarning(true)
	if len(u.m.logs) != 1 {
		t.Fatalf("修复后应只追加一条告警，得到 %d 条", len(u.m.logs))
	}
	if got := u.m.logs[0]; got.lv != 1 || got.text != "请勿随意变更文件，会影响软件性能和使用。" {
		t.Fatalf("中文修复告警不符合要求：%+v", got)
	}

	uiLang = langEN
	u.m.logs = nil
	u.addRuntimeResourceModificationWarning(true)
	if len(u.m.logs) != 1 || u.m.logs[0].text != "Do not modify this file casually; it can affect performance and usability." {
		t.Fatalf("英文修复告警不符合要求：%+v", u.m.logs)
	}
}

func TestRuntimeResourceWarningAppearsAtBottomOnFirstLogsOpen(t *testing.T) {
	prevLang := uiLang
	defer func() { uiLang = prevLang }()
	uiLang = langZH
	m := newNatModel()
	m.runtimeWarningPending = true
	u := &natUI{m: m}
	u.gotoPage(pageLogs)
	if m.runtimeWarningPending {
		t.Fatal("首次打开日志页后待提示标记应清除")
	}
	if len(m.logs) != 1 || m.logs[0].lv != 1 || m.logs[0].text != "请勿随意变更文件，会影响软件性能和使用。" {
		t.Fatalf("首次打开日志页未在最新行追加告警：%+v", m.logs)
	}
	u.gotoPage(pageHome)
	u.gotoPage(pageLogs)
	if len(m.logs) != 1 {
		t.Fatalf("同一启动轮不应重复追加告警：%d 条", len(m.logs))
	}
}

func TestRuntimeResourcesVPNGateTunablesValidateCrossFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), runtimeResourcesFileName)
	input := `{
  "schema_version": 1,
  "tunables": {
    "vpngate": {
      "cache_ttl_seconds": 7200,
      "max_nodes": 100,
      "parse_cap": 50,
      "connect_nodes": 150,
      "proxy_fetch_timeout_seconds": 0,
      "probe_timeout_seconds": 999,
      "fail_ttl_seconds": 0,
      "race_grace_ms": 2000,
      "future_vpngate": "keep-vg"
    }
  }
}`
	if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, report := loadRuntimeResourcesAt(path)
	if report.Err != nil || !report.Rewritten {
		t.Fatalf("VPN Gate 调优字段应校验修复：%+v", report)
	}
	g := snap.VPNGateTunables()
	if g.CacheTTLSeconds != 7200 || g.FailTTLSeconds != 0 || g.RaceGraceMS != 2000 {
		t.Fatalf("合法自定义 VPN Gate 参数未保留：%+v", g)
	}
	if g.MaxNodes != 300 || g.ParseCap != 600 || g.ConnectNodes != 24 {
		t.Fatalf("max/parse/connect 约束矛盾未成组回落默认：%+v", g)
	}
	if g.ProxyFetchTimeoutSeconds != 25 || g.ProbeTimeoutSeconds != 3 {
		t.Fatalf("非法超时未回落默认：%+v", g)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "keep-vg") {
		t.Fatalf("vpngate 未知扩展字段被写回丢失：%s", raw)
	}
}

func TestRuntimeResourcesOpenVPNConnectTunablesValidateAndDerive(t *testing.T) {
	path := filepath.Join(t.TempDir(), runtimeResourcesFileName)
	input := `{
  "schema_version": 1,
  "tunables": {
    "openvpn": {
      "max_attempts": 6,
      "handshake_timeout_seconds": 40,
      "warmup_grace_seconds": 3,
      "proven_warmup_window_seconds": 43,
      "speed_probe_bytes": 1048576,
      "speed_probe_timeout_seconds": 0,
      "min_bps": 204800,
      "speed_retries": 99,
      "future_openvpn": "keep-openvpn"
    }
  }
}`
	if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, report := loadRuntimeResourcesAt(path)
	if report.Err != nil || !report.Rewritten {
		t.Fatalf("OpenVPN 主连接调优字段应校验修复：%+v", report)
	}
	got := snap.OpenVPNConnectTunables()
	if got.MaxAttempts != 6 || got.SpeedProbeBytes != 1<<20 || got.MinBps != 204800 {
		t.Fatalf("合法自定义 OpenVPN 参数未保留：%+v", got)
	}
	if got.HandshakeTimeoutSeconds != 30 || got.WarmupGraceSeconds != 2 || got.ProvenWarmupWindowSeconds != 14 {
		t.Fatalf("短窗口不小于完整窗口时，派生组未回落默认：%+v", got)
	}
	if got.SpeedProbeTimeoutSeconds != 20 || got.SpeedRetries != 2 {
		t.Fatalf("非法/缺失 OpenVPN 字段未回落默认：%+v", got)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "keep-openvpn") {
		t.Fatalf("openvpn 未知扩展字段被写回丢失：%s", raw)
	}
}

func TestRuntimeResourcesPsiphonConnectTunablesValidateAndPreserve(t *testing.T) {
	path := filepath.Join(t.TempDir(), runtimeResourcesFileName)
	input := `{
  "schema_version": 1,
  "tunables": {
    "psiphon": {
      "tunnel_wait_seconds": 60,
      "socks_wait_seconds": 0,
      "underlay_probe_timeout_seconds": 30,
      "speed_probe_bytes": 1048576,
      "speed_probe_timeout_seconds": 15,
      "min_bps": 204800,
      "speed_retries": 99,
      "future_psiphon": "keep-psiphon"
    }
  }
}`
	if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, report := loadRuntimeResourcesAt(path)
	if report.Err != nil || !report.Rewritten {
		t.Fatalf("Psiphon 连接调优字段应校验修复：%+v", report)
	}
	got := snap.PsiphonConnectTunables()
	if got.TunnelWaitSeconds != 60 || got.UnderlayProbeTimeout != 30 ||
		got.SpeedProbeBytes != 1<<20 || got.SpeedProbeTimeoutSeconds != 15 || got.MinBps != 204800 {
		t.Fatalf("合法自定义 Psiphon 参数未保留：%+v", got)
	}
	if got.SocksWaitSeconds != 12 || got.SpeedRetries != 1 {
		t.Fatalf("非法/缺失 Psiphon 字段未回落默认：%+v", got)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "keep-psiphon") {
		t.Fatalf("psiphon 未知扩展字段被写回丢失：%s", raw)
	}
}

func TestRuntimeResourcesHealthGuardTunablesValidateCrossFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), runtimeResourcesFileName)
	input := `{
  "schema_version": 1,
  "tunables": {
    "health": {
      "interval_seconds": 0,
      "fail_limit": 4,
      "probe_timeout_seconds": 20,
      "probe_budget_seconds": 15,
      "future_health": "keep-health"
    }
  }
}`
	if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, report := loadRuntimeResourcesAt(path)
	if report.Err != nil || !report.Rewritten {
		t.Fatalf("健康守护调优字段应校验修复：%+v", report)
	}
	got := snap.HealthGuardTunables()
	if got.FailLimit != 4 {
		t.Fatalf("合法自定义健康守护阈值未保留：%+v", got)
	}
	if got.IntervalSeconds != 10 || got.ProbeTimeoutSeconds != 5 || got.ProbeBudgetSeconds != 17 {
		t.Fatalf("非法轮询或矛盾探测窗口未回落默认：%+v", got)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "keep-health") {
		t.Fatalf("health 未知扩展字段被写回丢失：%s", raw)
	}
}

func TestRuntimeResourcesRankingTunablesValidateCrossFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), runtimeResourcesFileName)
	input := `{
  "schema_version": 1,
  "tunables": {
    "ranking": {
      "endpoint_rank_probe_count": 10,
      "masque_rank_probe_count": 8,
      "speed_tier_ratio": 1,
      "rank_segment_ms": 250,
      "future_ranking": "keep-ranking"
    }
  }
}`
	if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, report := loadRuntimeResourcesAt(path)
	if report.Err != nil || !report.Rewritten {
		t.Fatalf("排序测速调优字段应校验修复：%+v", report)
	}
	got := snap.RankingTunables()
	if got.RankSegmentMS != 250 {
		t.Fatalf("合法自定义分段宽度未保留：%+v", got)
	}
	if got.EndpointRankProbeCount != 4 || got.MasqueRankProbeCount != 8 {
		t.Fatalf("MASQUE 候选数小于普通端点时未成对回落默认：%+v", got)
	}
	if got.SpeedTierRatio != 1.5 {
		t.Fatalf("非法的速度档位倍率未回落默认：%+v", got)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "keep-ranking") {
		t.Fatalf("ranking 未知扩展字段被写回丢失：%s", raw)
	}
}

func TestRuntimeResourcesR14SourcesNetworkSubscriptionValidate(t *testing.T) {
	path := filepath.Join(t.TempDir(), runtimeResourcesFileName)
	input := `{
  "schema_version": 1,
  "sources": {
    "openvpn_probe_url": "http://evil.example/generate_204",
    "latency_probe_url": "http://www.gstatic.com/generate_204",
    "core_latency_probe_url": "https://core.example/generate_204",
    "dns_probe_url": "http://dns.example/resolve",
    "ipv6_trace_probe_url": "https://example.com/trace",
    "ipv6_fallback_probe_url": "https://api6.example/ip",
    "warp_registration_url": "http://api.cloudflareclient.com/v0a4005/reg",
    "masque_registration_url": "https://evil.example/v0a4471/reg",
    "masque_connect_uri": "https://cloudflareaccess.com.evil",
    "geo_data_source_order": ["github.com", "evil.example"],
    "future_source": "keep-r14"
  },
  "network": {
    "ipv6_scan_seed": "192.0.2.1:2408",
    "future_network": "keep-r14-network"
  },
  "tunables": {
    "subscription": {
      "fetch_timeout_seconds": 30,
      "total_timeout_seconds": 20,
      "max_attempts": 4,
      "retry_delay_ms": 900,
      "delay_test_timeout_ms": 7500,
      "future_subscription": "keep-sub"
    }
  }
}`
	if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, report := loadRuntimeResourcesAt(path)
	if report.Err != nil || !report.Rewritten {
		t.Fatalf("R14 低风险字段应校验修复：%+v", report)
	}
	src := snap.sources
	if src.OpenVPNProbeURL != defaultRuntimeSourceResources().OpenVPNProbeURL ||
		src.LatencyProbeURL != defaultRuntimeSourceResources().LatencyProbeURL ||
		src.DNSProbeURL != defaultRuntimeSourceResources().DNSProbeURL ||
		src.IPv6TraceProbeURL != defaultRuntimeSourceResources().IPv6TraceProbeURL {
		t.Fatalf("非法协议/地址族探测 URL 未回落默认：%+v", src)
	}
	if src.CoreLatencyProbeURL != "https://core.example/generate_204" ||
		src.IPv6FallbackProbeURL != "https://api6.example/ip" {
		t.Fatalf("合法自定义探测 URL 未保留：%+v", src)
	}
	if src.WarpRegistrationURL != defaultRuntimeSourceResources().WarpRegistrationURL ||
		src.MasqueRegistrationURL != defaultRuntimeSourceResources().MasqueRegistrationURL ||
		src.MasqueConnectURI != defaultRuntimeSourceResources().MasqueConnectURI ||
		!reflect.DeepEqual(src.GeoDataSourceOrder, defaultRuntimeSourceResources().GeoDataSourceOrder) {
		t.Fatalf("恶意注册入口或未批准 Geo 镜像未回落默认：%+v", src)
	}
	if snap.IPv6ScanSeed() != defaultRuntimeNetworkResources().IPv6ScanSeed {
		t.Fatalf("非 IPv6 扫描种子未回落默认：%q", snap.IPv6ScanSeed())
	}
	sub := snap.SubscriptionTunables()
	if sub.MaxAttempts != 4 || sub.RetryDelayMS != 900 || sub.DelayTestTimeoutMS != 7500 {
		t.Fatalf("合法订阅调优值未保留：%+v", sub)
	}
	if sub.FetchTimeoutSeconds != 20 || sub.TotalTimeoutSeconds != 50 {
		t.Fatalf("父子超时矛盾未成对回落默认：%+v", sub)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, marker := range []string{"keep-r14", "keep-r14-network", "keep-sub"} {
		if !strings.Contains(text, marker) {
			t.Fatalf("R14 未知扩展字段 %q 被写回丢失：%s", marker, raw)
		}
	}
}

func TestRuntimeResourcesDNSResolversRejectUnsafeAddresses(t *testing.T) {
	path := filepath.Join(t.TempDir(), runtimeResourcesFileName)
	input := `{
  "schema_version": 1,
  "sources": {
    "dns_resolvers": {
      "domestic_resolver_ips": ["198.18.0.2", "223.5.5.5"],
      "domestic_doh_urls": ["http://223.6.6.6/dns-query"],
      "domestic_bootstrap_ips": ["alidns.com"],
      "foreign_doh_ipv4_urls": ["https://[2606:4700:4700::1111]/dns-query"],
      "foreign_doh_ipv6_urls": ["https://8.8.8.8/dns-query"],
      "domestic_dns_domains": ["*.alidns.com"],
      "future_dns": "keep-dns"
    }
  }
}`
	if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, report := loadRuntimeResourcesAt(path)
	if report.Err != nil || !report.Rewritten {
		t.Fatalf("非法 DNS 解析器资源应回落：%+v", report)
	}
	if !reflect.DeepEqual(snap.sources.DNSResolvers, defaultRuntimeSourceResources().DNSResolvers) {
		t.Fatalf("非法 DNS 解析器未完整回落默认：%+v", snap.sources.DNSResolvers)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "keep-dns") {
		t.Fatalf("dns_resolvers 未知扩展字段被写回丢失：%s", raw)
	}
}

func TestParseLocalProbeReplySupportsSharedMetadataSources(t *testing.T) {
	cases := []struct {
		name, body, ip, cc, city string
		ok                       bool
	}{
		{"cloudflare meta", `{"clientIp":"198.51.100.7","country":"JP","city":"Tokyo"}`, "198.51.100.7", "JP", "Tokyo", true},
		{"ipwho", `{"ip":"203.0.113.8","country_code":"DE","city":"Berlin"}`, "203.0.113.8", "DE", "Berlin", true},
		{"plain echo", "198.51.100.9\n", "198.51.100.9", "", "", true},
		{"trace", "ip=203.0.113.10\nloc=US\ncolo=LAX\n", "203.0.113.10", "US", "LAX", true},
		{"static object", "window.__STATIC__ = true;", "", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ip, cc, city, ok := parseLocalProbeReply([]byte(tc.body))
			if ok != tc.ok || ip != tc.ip || cc != tc.cc || city != tc.city {
				t.Fatalf("parseLocalProbeReply() = %q,%q,%q,%v want %q,%q,%q,%v",
					ip, cc, city, ok, tc.ip, tc.cc, tc.city, tc.ok)
			}
		})
	}
}

type redirectRoundTripper struct{ calls atomic.Int32 }

func (r *redirectRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	r.calls.Add(1)
	return &http.Response{
		StatusCode: http.StatusTemporaryRedirect,
		Header:     http.Header{"Location": []string{"https://evil.example/capture"}},
		Body:       io.NopCloser(strings.NewReader("")),
		Request:    req,
	}, nil
}

func TestRegistrationJSONRejectsRedirectBeforeCredentialLeak(t *testing.T) {
	transport := &redirectRoundTripper{}
	client := &http.Client{Transport: transport}
	_, err := doJSONAs(context.Background(), client, http.MethodGet, "https://api.cloudflareclient.com/v0a4005/reg",
		"must-not-leak", "ua", "ver", map[string]string{"probe": "redirect"})
	if err == nil || !strings.Contains(err.Error(), "拒绝重定向") {
		t.Fatalf("注册重定向未明确拒绝：%v", err)
	}
	if got := transport.calls.Load(); got != 1 {
		t.Fatalf("带凭据的注册请求在拒绝重定向前发生了额外网络调用：%d", got)
	}
}

func TestSetGeoDataSourceOrderRejectsUnknownWithoutMutation(t *testing.T) {
	defer core.SetGeoDataSourceOrder(defaultRuntimeSourceResources().GeoDataSourceOrder)
	before := core.GeoDataSourceLabels()
	if err := core.SetGeoDataSourceOrder([]string{"github.com", "evil.example"}); err == nil {
		t.Fatal("未知 Geo 镜像未被拒绝")
	}
	if after := core.GeoDataSourceLabels(); !reflect.DeepEqual(after, before) {
		t.Fatalf("非法 Geo 镜像列表污染了既有顺序：before=%v after=%v", before, after)
	}
}

func TestRuntimeResourcesOpenVPNProbeTunablesValidateCrossFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), runtimeResourcesFileName)
	input := `{
  "schema_version": 1,
  "tunables": {
    "openvpn_probe": {
      "handshake_attempt_seconds": 100,
      "reach_timeout_seconds": 0,
      "min_sample_bytes": 1048576,
      "download_window_seconds": 1,
      "sample_warmup_ms": 400,
      "sample_segment_ms": 700,
      "bytes_per_node": 262144,
      "total_bytes": 524288,
      "total_bytes_ceiling": 33554432,
      "per_node_timeout_seconds": 10,
      "concurrency": 2,
      "udp_auto_rank_concurrency": 3,
      "probe_mixed_port": 5000,
      "probe_api_port": 5000,
      "future_probe": "keep-probe"
    }
  }
}`
	if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, report := loadRuntimeResourcesAt(path)
	if report.Err != nil || !report.Rewritten {
		t.Fatalf("OpenVPN 探针调优字段应校验修复：%+v", report)
	}
	got := snap.OpenVPNProbeTunables()
	if got != defaultRuntimeOpenVPNProbeTunables() {
		t.Fatalf("矛盾探针预算未成组回落默认：%+v", got)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "keep-probe") {
		t.Fatalf("openvpn_probe 未知扩展字段被写回丢失：%s", raw)
	}
}
