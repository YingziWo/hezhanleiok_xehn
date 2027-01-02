package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/xhwarp/warp-client/internal/core"
)

const (
	runtimeResourcesSchemaVersion = 1
	runtimeResourcesFileName      = "runtime-resources.json"
)

var errRuntimeResourcesNewerSchema = errors.New("runtime-resources.json 来自更新版本的 XEHN")

// runtimeResourceReadme 是写入资源文件开头的双语使用边界。JSON 没有注释，
// 因此将它作为普通对象保存在 `_readme`；加载器每次启动都会恢复为内置说明，
// 用户修改这段话不会改变程序行为，也不会触发表篡改告警。
type runtimeResourceReadme struct {
	Chinese []string `json:"zh-CN"`
	English []string `json:"en"`
}

func defaultRuntimeResourceReadme() runtimeResourceReadme {
	return runtimeResourceReadme{
		Chinese: []string{
			"用途：本文件是 XEHN 的运行时资源覆盖文件，只保存可变的公共上游地址、端口和调优数值。",
			"允许：仅修改或补充 schema 已定义字段中的合法值；列表可按字段规范增加、删除、排序，但不得超过去重与长度上限。",
			"不允许：不要写入账号、私钥、令牌、命令、脚本、程序、HTML或其他可执行内容；不要添加未定义字段来期待新功能，未知字段只会原样保留但不会生效；不能关闭 TLS、协议安全、DNS守护、路由、防火墙或清理校验。",
			"规范：字段名和类型必须保持原样；URL使用该字段规定的协议与可信主机；端口、时长、并发、字节数和倍率必须在允许范围内；跨字段矛盾会按组回落默认值。",
			"生效：修改前请备份。合法修改或修复仅在下次启动生效，运行中只告警不热更新；非法或损坏字段会自动恢复默认并生成 .bak。",
			"恢复：不确定或配置错误时删除本文件并重启程序，会自动重建内置默认值；不要用猜测的地址或随意编写的外部文件替代默认配置。",
		},
		English: []string{
			"Purpose: This is XEHN's runtime resource override file. It stores only mutable public upstream addresses, ports, and tuning values.",
			"Allowed: Change or extend values only in schema-defined fields. Lists may be added to, removed from, or reordered within their documented limits and validation rules.",
			"Not allowed: Never place accounts, private keys, tokens, commands, scripts, executables, HTML, or other executable content here. Undefined fields are preserved but ignored and do not enable features. This file cannot disable TLS, protocol security, DNS guard, routing, firewall, or cleanup checks.",
			"Format: Keep field names and JSON types unchanged. URLs must use the protocol and trusted hosts required by that field. Ports, durations, concurrency, byte budgets, and ratios must stay within valid ranges. Conflicting related fields fall back to defaults as a group.",
			"Activation: Back up before editing. Valid changes and repairs take effect on the next start only; a running process warns but never hot-reloads. Invalid or corrupt fields fall back automatically and a .bak is created.",
			"Recovery: If unsure or misconfigured, delete this file and restart XEHN to rebuild built-in defaults. Never replace defaults with guessed addresses or untrusted files.",
		},
	}
}

var runtimeRegistrationPathRE = regexp.MustCompile(`^/v0a[0-9a-f]{4}/reg$`)
var runtimeDNSDomainRE = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)

// runtimeSourceResources 是阶段 3 将迁入业务调用的第一批上游地址。
// 当前只由加载器维护，运行路径仍读取原常量，确保资源外置基础设施先独立验证。
type runtimeSourceResources struct {
	VPNGateAPIURL          string                      `json:"vpngate_api_url"`
	VPNGatePoolURLs        []string                    `json:"vpngate_pool_urls"`
	IPAPIBatchURL          string                      `json:"ip_api_batch_url"`
	IPWhoBaseURL           string                      `json:"ipwho_base_url"`
	DataPlaneURLs          []string                    `json:"data_plane_urls"`
	ThroughputPrimaryURL   string                      `json:"throughput_primary_url"`
	ThroughputFallbackURLs []string                    `json:"throughput_fallback_urls"`
	OpenVPNProbeURL        string                      `json:"openvpn_probe_url"`
	LatencyProbeURL        string                      `json:"latency_probe_url"`
	CoreLatencyProbeURL    string                      `json:"core_latency_probe_url"`
	DNSProbeURL            string                      `json:"dns_probe_url"`
	IPv6TraceProbeURL      string                      `json:"ipv6_trace_probe_url"`
	IPv6FallbackProbeURL   string                      `json:"ipv6_fallback_probe_url"`
	WarpRegistrationURL    string                      `json:"warp_registration_url"`
	MasqueRegistrationURL  string                      `json:"masque_registration_url"`
	MasqueConnectURI       string                      `json:"masque_connect_uri"`
	GeoDataSourceOrder     []string                    `json:"geo_data_source_order"`
	DNSResolvers           runtimeDNSResolverResources `json:"dns_resolvers"`
}

// runtimeDNSResolverResources 只保存公共 DNS 服务地址。TUN 内部对端、ULA、
// 本地监听端口和 DNS 守护算法不在此组，继续由代码管理。
type runtimeDNSResolverResources struct {
	DomesticResolverIPs  []string `json:"domestic_resolver_ips"`
	DomesticDoHURLs      []string `json:"domestic_doh_urls"`
	DomesticBootstrapIPs []string `json:"domestic_bootstrap_ips"`
	ForeignDoHIPv4URLs   []string `json:"foreign_doh_ipv4_urls"`
	ForeignDoHIPv6URLs   []string `json:"foreign_doh_ipv6_urls"`
	DomesticDNSDomains   []string `json:"domestic_dns_domains"`
}

// runtimeNetworkResources 是阶段 4 的端口表。端口属于协议可用性边界，
// 只允许合法端口整数并限制列表长度；核心能力检查仍由原扫描流程执行。
type runtimeNetworkResources struct {
	WarpPrimaryPorts  []int  `json:"warp_primary_ports"`
	WarpExtendedPorts []int  `json:"warp_extended_ports"`
	MasquePorts       []int  `json:"masque_ports"`
	IPv6ScanSeed      string `json:"ipv6_scan_seed"`
}

// runtimeWarpTunables 是 WARP/MASQUE 连接预算与 TUN 就绪参数。
// 字段名直接带单位，避免无单位整数被误改数量级。
type runtimeWarpTunables struct {
	ConnectMaxAttempts         int   `json:"connect_max_attempts"`
	ConnectEarlyStop           int   `json:"connect_early_stop"`
	VerifyRetryDelaySeconds    int   `json:"verify_retry_delay_seconds"`
	WarpMinBps                 int64 `json:"warp_min_bps"`
	WarpSpeedRetries           int   `json:"warp_speed_retries"`
	WarpConfirmBytes           int   `json:"warp_confirm_bytes"`
	WarpConfirmTimeoutSeconds  int   `json:"warp_confirm_timeout_seconds"`
	MasqueColdProbeTimeoutSec  int   `json:"masque_cold_probe_timeout_seconds"`
	MasqueColdProbeBudgetSec   int   `json:"masque_cold_probe_budget_seconds"`
	TunAdapterReadyWaitSeconds int   `json:"tun_adapter_ready_wait_seconds"`
	TunAdapterPollMS           int   `json:"tun_adapter_poll_ms"`
}

type runtimeTunablesResources struct {
	Warp         runtimeWarpTunables           `json:"warp"`
	VPNGate      runtimeVPNGateTunables        `json:"vpngate"`
	OpenVPN      runtimeOpenVPNConnectTunables `json:"openvpn"`
	Psiphon      runtimePsiphonConnectTunables `json:"psiphon"`
	Health       runtimeHealthGuardTunables    `json:"health"`
	Ranking      runtimeRankingTunables        `json:"ranking"`
	Subscription runtimeSubscriptionTunables   `json:"subscription"`
	OpenVPNProbe runtimeOpenVPNProbeTunables   `json:"openvpn_probe"`
}

// runtimeOpenVPNConnectTunables 是实际建立一个 OpenVPN 出口时的候选、
// 握手、速度门槛与测速预算。自动测速探针使用独立 openvpn_probe 组，
// 两组互不覆盖；完整握手窗口和单次控制器预热上限由这里的基础字段派生。
type runtimeOpenVPNConnectTunables struct {
	MaxAttempts               int   `json:"max_attempts"`
	HandshakeTimeoutSeconds   int   `json:"handshake_timeout_seconds"`
	WarmupGraceSeconds        int   `json:"warmup_grace_seconds"`
	ProvenWarmupWindowSeconds int   `json:"proven_warmup_window_seconds"`
	SpeedProbeBytes           int   `json:"speed_probe_bytes"`
	SpeedProbeTimeoutSeconds  int   `json:"speed_probe_timeout_seconds"`
	MinBps                    int64 `json:"min_bps"`
	SpeedRetries              int   `json:"speed_retries"`
}

// runtimePsiphonConnectTunables 是实际连接 Psiphon 出口时等待底座数据面、
// 侧车本地 SOCKS、真实隧道通知以及验证出口速度的预算。它属于连接路径，
// 不控制健康守护连续重启次数或协议加密参数。
type runtimePsiphonConnectTunables struct {
	TunnelWaitSeconds        int   `json:"tunnel_wait_seconds"`
	SocksWaitSeconds         int   `json:"socks_wait_seconds"`
	UnderlayProbeTimeout     int   `json:"underlay_probe_timeout_seconds"`
	SpeedProbeBytes          int   `json:"speed_probe_bytes"`
	SpeedProbeTimeoutSeconds int   `json:"speed_probe_timeout_seconds"`
	MinBps                   int64 `json:"min_bps"`
	SpeedRetries             int   `json:"speed_retries"`
}

// runtimeHealthGuardTunables 是独立健康守护的轮询与判定预算。probe_* 同时
// 服务首次连接的稳态数据面探测；MASQUE 冷启动专用窗口仍属于 tunables.warp，
// 不会被这里的常规超时覆盖。
type runtimeHealthGuardTunables struct {
	IntervalSeconds     int `json:"interval_seconds"`
	FailLimit           int `json:"fail_limit"`
	ProbeTimeoutSeconds int `json:"probe_timeout_seconds"`
	ProbeBudgetSeconds  int `json:"probe_budget_seconds"`
}

// runtimeRankingTunables 是端点速度排序的采样范围与通用测速口径。排序模式
// 本身仍由用户设置或环境变量选择；本组只控制最多测几个候选、档位倍率与
// 稳态采样的分段宽度，不开放核心能力探测、并发流数或中位值算法。
type runtimeRankingTunables struct {
	EndpointRankProbeCount int     `json:"endpoint_rank_probe_count"`
	MasqueRankProbeCount   int     `json:"masque_rank_probe_count"`
	SpeedTierRatio         float64 `json:"speed_tier_ratio"`
	RankSegmentMS          int     `json:"rank_segment_ms"`
}

// runtimeSubscriptionTunables 是导入订阅与订阅节点延迟测试的等待/重试预算。
// 它不开放订阅 URL、SSRF 主机校验、响应体上限或节点字段白名单。
type runtimeSubscriptionTunables struct {
	FetchTimeoutSeconds int `json:"fetch_timeout_seconds"`
	TotalTimeoutSeconds int `json:"total_timeout_seconds"`
	MaxAttempts         int `json:"max_attempts"`
	RetryDelayMS        int `json:"retry_delay_ms"`
	DelayTestTimeoutMS  int `json:"delay_test_timeout_ms"`
}

// runtimeOpenVPNProbeTunables 是手动测速与 UDP 自动排序共用的 OpenVPN 探针预算。
type runtimeOpenVPNProbeTunables struct {
	HandshakeAttemptSeconds int   `json:"handshake_attempt_seconds"`
	ReachTimeoutSeconds     int   `json:"reach_timeout_seconds"`
	MinSampleBytes          int64 `json:"min_sample_bytes"`
	DownloadWindowSeconds   int   `json:"download_window_seconds"`
	SampleWarmupMS          int   `json:"sample_warmup_ms"`
	SampleSegmentMS         int   `json:"sample_segment_ms"`
	BytesPerNode            int   `json:"bytes_per_node"`
	TotalBytes              int64 `json:"total_bytes"`
	TotalBytesCeiling       int64 `json:"total_bytes_ceiling"`
	PerNodeTimeoutSeconds   int   `json:"per_node_timeout_seconds"`
	Concurrency             int   `json:"concurrency"`
	UDPAutoRankConcurrency  int   `json:"udp_auto_rank_concurrency"`
	ProbeMixedPort          int   `json:"probe_mixed_port"`
	ProbeAPIPort            int   `json:"probe_api_port"`
}

// runtimeVPNGateTunables 是 VPN Gate 拉取、缓存、候选和失败记忆参数。
type runtimeVPNGateTunables struct {
	CacheTTLSeconds          int `json:"cache_ttl_seconds"`
	MaxNodes                 int `json:"max_nodes"`
	ParseCap                 int `json:"parse_cap"`
	ConnectNodes             int `json:"connect_nodes"`
	SubFronts                int `json:"subscription_fronts"`
	FetchTimeoutSeconds      int `json:"fetch_timeout_seconds"`
	ProxyFetchTimeoutSeconds int `json:"proxy_fetch_timeout_seconds"`
	EnrichTimeoutSeconds     int `json:"enrich_timeout_seconds"`
	ProbeJobs                int `json:"probe_jobs"`
	ProbeTimeoutSeconds      int `json:"probe_timeout_seconds"`
	FailTTLSeconds           int `json:"fail_ttl_seconds"`
	LastTTLSeconds           int `json:"last_ttl_seconds"`
	SpeedTTLSeconds          int `json:"speed_ttl_seconds"`
	RaceGraceMS              int `json:"race_grace_ms"`
	CloudTimeoutSeconds      int `json:"cloud_timeout_seconds"`
	CloudMaxAgeSeconds       int `json:"cloud_max_age_seconds"`
}

type runtimeResourcesSnapshot struct {
	sources  runtimeSourceResources
	network  runtimeNetworkResources
	tunables runtimeTunablesResources
}

// runtimeResourceLoadReport 记录启动初始化对资源文件做过什么，供日志和排错使用。
// 它不包含任何节点 Profile、账号或凭据。
type runtimeResourceLoadReport struct {
	Path           string
	Created        bool
	Rewritten      bool
	RepairedFields []string
	BackupPath     string
	NewerSchema    bool
	Customized     bool
	Err            error
}

func defaultRuntimeSourceResources() runtimeSourceResources {
	return runtimeSourceResources{
		VPNGateAPIURL: "https://www.vpngate.net/api/iphone/",
		VPNGatePoolURLs: []string{
			"https://ghproxy.net/https://raw.githubusercontent.com/hezhanleiok/xehn/pool/nodes.json",
			"https://cdn.jsdelivr.net/gh/hezhanleiok/xehn@pool/nodes.json",
			"https://raw.githubusercontent.com/hezhanleiok/xehn/pool/nodes.json",
		},
		IPAPIBatchURL: "http://ip-api.com/batch?fields=status,countryCode,isp,org,as,mobile,proxy,hosting,query",
		IPWhoBaseURL:  "https://ipwho.is/",
		DataPlaneURLs: []string{
			"https://speed.cloudflare.com/meta",
			"https://api64.ipify.org",
			"https://www.cloudflare.com/cdn-cgi/trace",
			"https://checkip.amazonaws.com",
			"https://cdn.jsdelivr.net/npm/three@0.160.0/build/three.min.js",
		},
		ThroughputPrimaryURL: "https://speed.cloudflare.com/__down?bytes=%d",
		ThroughputFallbackURLs: []string{
			"https://cdn.jsdelivr.net/npm/three@0.160.0/build/three.min.js",
			"https://ajax.googleapis.com/ajax/libs/threejs/r84/three.min.js",
			"https://unpkg.com/three@0.160.0/build/three.min.js",
		},
		OpenVPNProbeURL:       "http://www.gstatic.com/generate_204",
		LatencyProbeURL:       "https://www.gstatic.com/generate_204",
		CoreLatencyProbeURL:   "http://www.gstatic.com/generate_204",
		DNSProbeURL:           "https://dns.google/resolve?name=cloudflare.com&type=A",
		IPv6TraceProbeURL:     "https://[2606:4700:4700::1111]/cdn-cgi/trace",
		IPv6FallbackProbeURL:  "https://api6.ipify.org",
		WarpRegistrationURL:   "https://api.cloudflareclient.com/v0a4005/reg",
		MasqueRegistrationURL: "https://api.cloudflareclient.com/v0a4471/reg",
		MasqueConnectURI:      "https://cloudflareaccess.com",
		GeoDataSourceOrder:    []string{"jsDelivr", "Fastly", "ghproxy.net", "gh-proxy.com", "github.com"},
		DNSResolvers: runtimeDNSResolverResources{
			DomesticResolverIPs:  []string{"223.5.5.5", "223.6.6.6", "119.29.29.29", "182.254.116.116", "114.114.114.114", "114.114.115.115", "180.76.76.76", "2400:3200::1", "2400:3200:baba::1", "2402:4e00::"},
			DomesticDoHURLs:      []string{"https://223.6.6.6/dns-query", "https://1.12.12.12/dns-query"},
			DomesticBootstrapIPs: []string{"223.5.5.5", "119.29.29.29"},
			ForeignDoHIPv4URLs:   []string{"https://8.8.8.8/dns-query", "https://1.1.1.1/dns-query", "https://1.0.0.1/dns-query"},
			ForeignDoHIPv6URLs:   []string{"https://[2606:4700:4700::1111]/dns-query", "https://[2606:4700:4700::1001]/dns-query", "https://[2001:4860:4860::8888]/dns-query"},
			DomesticDNSDomains:   []string{"alidns.com", "doh.pub", "dot.pub", "360.cn", "onedns.net"},
		},
	}
}

func defaultRuntimeNetworkResources() runtimeNetworkResources {
	return runtimeNetworkResources{
		WarpPrimaryPorts: []int{2408, 500, 1701, 4500},
		WarpExtendedPorts: []int{
			854, 859, 864, 878, 880, 890, 891, 894, 903, 908,
			928, 934, 939, 942, 943, 945, 946, 955, 968, 987,
			988, 1002, 1010, 1014, 1018, 1070, 1074, 1180, 1387, 1843,
			2371, 2506, 3138, 3476, 3581, 3854, 4177, 4198, 4233, 5279,
			5956, 7103, 7152, 7156, 7281, 7559, 8319, 8742, 8854, 8886,
		},
		MasquePorts:  []int{443, 500, 1701, 4500, 4443, 8443, 8095},
		IPv6ScanSeed: "[2606:4700:d0::a29f:c001]:2408",
	}
}

func defaultRuntimeWarpTunables() runtimeWarpTunables {
	return runtimeWarpTunables{
		ConnectMaxAttempts:         5,
		ConnectEarlyStop:           4,
		VerifyRetryDelaySeconds:    2,
		WarpMinBps:                 256 * 1024,
		WarpSpeedRetries:           2,
		WarpConfirmBytes:           24 << 20,
		WarpConfirmTimeoutSeconds:  15,
		MasqueColdProbeTimeoutSec:  9,
		MasqueColdProbeBudgetSec:   12,
		TunAdapterReadyWaitSeconds: 20,
		TunAdapterPollMS:           250,
	}
}

func defaultRuntimeVPNGateTunables() runtimeVPNGateTunables {
	return runtimeVPNGateTunables{
		CacheTTLSeconds:          3 * 60 * 60,
		MaxNodes:                 300,
		ParseCap:                 600,
		ConnectNodes:             24,
		SubFronts:                3,
		FetchTimeoutSeconds:      6,
		ProxyFetchTimeoutSeconds: 25,
		EnrichTimeoutSeconds:     3,
		ProbeJobs:                8,
		ProbeTimeoutSeconds:      3,
		FailTTLSeconds:           10 * 60,
		LastTTLSeconds:           6 * 60 * 60,
		SpeedTTLSeconds:          6 * 60 * 60,
		RaceGraceMS:              1500,
		CloudTimeoutSeconds:      5,
		CloudMaxAgeSeconds:       6 * 60 * 60,
	}
}

func defaultRuntimeOpenVPNConnectTunables() runtimeOpenVPNConnectTunables {
	return runtimeOpenVPNConnectTunables{
		MaxAttempts:               4,
		HandshakeTimeoutSeconds:   30,
		WarmupGraceSeconds:        2,
		ProvenWarmupWindowSeconds: 14,
		SpeedProbeBytes:           24 << 20,
		SpeedProbeTimeoutSeconds:  20,
		MinBps:                    150 * 1024,
		SpeedRetries:              2,
	}
}

func defaultRuntimePsiphonConnectTunables() runtimePsiphonConnectTunables {
	return runtimePsiphonConnectTunables{
		TunnelWaitSeconds:        30,
		SocksWaitSeconds:         12,
		UnderlayProbeTimeout:     15,
		SpeedProbeBytes:          24 << 20,
		SpeedProbeTimeoutSeconds: 10,
		MinBps:                   150 * 1024,
		SpeedRetries:             1,
	}
}

func defaultRuntimeHealthGuardTunables() runtimeHealthGuardTunables {
	return runtimeHealthGuardTunables{
		IntervalSeconds:     10,
		FailLimit:           3,
		ProbeTimeoutSeconds: 5,
		ProbeBudgetSeconds:  17,
	}
}

func defaultRuntimeRankingTunables() runtimeRankingTunables {
	return runtimeRankingTunables{
		EndpointRankProbeCount: 4,
		MasqueRankProbeCount:   8,
		SpeedTierRatio:         1.5,
		RankSegmentMS:          500,
	}
}

func defaultRuntimeSubscriptionTunables() runtimeSubscriptionTunables {
	return runtimeSubscriptionTunables{
		FetchTimeoutSeconds: 20,
		TotalTimeoutSeconds: 50,
		MaxAttempts:         3,
		RetryDelayMS:        700,
		DelayTestTimeoutMS:  5000,
	}
}

func defaultRuntimeOpenVPNProbeTunables() runtimeOpenVPNProbeTunables {
	return runtimeOpenVPNProbeTunables{
		HandshakeAttemptSeconds: 20,
		ReachTimeoutSeconds:     6,
		MinSampleBytes:          8 << 10,
		DownloadWindowSeconds:   6,
		SampleWarmupMS:          200,
		SampleSegmentMS:         150,
		BytesPerNode:            512 << 10,
		TotalBytes:              16 << 20,
		TotalBytesCeiling:       96 << 20,
		PerNodeTimeoutSeconds:   36,
		Concurrency:             10,
		UDPAutoRankConcurrency:  4,
		ProbeMixedPort:          47890,
		ProbeAPIPort:            49090,
	}
}

func defaultRuntimeResourcesSnapshot() runtimeResourcesSnapshot {
	return runtimeResourcesSnapshot{
		sources:  cloneRuntimeSourceResources(defaultRuntimeSourceResources()),
		network:  cloneRuntimeNetworkResources(defaultRuntimeNetworkResources()),
		tunables: runtimeTunablesResources{Warp: defaultRuntimeWarpTunables(), VPNGate: defaultRuntimeVPNGateTunables(), OpenVPN: defaultRuntimeOpenVPNConnectTunables(), Psiphon: defaultRuntimePsiphonConnectTunables(), Health: defaultRuntimeHealthGuardTunables(), Ranking: defaultRuntimeRankingTunables(), Subscription: defaultRuntimeSubscriptionTunables(), OpenVPNProbe: defaultRuntimeOpenVPNProbeTunables()},
	}
}

func cloneRuntimeSourceResources(in runtimeSourceResources) runtimeSourceResources {
	out := in
	out.VPNGatePoolURLs = append([]string(nil), in.VPNGatePoolURLs...)
	out.DataPlaneURLs = append([]string(nil), in.DataPlaneURLs...)
	out.ThroughputFallbackURLs = append([]string(nil), in.ThroughputFallbackURLs...)
	out.GeoDataSourceOrder = append([]string(nil), in.GeoDataSourceOrder...)
	out.DNSResolvers.DomesticResolverIPs = append([]string(nil), in.DNSResolvers.DomesticResolverIPs...)
	out.DNSResolvers.DomesticDoHURLs = append([]string(nil), in.DNSResolvers.DomesticDoHURLs...)
	out.DNSResolvers.DomesticBootstrapIPs = append([]string(nil), in.DNSResolvers.DomesticBootstrapIPs...)
	out.DNSResolvers.ForeignDoHIPv4URLs = append([]string(nil), in.DNSResolvers.ForeignDoHIPv4URLs...)
	out.DNSResolvers.ForeignDoHIPv6URLs = append([]string(nil), in.DNSResolvers.ForeignDoHIPv6URLs...)
	out.DNSResolvers.DomesticDNSDomains = append([]string(nil), in.DNSResolvers.DomesticDNSDomains...)
	return out
}

func cloneRuntimeNetworkResources(in runtimeNetworkResources) runtimeNetworkResources {
	out := in
	out.WarpPrimaryPorts = append([]int(nil), in.WarpPrimaryPorts...)
	out.WarpExtendedPorts = append([]int(nil), in.WarpExtendedPorts...)
	out.MasquePorts = append([]int(nil), in.MasquePorts...)
	return out
}

// 以下访问器返回切片副本，避免调用方意外修改启动时形成的共享快照。
func (s runtimeResourcesSnapshot) VPNGateAPIURL() string {
	return s.sources.VPNGateAPIURL
}

func (s runtimeResourcesSnapshot) VPNGatePoolURLs() []string {
	return append([]string(nil), s.sources.VPNGatePoolURLs...)
}

func (s runtimeResourcesSnapshot) IPAPIBatchURL() string {
	return s.sources.IPAPIBatchURL
}

func (s runtimeResourcesSnapshot) IPWhoBaseURL() string {
	return s.sources.IPWhoBaseURL
}

func (s runtimeResourcesSnapshot) DataPlaneURLs() []string {
	return append([]string(nil), s.sources.DataPlaneURLs...)
}

func (s runtimeResourcesSnapshot) ThroughputPrimaryURL() string {
	return s.sources.ThroughputPrimaryURL
}

func (s runtimeResourcesSnapshot) ThroughputFallbackURLs() []string {
	return append([]string(nil), s.sources.ThroughputFallbackURLs...)
}

func (s runtimeResourcesSnapshot) WarpPrimaryPorts() []int {
	return append([]int(nil), s.network.WarpPrimaryPorts...)
}

func (s runtimeResourcesSnapshot) WarpExtendedPorts() []int {
	return append([]int(nil), s.network.WarpExtendedPorts...)
}

func (s runtimeResourcesSnapshot) MasquePorts() []int {
	return append([]int(nil), s.network.MasquePorts...)
}

func (s runtimeResourcesSnapshot) IPv6ScanSeed() string {
	return s.network.IPv6ScanSeed
}

func (s runtimeResourcesSnapshot) WarpTunables() runtimeWarpTunables {
	return s.tunables.Warp
}

func (s runtimeResourcesSnapshot) VPNGateTunables() runtimeVPNGateTunables {
	return s.tunables.VPNGate
}

func (s runtimeResourcesSnapshot) OpenVPNConnectTunables() runtimeOpenVPNConnectTunables {
	return s.tunables.OpenVPN
}

func (s runtimeResourcesSnapshot) PsiphonConnectTunables() runtimePsiphonConnectTunables {
	return s.tunables.Psiphon
}

func (s runtimeResourcesSnapshot) HealthGuardTunables() runtimeHealthGuardTunables {
	return s.tunables.Health
}

func (s runtimeResourcesSnapshot) RankingTunables() runtimeRankingTunables {
	return s.tunables.Ranking
}

func (s runtimeResourcesSnapshot) SubscriptionTunables() runtimeSubscriptionTunables {
	return s.tunables.Subscription
}

func (s runtimeResourcesSnapshot) OpenVPNProbeTunables() runtimeOpenVPNProbeTunables {
	return s.tunables.OpenVPNProbe
}

func runtimeResourcesPath() (string, error) {
	d, err := appDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, runtimeResourcesFileName), nil
}

// loadRuntimeResources 是阶段 3 的启动入口预留。本阶段不调用它，避免在业务尚未迁移时
// 悄悄给便携目录新增运行文件；测试统一走 loadRuntimeResourcesAt 的临时路径。
func loadRuntimeResources() (runtimeResourcesSnapshot, runtimeResourceLoadReport) {
	path, err := runtimeResourcesPath()
	if err != nil {
		return defaultRuntimeResourcesSnapshot(), runtimeResourceLoadReport{Err: err}
	}
	return loadRuntimeResourcesAt(path)
}

var (
	runtimeResourcesInitOnce sync.Once
	runtimeResourcesActive   runtimeResourcesSnapshot
	runtimeResourcesReport   runtimeResourceLoadReport
)

// initializeRuntimeResources 在 GUI、CLI 和后台守护各自启动时执行一次。
// 即使资源文件加载或写盘失败，也继续使用内嵌默认快照，保证网络功能不因资源配置失败而退出。
func initializeRuntimeResources() {
	runtimeResourcesInitOnce.Do(func() {
		snap, report := loadRuntimeResources()
		runtimeResourcesActive = snap
		runtimeResourcesReport = report
		applyRuntimeSourceResources(snap)
	})
}

func currentRuntimeResources() runtimeResourcesSnapshot {
	initializeRuntimeResources()
	return runtimeResourcesActive
}

// runtimeResourcesWereRepaired 表示本轮启动通过字段修复或损坏重建改变了资源文件。
// 首次正常创建默认文件和稳定文件都不算修复，不应向用户显示篡改告警。
func runtimeResourcesWereRepaired() bool {
	initializeRuntimeResources()
	return runtimeResourcesReport.Rewritten
}

// runtimeResourcesNeedModificationWarning 对“修复写回”和“合法自定义参数”都给出提醒。
// 前者说明文件曾损坏或非法；后者说明用户主动改了运行参数，均可能影响性能和可用性。
func runtimeResourcesNeedModificationWarning() bool {
	initializeRuntimeResources()
	return runtimeResourcesReport.Rewritten || runtimeResourcesReport.Customized
}

// logRuntimeResourcesReport 只输出实际发生创建、修复、备份或错误的情况。
// 稳定文件不产生周期性日志，也不输出任何节点 Profile 或账号内容。
func logRuntimeResourcesReport() {
	initializeRuntimeResources()
	report := runtimeResourcesReport
	switch {
	case report.Err != nil:
		log.Printf("runtime resources: %v (path=%s)", report.Err, report.Path)
	case report.Created:
		log.Printf("runtime resources: created default schema v%d at %s", runtimeResourcesSchemaVersion, report.Path)
	case report.Rewritten:
		log.Printf("runtime resources: repaired fields=%v backup=%s path=%s", report.RepairedFields, report.BackupPath, report.Path)
	}
}

// applyRuntimeSourceResources 把已验证快照写入现有包级运行变量。
// 这些变量在启动初始化后不再由生产代码修改；保留变量而不是改所有调用签名，可兼容现有
// 离线测试对吞吐源和数据面源进行的定向注入，同时让配置来源仍只有启动快照一处。
func applyRuntimeSourceResources(snap runtimeResourcesSnapshot) {
	s := snap.sources
	vpnGateAPIURL = s.VPNGateAPIURL
	if u, err := url.Parse(s.VPNGateAPIURL); err == nil && u.Hostname() != "" {
		vpnGateHost = u.Hostname()
		vpnGateAPIPort = 443
		if p := u.Port(); p != "" {
			if n, perr := strconv.Atoi(p); perr == nil {
				vpnGateAPIPort = n
			}
		}
		vpnGateAPIHostHeader = u.Host
		vpnGateAPIRequestURI = u.RequestURI()
		if vpnGateAPIRequestURI == "" {
			vpnGateAPIRequestURI = "/"
		}
	}
	vpnGatePoolURLs = append([]string(nil), s.VPNGatePoolURLs...)
	ipAPIEndpoint = s.IPAPIBatchURL
	ipWhoEndpoint = s.IPWhoBaseURL
	dataPlaneSources = append([]string(nil), s.DataPlaneURLs...)
	throughputPrimaryFmt = s.ThroughputPrimaryURL
	throughputFallbackURLs = append([]string(nil), s.ThroughputFallbackURLs...)
	probeHandshakeURL = s.OpenVPNProbeURL
	subDelayTestURL = s.LatencyProbeURL
	coreLatencyProbeURL = s.CoreLatencyProbeURL
	dnsTunnelProbeURL = s.DNSProbeURL
	ipv6TraceProbeURL = s.IPv6TraceProbeURL
	ipv6FallbackProbeURL = s.IPv6FallbackProbeURL
	regBaseURL = s.WarpRegistrationURL
	if u, err := url.Parse(s.WarpRegistrationURL); err == nil && u.Hostname() != "" {
		apiReachURL = u.Scheme + "://" + u.Host + "/"
	}
	masqueRegURL = s.MasqueRegistrationURL
	masqueConnectURI = s.MasqueConnectURI
	if err := core.SetGeoDataSourceOrder(s.GeoDataSourceOrder); err != nil {
		_ = core.SetGeoDataSourceOrder(defaultRuntimeSourceResources().GeoDataSourceOrder)
	}
	dns := s.DNSResolvers
	domesticResolverIPs = append([]string(nil), dns.DomesticResolverIPs...)
	domesticResolvers = make(map[string]bool, len(domesticResolverIPs))
	for _, ip := range domesticResolverIPs {
		domesticResolvers[ip] = true
	}
	defaultDomesticDNS = append([]string(nil), dns.DomesticDoHURLs...)
	plainDomesticBootstrap = append([]string(nil), dns.DomesticBootstrapIPs...)
	foreignDoHIPv4URLs = append([]string(nil), dns.ForeignDoHIPv4URLs...)
	foreignDoHIPv6URLs = append([]string(nil), dns.ForeignDoHIPv6URLs...)
	cnDNSDomains = append([]string(nil), dns.DomesticDNSDomains...)
	primaryWarpPorts = append([]int(nil), snap.network.WarpPrimaryPorts...)
	extendedWarpPorts = append([]int(nil), snap.network.WarpExtendedPorts...)
	warpPorts = primaryWarpPorts
	if len(primaryWarpPorts) > 0 {
		throughDefaultPort = primaryWarpPorts[0]
	}
	masqueEndpointPorts = append([]int(nil), snap.network.MasquePorts...)
	masqueRoundTargets = len(masquePoolsV4) * len(masqueEndpointPorts)
	ipv6ScanSeed = snap.network.IPv6ScanSeed
	w := snap.tunables.Warp
	connectMaxAttempts = w.ConnectMaxAttempts
	connectEarlyStop = w.ConnectEarlyStop
	verifyRetryDelay = time.Duration(w.VerifyRetryDelaySeconds) * time.Second
	warpMinBps = w.WarpMinBps
	warpSpeedRetries = w.WarpSpeedRetries
	warpConfirmBytes = w.WarpConfirmBytes
	warpConfirmTimeout = time.Duration(w.WarpConfirmTimeoutSeconds) * time.Second
	masqueColdProbeTimeout = time.Duration(w.MasqueColdProbeTimeoutSec) * time.Second
	masqueColdProbeBudget = time.Duration(w.MasqueColdProbeBudgetSec) * time.Second
	tunAdapterReadyWait = time.Duration(w.TunAdapterReadyWaitSeconds) * time.Second
	tunAdapterPoll = time.Duration(w.TunAdapterPollMS) * time.Millisecond
	g := snap.tunables.VPNGate
	vpnGateCacheTTL = time.Duration(g.CacheTTLSeconds) * time.Second
	vpnGateMaxNodes = g.MaxNodes
	vpnGateParseCap = g.ParseCap
	vpnGateConnectNodes = g.ConnectNodes
	vpnGateSubFronts = g.SubFronts
	vpnGateFetchTimeout = time.Duration(g.FetchTimeoutSeconds) * time.Second
	vpnGateProxyFetchTimeout = time.Duration(g.ProxyFetchTimeoutSeconds) * time.Second
	vpnGateEnrichTimeout = time.Duration(g.EnrichTimeoutSeconds) * time.Second
	vpnGateProbeJobs = g.ProbeJobs
	vpnGateProbeTimeout = time.Duration(g.ProbeTimeoutSeconds) * time.Second
	vpnGateFailTTL = time.Duration(g.FailTTLSeconds) * time.Second
	vpnGateLastTTL = time.Duration(g.LastTTLSeconds) * time.Second
	vpnGateSpeedTTL = time.Duration(g.SpeedTTLSeconds) * time.Second
	vpnGateRaceGrace = time.Duration(g.RaceGraceMS) * time.Millisecond
	vpnGateCloudTimeout = time.Duration(g.CloudTimeoutSeconds) * time.Second
	vpnGateCloudMaxAge = time.Duration(g.CloudMaxAgeSeconds) * time.Second
	o := snap.tunables.OpenVPN
	openvpnMaxAttempts = o.MaxAttempts
	openvpnHandshakeTimeout = o.HandshakeTimeoutSeconds
	// 完整窗口和控制器单次预热上限由握手超时派生，避免三个字段互相矛盾。
	openvpnWarmupWindow = time.Duration(o.HandshakeTimeoutSeconds+o.WarmupGraceSeconds) * time.Second
	openvpnProvenWarmupWindow = time.Duration(o.ProvenWarmupWindowSeconds) * time.Second
	openvpnWarmupProbeTimeout = time.Duration(o.HandshakeTimeoutSeconds) * time.Second
	openvpnSpeedProbeBytes = o.SpeedProbeBytes
	openvpnSpeedProbeTimeout = time.Duration(o.SpeedProbeTimeoutSeconds) * time.Second
	openvpnMinBps = o.MinBps
	openvpnSpeedRetries = o.SpeedRetries
	ph := snap.tunables.Psiphon
	psiphonTunnelWait = time.Duration(ph.TunnelWaitSeconds) * time.Second
	psiphonSocksWait = time.Duration(ph.SocksWaitSeconds) * time.Second
	underlayProbeTimeout = time.Duration(ph.UnderlayProbeTimeout) * time.Second
	psiphonSpeedProbeBytes = ph.SpeedProbeBytes
	psiphonSpeedProbeTimeout = time.Duration(ph.SpeedProbeTimeoutSeconds) * time.Second
	psiphonMinBps = ph.MinBps
	psiphonSpeedRetries = ph.SpeedRetries
	hg := snap.tunables.Health
	healthInterval = time.Duration(hg.IntervalSeconds) * time.Second
	healthFailLimit = hg.FailLimit
	probeTimeout = time.Duration(hg.ProbeTimeoutSeconds) * time.Second
	probeBudget = time.Duration(hg.ProbeBudgetSeconds) * time.Second
	rk := snap.tunables.Ranking
	endpointRankProbeCount = rk.EndpointRankProbeCount
	masqueRankProbeCount = rk.MasqueRankProbeCount
	speedTierRatio = rk.SpeedTierRatio
	rankSeg = time.Duration(rk.RankSegmentMS) * time.Millisecond
	sb := snap.tunables.Subscription
	defaultFetchTimeout = time.Duration(sb.FetchTimeoutSeconds) * time.Second
	subscriptionTotalTimeout = time.Duration(sb.TotalTimeoutSeconds) * time.Second
	subscriptionMaxAttempts = sb.MaxAttempts
	subscriptionRetryDelay = time.Duration(sb.RetryDelayMS) * time.Millisecond
	subDelayTimeoutMS = sb.DelayTestTimeoutMS
	p := snap.tunables.OpenVPNProbe
	probeHandshakeAttempt = time.Duration(p.HandshakeAttemptSeconds) * time.Second
	probeReachTimeout = time.Duration(p.ReachTimeoutSeconds) * time.Second
	probeMinSampleBytes = p.MinSampleBytes
	probeDownloadWindow = time.Duration(p.DownloadWindowSeconds) * time.Second
	probeSampleWarmup = time.Duration(p.SampleWarmupMS) * time.Millisecond
	probeSampleSeg = time.Duration(p.SampleSegmentMS) * time.Millisecond
	probeBytesPerNodeDefault = p.BytesPerNode
	probeTotalBytesDefault = p.TotalBytes
	probeTotalBytesCeiling = p.TotalBytesCeiling
	probePerNodeTimeoutDefault = time.Duration(p.PerNodeTimeoutSeconds) * time.Second
	probeConcurrencyDefault = p.Concurrency
	udpAutoRankConcurrency = p.UDPAutoRankConcurrency
	defaultProbeMixedPort = p.ProbeMixedPort
	defaultProbeAPIPort = p.ProbeAPIPort
}

func runtimeResourcesDefaultBytes() ([]byte, error) {
	file := struct {
		Readme        runtimeResourceReadme    `json:"_readme"`
		SchemaVersion int                      `json:"schema_version"`
		Sources       runtimeSourceResources   `json:"sources"`
		Network       runtimeNetworkResources  `json:"network"`
		Tunables      runtimeTunablesResources `json:"tunables"`
	}{
		Readme:        defaultRuntimeResourceReadme(),
		SchemaVersion: runtimeResourcesSchemaVersion,
		Sources:       defaultRuntimeSourceResources(),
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
	raw, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

// loadRuntimeResourcesAt 读取并修复指定资源文件。
// 它从不进行网络访问：合法 URL 是否可达是运行期事项，不属于格式校验。
func loadRuntimeResourcesAt(path string) (runtimeResourcesSnapshot, runtimeResourceLoadReport) {
	report := runtimeResourceLoadReport{Path: path}
	snapshot := defaultRuntimeResourcesSnapshot()
	raw, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			report.Err = fmt.Errorf("读取 %s: %w", path, err)
			return snapshot, report
		}
		defaultRaw, merr := runtimeResourcesDefaultBytes()
		if merr != nil {
			report.Err = merr
			return snapshot, report
		}
		report.Created = true
		if werr := writeRuntimeResourcesAtomic(path, defaultRaw); werr != nil {
			report.Err = werr
		}
		return snapshot, report
	}

	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil || top == nil {
		return repairCorruptRuntimeResources(path, raw, report, snapshot)
	}
	var version int
	versionRaw, hasVersion := top["schema_version"]
	if !hasVersion || json.Unmarshal(versionRaw, &version) != nil {
		return repairCorruptRuntimeResources(path, raw, report, snapshot)
	}
	if version > runtimeResourcesSchemaVersion {
		report.NewerSchema = true
		report.Err = fmt.Errorf("%w（文件 schema=%d，当前支持=%d）", errRuntimeResourcesNewerSchema, version, runtimeResourcesSchemaVersion)
		return snapshot, report
	}
	if version != runtimeResourcesSchemaVersion {
		return repairCorruptRuntimeResources(path, raw, report, snapshot)
	}

	changed := false
	fields, repairs, sectionChanged := normalizeRuntimeSourcesSection(top)
	if sectionChanged {
		changed = true
	}
	report.RepairedFields = append(report.RepairedFields, repairs...)
	snapshot.sources = fields
	network, networkRepairs, networkChanged := normalizeRuntimeNetworkSection(top)
	if networkChanged {
		changed = true
	}
	report.RepairedFields = append(report.RepairedFields, networkRepairs...)
	snapshot.network = network
	tunables, tunableRepairs, tunableChanged := normalizeRuntimeTunablesSection(top)
	if tunableChanged {
		changed = true
	}
	report.RepairedFields = append(report.RepairedFields, tunableRepairs...)
	snapshot.tunables = tunables
	readmeRaw := mustMarshalRuntimeValue(defaultRuntimeResourceReadme())
	var gotReadme runtimeResourceReadme
	_ = json.Unmarshal(top["_readme"], &gotReadme)
	docChanged := !reflect.DeepEqual(gotReadme, defaultRuntimeResourceReadme())
	top["_readme"] = readmeRaw

	if changed || docChanged {
		out, merr := json.MarshalIndent(top, "", "  ")
		if merr != nil {
			report.Err = merr
			return snapshot, report
		}
		out = append(out, '\n')
		if werr := writeRuntimeResourcesAtomic(path, out); werr != nil {
			report.Err = werr
			return snapshot, report
		}
		if changed {
			report.Rewritten = true
		}
	}
	report.Customized = !reflect.DeepEqual(snapshot, defaultRuntimeResourcesSnapshot())
	return snapshot, report
}

func repairCorruptRuntimeResources(path string, raw []byte, report runtimeResourceLoadReport, snapshot runtimeResourcesSnapshot) (runtimeResourcesSnapshot, runtimeResourceLoadReport) {
	backup, err := backupCorruptRuntimeResources(path, raw)
	if err != nil {
		report.Err = fmt.Errorf("备份损坏的资源文件失败: %w", err)
		return snapshot, report
	}
	report.BackupPath = backup
	defaultRaw, err := runtimeResourcesDefaultBytes()
	if err != nil {
		report.Err = err
		return snapshot, report
	}
	if err := writeRuntimeResourcesAtomic(path, defaultRaw); err != nil {
		report.Err = err
		return snapshot, report
	}
	report.Rewritten = true
	report.RepairedFields = append(report.RepairedFields, "$")
	return snapshot, report
}

func backupCorruptRuntimeResources(path string, raw []byte) (string, error) {
	dir := filepath.Dir(path)
	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	stamp := time.Now().UTC().Format("20060102T150405.000000000Z")
	for i := 0; i < 100; i++ {
		name := base + ".corrupt-" + stamp
		if i > 0 {
			name += fmt.Sprintf("-%d", i)
		}
		dst := filepath.Join(dir, name+".bak")
		f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if os.IsExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		if _, err := f.Write(raw); err != nil {
			_ = f.Close()
			_ = os.Remove(dst)
			return "", err
		}
		if err := f.Sync(); err != nil {
			_ = f.Close()
			_ = os.Remove(dst)
			return "", err
		}
		if err := f.Close(); err != nil {
			_ = os.Remove(dst)
			return "", err
		}
		return dst, nil
	}
	return "", errors.New("无法分配损坏备份文件名")
}

// writeRuntimeResourcesAtomic 用同目录唯一临时文件写盘并替换目标。
// GUI 与守护可能并发启动；唯一临时名避免它们争用固定的 .tmp 文件。
func writeRuntimeResourcesAtomic(path string, raw []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建资源目录 %s: %w", dir, err)
	}
	f, err := os.CreateTemp(dir, ".runtime-resources-*.tmp")
	if err != nil {
		return fmt.Errorf("创建资源临时文件: %w", err)
	}
	tmp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return fmt.Errorf("设置资源临时文件权限: %w", err)
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		return fmt.Errorf("写入资源临时文件: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("同步资源临时文件: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("关闭资源临时文件: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("替换资源文件 %s: %w", path, err)
	}
	cleanup = false
	return nil
}

type runtimeURLPolicy struct {
	Max                    int
	AllowLegacyIPAPIHTTP   bool
	AllowGstaticProbeHTTP  bool
	RequireIPv6LiteralHost bool
	RequireBytePlaceholder bool
}

// normalizeRuntimeSourcesSection 逐字段修复 sources；未知字段保留在原始 map 中。
func normalizeRuntimeSourcesSection(top map[string]json.RawMessage) (runtimeSourceResources, []string, bool) {
	def := defaultRuntimeSourceResources()
	var fields map[string]json.RawMessage
	sectionChanged := false
	if raw, ok := top["sources"]; ok {
		if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
			sectionChanged = true
			fields = map[string]json.RawMessage{}
		}
	} else {
		sectionChanged = true
		fields = map[string]json.RawMessage{}
	}
	var repairs []string
	api, apiChanged, reasons := normalizeRuntimeURLStringField(fields, "vpngate_api_url", def.VPNGateAPIURL, runtimeURLPolicy{})
	if apiChanged {
		repairs = append(repairs, reasons...)
	}
	pool, changed, reasons := normalizeRuntimeURLListField(fields, "vpngate_pool_urls", def.VPNGatePoolURLs, runtimeURLPolicy{Max: 8})
	if changed {
		repairs = append(repairs, reasons...)
	}
	poolChanged := changed
	ipAPI, ipAPIChanged, reasons := normalizeRuntimeURLStringField(fields, "ip_api_batch_url", def.IPAPIBatchURL, runtimeURLPolicy{AllowLegacyIPAPIHTTP: true})
	if ipAPIChanged {
		repairs = append(repairs, reasons...)
	}
	ipWho, ipWhoChanged, reasons := normalizeRuntimeURLStringField(fields, "ipwho_base_url", def.IPWhoBaseURL, runtimeURLPolicy{})
	if ipWhoChanged {
		repairs = append(repairs, reasons...)
	}
	dataPlane, changed, reasons := normalizeRuntimeURLListField(fields, "data_plane_urls", def.DataPlaneURLs, runtimeURLPolicy{Max: 16})
	if changed {
		repairs = append(repairs, reasons...)
	}
	dataPlaneChanged := changed
	primary, primaryChanged, reasons := normalizeRuntimeURLStringField(fields, "throughput_primary_url", def.ThroughputPrimaryURL, runtimeURLPolicy{AllowLegacyIPAPIHTTP: false, RequireBytePlaceholder: true})
	if primaryChanged {
		repairs = append(repairs, reasons...)
	}
	fallback, fallbackChanged, reasons := normalizeRuntimeURLListField(fields, "throughput_fallback_urls", def.ThroughputFallbackURLs, runtimeURLPolicy{Max: 8})
	if fallbackChanged {
		repairs = append(repairs, reasons...)
	}
	openvpnProbe, openvpnProbeChanged, reasons := normalizeRuntimeURLStringField(fields, "openvpn_probe_url", def.OpenVPNProbeURL, runtimeURLPolicy{AllowGstaticProbeHTTP: true})
	if openvpnProbeChanged {
		repairs = append(repairs, reasons...)
	}
	latencyProbe, latencyProbeChanged, reasons := normalizeRuntimeURLStringField(fields, "latency_probe_url", def.LatencyProbeURL, runtimeURLPolicy{})
	if latencyProbeChanged {
		repairs = append(repairs, reasons...)
	}
	coreLatency, coreLatencyChanged, reasons := normalizeRuntimeURLStringField(fields, "core_latency_probe_url", def.CoreLatencyProbeURL, runtimeURLPolicy{AllowGstaticProbeHTTP: true})
	if coreLatencyChanged {
		repairs = append(repairs, reasons...)
	}
	dnsProbe, dnsProbeChanged, reasons := normalizeRuntimeURLStringField(fields, "dns_probe_url", def.DNSProbeURL, runtimeURLPolicy{})
	if dnsProbeChanged {
		repairs = append(repairs, reasons...)
	}
	ipv6Trace, ipv6TraceChanged, reasons := normalizeRuntimeURLStringField(fields, "ipv6_trace_probe_url", def.IPv6TraceProbeURL, runtimeURLPolicy{RequireIPv6LiteralHost: true})
	if ipv6TraceChanged {
		repairs = append(repairs, reasons...)
	}
	ipv6Fallback, ipv6FallbackChanged, reasons := normalizeRuntimeURLStringField(fields, "ipv6_fallback_probe_url", def.IPv6FallbackProbeURL, runtimeURLPolicy{})
	if ipv6FallbackChanged {
		repairs = append(repairs, reasons...)
	}
	warpReg, warpRegChanged, reasons := normalizeRuntimeTrustedRegistrationURLField(fields, "warp_registration_url", def.WarpRegistrationURL)
	if warpRegChanged {
		repairs = append(repairs, reasons...)
	}
	masqueReg, masqueRegChanged, reasons := normalizeRuntimeTrustedRegistrationURLField(fields, "masque_registration_url", def.MasqueRegistrationURL)
	if masqueRegChanged {
		repairs = append(repairs, reasons...)
	}
	masqueConnect, masqueConnectChanged, reasons := normalizeRuntimeMasqueConnectURI(fields, "masque_connect_uri", def.MasqueConnectURI)
	if masqueConnectChanged {
		repairs = append(repairs, reasons...)
	}
	geoOrder, geoOrderChanged, reasons := normalizeRuntimeGeoDataSourceOrder(fields, "geo_data_source_order", def.GeoDataSourceOrder)
	if geoOrderChanged {
		repairs = append(repairs, reasons...)
	}
	dnsResolvers, dnsChanged, reasons := normalizeRuntimeDNSResolverSection(fields, "dns_resolvers", def.DNSResolvers)
	if dnsChanged {
		repairs = append(repairs, reasons...)
	}
	fields["vpngate_api_url"] = mustMarshalRuntimeValue(api)
	fields["vpngate_pool_urls"] = mustMarshalRuntimeValue(pool)
	fields["ip_api_batch_url"] = mustMarshalRuntimeValue(ipAPI)
	fields["ipwho_base_url"] = mustMarshalRuntimeValue(ipWho)
	fields["data_plane_urls"] = mustMarshalRuntimeValue(dataPlane)
	fields["throughput_primary_url"] = mustMarshalRuntimeValue(primary)
	fields["throughput_fallback_urls"] = mustMarshalRuntimeValue(fallback)
	fields["openvpn_probe_url"] = mustMarshalRuntimeValue(openvpnProbe)
	fields["latency_probe_url"] = mustMarshalRuntimeValue(latencyProbe)
	fields["core_latency_probe_url"] = mustMarshalRuntimeValue(coreLatency)
	fields["dns_probe_url"] = mustMarshalRuntimeValue(dnsProbe)
	fields["ipv6_trace_probe_url"] = mustMarshalRuntimeValue(ipv6Trace)
	fields["ipv6_fallback_probe_url"] = mustMarshalRuntimeValue(ipv6Fallback)
	fields["warp_registration_url"] = mustMarshalRuntimeValue(warpReg)
	fields["masque_registration_url"] = mustMarshalRuntimeValue(masqueReg)
	fields["masque_connect_uri"] = mustMarshalRuntimeValue(masqueConnect)
	fields["geo_data_source_order"] = mustMarshalRuntimeValue(geoOrder)
	// normalizeRuntimeDNSResolverSection 已把校验后的嵌套对象写回 fields。
	if sectionChanged || apiChanged || poolChanged || ipAPIChanged || ipWhoChanged || dataPlaneChanged || primaryChanged || fallbackChanged ||
		openvpnProbeChanged || latencyProbeChanged || coreLatencyChanged || dnsProbeChanged || ipv6TraceChanged || ipv6FallbackChanged ||
		warpRegChanged || masqueRegChanged || masqueConnectChanged || geoOrderChanged || dnsChanged {
		sectionChanged = true
	}
	// 把处理后的 sources map 写回顶层；调用方统一序列化。
	top["sources"] = mustMarshalRuntimeValue(fields)
	return runtimeSourceResources{
		VPNGateAPIURL:          api,
		VPNGatePoolURLs:        pool,
		IPAPIBatchURL:          ipAPI,
		IPWhoBaseURL:           ipWho,
		DataPlaneURLs:          dataPlane,
		ThroughputPrimaryURL:   primary,
		ThroughputFallbackURLs: fallback,
		OpenVPNProbeURL:        openvpnProbe,
		LatencyProbeURL:        latencyProbe,
		CoreLatencyProbeURL:    coreLatency,
		DNSProbeURL:            dnsProbe,
		IPv6TraceProbeURL:      ipv6Trace,
		IPv6FallbackProbeURL:   ipv6Fallback,
		WarpRegistrationURL:    warpReg,
		MasqueRegistrationURL:  masqueReg,
		MasqueConnectURI:       masqueConnect,
		GeoDataSourceOrder:     geoOrder,
		DNSResolvers:           dnsResolvers,
	}, repairs, sectionChanged
}

type runtimePortPolicy struct {
	Max        int
	AllowEmpty bool
}

// normalizeRuntimeNetworkSection 逐字段校验端口表，并保留 network 中未知的扩展字段。
func normalizeRuntimeNetworkSection(top map[string]json.RawMessage) (runtimeNetworkResources, []string, bool) {
	def := defaultRuntimeNetworkResources()
	var fields map[string]json.RawMessage
	sectionChanged := false
	if raw, ok := top["network"]; ok {
		if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
			sectionChanged = true
			fields = map[string]json.RawMessage{}
		}
	} else {
		sectionChanged = true
		fields = map[string]json.RawMessage{}
	}
	var repairs []string
	primary, primaryChanged, reasons := normalizeRuntimePortListField(fields, "warp_primary_ports", def.WarpPrimaryPorts, runtimePortPolicy{Max: 16})
	if primaryChanged {
		repairs = append(repairs, reasons...)
	}
	extended, extendedChanged, reasons := normalizeRuntimePortListField(fields, "warp_extended_ports", def.WarpExtendedPorts, runtimePortPolicy{Max: 256, AllowEmpty: true})
	if extendedChanged {
		repairs = append(repairs, reasons...)
	}
	masque, masqueChanged, reasons := normalizeRuntimePortListField(fields, "masque_ports", def.MasquePorts, runtimePortPolicy{Max: 64})
	if masqueChanged {
		repairs = append(repairs, reasons...)
	}
	ipv6Seed, ipv6SeedChanged, reasons := normalizeRuntimeIPv6EndpointField(fields, "ipv6_scan_seed", def.IPv6ScanSeed)
	if ipv6SeedChanged {
		repairs = append(repairs, reasons...)
	}
	fields["warp_primary_ports"] = mustMarshalRuntimeValue(primary)
	fields["warp_extended_ports"] = mustMarshalRuntimeValue(extended)
	fields["masque_ports"] = mustMarshalRuntimeValue(masque)
	fields["ipv6_scan_seed"] = mustMarshalRuntimeValue(ipv6Seed)
	top["network"] = mustMarshalRuntimeValue(fields)
	if sectionChanged || primaryChanged || extendedChanged || masqueChanged || ipv6SeedChanged {
		sectionChanged = true
	}
	return runtimeNetworkResources{
		WarpPrimaryPorts:  primary,
		WarpExtendedPorts: extended,
		MasquePorts:       masque,
		IPv6ScanSeed:      ipv6Seed,
	}, repairs, sectionChanged
}

func normalizeRuntimeIPv6EndpointField(fields map[string]json.RawMessage, key, defaultValue string) (string, bool, []string) {
	raw, ok := fields[key]
	if !ok {
		return defaultValue, true, []string{key + ": 字段缺失"}
	}
	var got string
	if err := json.Unmarshal(raw, &got); err != nil {
		return defaultValue, true, []string{key + ": 类型不是字符串"}
	}
	got = strings.TrimSpace(got)
	host, portText, err := net.SplitHostPort(got)
	if err != nil {
		return defaultValue, true, []string{key + ": 必须是带端口的 IPv6 字面量"}
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || !addr.Is6() || addr.Zone() != "" {
		return defaultValue, true, []string{key + ": 主机不是无 zone 的 IPv6 字面量"}
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return defaultValue, true, []string{key + ": 端口必须是 1..65535"}
	}
	clean := net.JoinHostPort(addr.String(), strconv.Itoa(port))
	return clean, clean != got, []string{key + ": 已规范化为标准 IPv6 endpoint"}
}

func normalizeRuntimePortListField(fields map[string]json.RawMessage, key string, defaults []int, policy runtimePortPolicy) ([]int, bool, []string) {
	raw, ok := fields[key]
	if !ok {
		return append([]int(nil), defaults...), true, []string{key + ": 字段缺失"}
	}
	var got []int
	if err := json.Unmarshal(raw, &got); err != nil || got == nil {
		return append([]int(nil), defaults...), true, []string{key + ": 类型不是整数列表"}
	}
	clean, reasons := normalizeRuntimePortList(got, policy)
	if len(clean) == 0 && !policy.AllowEmpty {
		reasons = append(reasons, key+": 没有合法端口，回落默认值")
		return append([]int(nil), defaults...), true, []string{key + ": " + strings.Join(reasons, "；")}
	}
	changed := !reflect.DeepEqual(got, clean)
	if !changed {
		return clean, false, nil
	}
	return clean, true, []string{key + ": " + strings.Join(reasons, "；")}
}

func normalizeRuntimePortList(in []int, policy runtimePortPolicy) ([]int, []string) {
	out := make([]int, 0, len(in))
	seen := map[int]bool{}
	var reasons []string
	for i, port := range in {
		if port < 1 || port > 65535 {
			reasons = append(reasons, fmt.Sprintf("第%d项端口越界", i+1))
			continue
		}
		if seen[port] {
			reasons = append(reasons, fmt.Sprintf("第%d项重复", i+1))
			continue
		}
		seen[port] = true
		out = append(out, port)
	}
	if policy.Max > 0 && len(out) > policy.Max {
		reasons = append(reasons, fmt.Sprintf("超过 %d 项上限", policy.Max))
		out = out[:policy.Max]
	}
	return out, reasons
}

// normalizeRuntimeTunablesSection 校验 tunables.warp，并保留两层未知扩展字段。
func normalizeRuntimeTunablesSection(top map[string]json.RawMessage) (runtimeTunablesResources, []string, bool) {
	def := defaultRuntimeWarpTunables()
	var tunables map[string]json.RawMessage
	changed := false
	if raw, ok := top["tunables"]; ok {
		if err := json.Unmarshal(raw, &tunables); err != nil || tunables == nil {
			changed = true
			tunables = map[string]json.RawMessage{}
		}
	} else {
		changed = true
		tunables = map[string]json.RawMessage{}
	}
	var warp map[string]json.RawMessage
	if raw, ok := tunables["warp"]; ok {
		if err := json.Unmarshal(raw, &warp); err != nil || warp == nil {
			changed = true
			warp = map[string]json.RawMessage{}
		}
	} else {
		changed = true
		warp = map[string]json.RawMessage{}
	}

	var repairs []string
	intField := func(key string, def int, min, max int64) int {
		v, c, reason := normalizeRuntimeIntField(warp, key, int64(def), min, max)
		if c {
			changed = true
			repairs = append(repairs, reason)
		}
		if c {
			return def
		}
		return int(v)
	}
	maxAttempts := intField("connect_max_attempts", def.ConnectMaxAttempts, 1, 32)
	earlyStop := intField("connect_early_stop", def.ConnectEarlyStop, 1, 32)
	verifyRetry := intField("verify_retry_delay_seconds", def.VerifyRetryDelaySeconds, 0, 30)
	warpMinBps64, c, reason := normalizeRuntimeIntField(warp, "warp_min_bps", def.WarpMinBps, 1024, 1<<30)
	if c {
		changed = true
		repairs = append(repairs, reason)
		warpMinBps64 = def.WarpMinBps
	}
	speedRetries := intField("warp_speed_retries", def.WarpSpeedRetries, 0, 10)
	confirmBytes := intField("warp_confirm_bytes", def.WarpConfirmBytes, 64<<10, 256<<20)
	confirmTimeout := intField("warp_confirm_timeout_seconds", def.WarpConfirmTimeoutSeconds, 1, 120)
	masqueTimeout := intField("masque_cold_probe_timeout_seconds", def.MasqueColdProbeTimeoutSec, 1, 60)
	masqueBudget := intField("masque_cold_probe_budget_seconds", def.MasqueColdProbeBudgetSec, 1, 120)
	tunWait := intField("tun_adapter_ready_wait_seconds", def.TunAdapterReadyWaitSeconds, 5, 120)
	tunPoll := intField("tun_adapter_poll_ms", def.TunAdapterPollMS, 50, 5000)

	if masqueBudget < masqueTimeout {
		masqueTimeout = def.MasqueColdProbeTimeoutSec
		masqueBudget = def.MasqueColdProbeBudgetSec
		changed = true
		repairs = append(repairs, "masque_cold_probe_budget_seconds: 小于单源超时，成对回落默认值")
	}
	if tunPoll >= tunWait*1000 {
		tunWait = def.TunAdapterReadyWaitSeconds
		tunPoll = def.TunAdapterPollMS
		changed = true
		repairs = append(repairs, "tun_adapter_poll_ms: 不小于就绪等待，成对回落默认值")
	}

	out := runtimeWarpTunables{
		ConnectMaxAttempts:         maxAttempts,
		ConnectEarlyStop:           earlyStop,
		VerifyRetryDelaySeconds:    verifyRetry,
		WarpMinBps:                 warpMinBps64,
		WarpSpeedRetries:           speedRetries,
		WarpConfirmBytes:           confirmBytes,
		WarpConfirmTimeoutSeconds:  confirmTimeout,
		MasqueColdProbeTimeoutSec:  masqueTimeout,
		MasqueColdProbeBudgetSec:   masqueBudget,
		TunAdapterReadyWaitSeconds: tunWait,
		TunAdapterPollMS:           tunPoll,
	}
	warp["connect_max_attempts"] = mustMarshalRuntimeValue(out.ConnectMaxAttempts)
	warp["connect_early_stop"] = mustMarshalRuntimeValue(out.ConnectEarlyStop)
	warp["verify_retry_delay_seconds"] = mustMarshalRuntimeValue(out.VerifyRetryDelaySeconds)
	warp["warp_min_bps"] = mustMarshalRuntimeValue(out.WarpMinBps)
	warp["warp_speed_retries"] = mustMarshalRuntimeValue(out.WarpSpeedRetries)
	warp["warp_confirm_bytes"] = mustMarshalRuntimeValue(out.WarpConfirmBytes)
	warp["warp_confirm_timeout_seconds"] = mustMarshalRuntimeValue(out.WarpConfirmTimeoutSeconds)
	warp["masque_cold_probe_timeout_seconds"] = mustMarshalRuntimeValue(out.MasqueColdProbeTimeoutSec)
	warp["masque_cold_probe_budget_seconds"] = mustMarshalRuntimeValue(out.MasqueColdProbeBudgetSec)
	warp["tun_adapter_ready_wait_seconds"] = mustMarshalRuntimeValue(out.TunAdapterReadyWaitSeconds)
	warp["tun_adapter_poll_ms"] = mustMarshalRuntimeValue(out.TunAdapterPollMS)
	tunables["warp"] = mustMarshalRuntimeValue(warp)

	var vg map[string]json.RawMessage
	if raw, ok := tunables["vpngate"]; ok {
		if err := json.Unmarshal(raw, &vg); err != nil || vg == nil {
			changed = true
			vg = map[string]json.RawMessage{}
		}
	} else {
		changed = true
		vg = map[string]json.RawMessage{}
	}
	vgField := func(key string, def, min, max int) int {
		v, c, reason := normalizeRuntimeIntField(vg, key, int64(def), int64(min), int64(max))
		if c {
			changed = true
			repairs = append(repairs, reason)
			return def
		}
		return int(v)
	}
	vd := defaultRuntimeVPNGateTunables()
	vgOut := runtimeVPNGateTunables{
		CacheTTLSeconds:          vgField("cache_ttl_seconds", vd.CacheTTLSeconds, 60, 604800),
		MaxNodes:                 vgField("max_nodes", vd.MaxNodes, 24, 1000),
		ParseCap:                 vgField("parse_cap", vd.ParseCap, 300, 4000),
		ConnectNodes:             vgField("connect_nodes", vd.ConnectNodes, 1, 200),
		SubFronts:                vgField("subscription_fronts", vd.SubFronts, 1, 16),
		FetchTimeoutSeconds:      vgField("fetch_timeout_seconds", vd.FetchTimeoutSeconds, 1, 60),
		ProxyFetchTimeoutSeconds: vgField("proxy_fetch_timeout_seconds", vd.ProxyFetchTimeoutSeconds, 1, 120),
		EnrichTimeoutSeconds:     vgField("enrich_timeout_seconds", vd.EnrichTimeoutSeconds, 1, 60),
		ProbeJobs:                vgField("probe_jobs", vd.ProbeJobs, 1, 64),
		ProbeTimeoutSeconds:      vgField("probe_timeout_seconds", vd.ProbeTimeoutSeconds, 1, 60),
		FailTTLSeconds:           vgField("fail_ttl_seconds", vd.FailTTLSeconds, 0, 86400),
		LastTTLSeconds:           vgField("last_ttl_seconds", vd.LastTTLSeconds, 0, 604800),
		SpeedTTLSeconds:          vgField("speed_ttl_seconds", vd.SpeedTTLSeconds, 0, 604800),
		RaceGraceMS:              vgField("race_grace_ms", vd.RaceGraceMS, 0, 10000),
		CloudTimeoutSeconds:      vgField("cloud_timeout_seconds", vd.CloudTimeoutSeconds, 1, 120),
		CloudMaxAgeSeconds:       vgField("cloud_max_age_seconds", vd.CloudMaxAgeSeconds, 0, 604800),
	}
	if vgOut.ParseCap < vgOut.MaxNodes || vgOut.ConnectNodes > vgOut.MaxNodes {
		vgOut.MaxNodes = vd.MaxNodes
		vgOut.ParseCap = vd.ParseCap
		vgOut.ConnectNodes = vd.ConnectNodes
		changed = true
		repairs = append(repairs, "vpngate: parse_cap/max_nodes/connect_nodes 约束矛盾，成组回落默认值")
	}
	vg["cache_ttl_seconds"] = mustMarshalRuntimeValue(vgOut.CacheTTLSeconds)
	vg["max_nodes"] = mustMarshalRuntimeValue(vgOut.MaxNodes)
	vg["parse_cap"] = mustMarshalRuntimeValue(vgOut.ParseCap)
	vg["connect_nodes"] = mustMarshalRuntimeValue(vgOut.ConnectNodes)
	vg["subscription_fronts"] = mustMarshalRuntimeValue(vgOut.SubFronts)
	vg["fetch_timeout_seconds"] = mustMarshalRuntimeValue(vgOut.FetchTimeoutSeconds)
	vg["proxy_fetch_timeout_seconds"] = mustMarshalRuntimeValue(vgOut.ProxyFetchTimeoutSeconds)
	vg["enrich_timeout_seconds"] = mustMarshalRuntimeValue(vgOut.EnrichTimeoutSeconds)
	vg["probe_jobs"] = mustMarshalRuntimeValue(vgOut.ProbeJobs)
	vg["probe_timeout_seconds"] = mustMarshalRuntimeValue(vgOut.ProbeTimeoutSeconds)
	vg["fail_ttl_seconds"] = mustMarshalRuntimeValue(vgOut.FailTTLSeconds)
	vg["last_ttl_seconds"] = mustMarshalRuntimeValue(vgOut.LastTTLSeconds)
	vg["speed_ttl_seconds"] = mustMarshalRuntimeValue(vgOut.SpeedTTLSeconds)
	vg["race_grace_ms"] = mustMarshalRuntimeValue(vgOut.RaceGraceMS)
	vg["cloud_timeout_seconds"] = mustMarshalRuntimeValue(vgOut.CloudTimeoutSeconds)
	vg["cloud_max_age_seconds"] = mustMarshalRuntimeValue(vgOut.CloudMaxAgeSeconds)
	tunables["vpngate"] = mustMarshalRuntimeValue(vg)
	ovOut, ovRepairs, ovChanged := normalizeRuntimeOpenVPNConnectSection(tunables)
	if ovChanged {
		changed = true
	}
	repairs = append(repairs, ovRepairs...)
	phOut, phRepairs, phChanged := normalizeRuntimePsiphonConnectSection(tunables)
	if phChanged {
		changed = true
	}
	repairs = append(repairs, phRepairs...)
	hgOut, hgRepairs, hgChanged := normalizeRuntimeHealthGuardSection(tunables)
	if hgChanged {
		changed = true
	}
	repairs = append(repairs, hgRepairs...)
	rkOut, rkRepairs, rkChanged := normalizeRuntimeRankingSection(tunables)
	if rkChanged {
		changed = true
	}
	repairs = append(repairs, rkRepairs...)
	sbOut, sbRepairs, sbChanged := normalizeRuntimeSubscriptionSection(tunables)
	if sbChanged {
		changed = true
	}
	repairs = append(repairs, sbRepairs...)
	opOut, opRepairs, opChanged := normalizeRuntimeOpenVPNProbeSection(tunables)
	if opChanged {
		changed = true
	}
	repairs = append(repairs, opRepairs...)
	top["tunables"] = mustMarshalRuntimeValue(tunables)
	return runtimeTunablesResources{Warp: out, VPNGate: vgOut, OpenVPN: ovOut, Psiphon: phOut, Health: hgOut, Ranking: rkOut, Subscription: sbOut, OpenVPNProbe: opOut}, repairs, changed
}

func normalizeRuntimeOpenVPNConnectSection(tunables map[string]json.RawMessage) (runtimeOpenVPNConnectTunables, []string, bool) {
	def := defaultRuntimeOpenVPNConnectTunables()
	var fields map[string]json.RawMessage
	changed := false
	if raw, ok := tunables["openvpn"]; ok {
		if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
			changed = true
			fields = map[string]json.RawMessage{}
		}
	} else {
		changed = true
		fields = map[string]json.RawMessage{}
	}
	var repairs []string
	field := func(key string, defaultValue, minValue, maxValue int64) int64 {
		v, c, reason := normalizeRuntimeIntField(fields, key, defaultValue, minValue, maxValue)
		if c {
			changed = true
			repairs = append(repairs, reason)
			return defaultValue
		}
		return v
	}
	out := runtimeOpenVPNConnectTunables{
		MaxAttempts:               int(field("max_attempts", int64(def.MaxAttempts), 1, 32)),
		HandshakeTimeoutSeconds:   int(field("handshake_timeout_seconds", int64(def.HandshakeTimeoutSeconds), 5, 120)),
		WarmupGraceSeconds:        int(field("warmup_grace_seconds", int64(def.WarmupGraceSeconds), 0, 30)),
		ProvenWarmupWindowSeconds: int(field("proven_warmup_window_seconds", int64(def.ProvenWarmupWindowSeconds), 1, 180)),
		SpeedProbeBytes:           int(field("speed_probe_bytes", int64(def.SpeedProbeBytes), 64<<10, 256<<20)),
		SpeedProbeTimeoutSeconds:  int(field("speed_probe_timeout_seconds", int64(def.SpeedProbeTimeoutSeconds), 5, 120)),
		MinBps:                    field("min_bps", def.MinBps, 1024, 1<<30),
		SpeedRetries:              int(field("speed_retries", int64(def.SpeedRetries), 0, 10)),
	}
	// “已证明路径”的短窗口必须严格小于完整窗口；矛盾时只重置参与派生的三项。
	fullWarmupSeconds := out.HandshakeTimeoutSeconds + out.WarmupGraceSeconds
	if out.ProvenWarmupWindowSeconds >= fullWarmupSeconds {
		out.HandshakeTimeoutSeconds = def.HandshakeTimeoutSeconds
		out.WarmupGraceSeconds = def.WarmupGraceSeconds
		out.ProvenWarmupWindowSeconds = def.ProvenWarmupWindowSeconds
		changed = true
		repairs = append(repairs, "openvpn: proven_warmup_window_seconds 不小于完整握手窗口，派生组回落默认值")
	}
	fields["max_attempts"] = mustMarshalRuntimeValue(out.MaxAttempts)
	fields["handshake_timeout_seconds"] = mustMarshalRuntimeValue(out.HandshakeTimeoutSeconds)
	fields["warmup_grace_seconds"] = mustMarshalRuntimeValue(out.WarmupGraceSeconds)
	fields["proven_warmup_window_seconds"] = mustMarshalRuntimeValue(out.ProvenWarmupWindowSeconds)
	fields["speed_probe_bytes"] = mustMarshalRuntimeValue(out.SpeedProbeBytes)
	fields["speed_probe_timeout_seconds"] = mustMarshalRuntimeValue(out.SpeedProbeTimeoutSeconds)
	fields["min_bps"] = mustMarshalRuntimeValue(out.MinBps)
	fields["speed_retries"] = mustMarshalRuntimeValue(out.SpeedRetries)
	tunables["openvpn"] = mustMarshalRuntimeValue(fields)
	return out, repairs, changed
}

func normalizeRuntimePsiphonConnectSection(tunables map[string]json.RawMessage) (runtimePsiphonConnectTunables, []string, bool) {
	def := defaultRuntimePsiphonConnectTunables()
	var fields map[string]json.RawMessage
	changed := false
	if raw, ok := tunables["psiphon"]; ok {
		if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
			changed = true
			fields = map[string]json.RawMessage{}
		}
	} else {
		changed = true
		fields = map[string]json.RawMessage{}
	}
	var repairs []string
	field := func(key string, defaultValue, minValue, maxValue int64) int64 {
		v, c, reason := normalizeRuntimeIntField(fields, key, defaultValue, minValue, maxValue)
		if c {
			changed = true
			repairs = append(repairs, reason)
			return defaultValue
		}
		return v
	}
	out := runtimePsiphonConnectTunables{
		TunnelWaitSeconds:        int(field("tunnel_wait_seconds", int64(def.TunnelWaitSeconds), 5, 300)),
		SocksWaitSeconds:         int(field("socks_wait_seconds", int64(def.SocksWaitSeconds), 1, 60)),
		UnderlayProbeTimeout:     int(field("underlay_probe_timeout_seconds", int64(def.UnderlayProbeTimeout), 1, 120)),
		SpeedProbeBytes:          int(field("speed_probe_bytes", int64(def.SpeedProbeBytes), 64<<10, 256<<20)),
		SpeedProbeTimeoutSeconds: int(field("speed_probe_timeout_seconds", int64(def.SpeedProbeTimeoutSeconds), 5, 120)),
		MinBps:                   field("min_bps", def.MinBps, 1024, 1<<30),
		SpeedRetries:             int(field("speed_retries", int64(def.SpeedRetries), 0, 10)),
	}
	fields["tunnel_wait_seconds"] = mustMarshalRuntimeValue(out.TunnelWaitSeconds)
	fields["socks_wait_seconds"] = mustMarshalRuntimeValue(out.SocksWaitSeconds)
	fields["underlay_probe_timeout_seconds"] = mustMarshalRuntimeValue(out.UnderlayProbeTimeout)
	fields["speed_probe_bytes"] = mustMarshalRuntimeValue(out.SpeedProbeBytes)
	fields["speed_probe_timeout_seconds"] = mustMarshalRuntimeValue(out.SpeedProbeTimeoutSeconds)
	fields["min_bps"] = mustMarshalRuntimeValue(out.MinBps)
	fields["speed_retries"] = mustMarshalRuntimeValue(out.SpeedRetries)
	tunables["psiphon"] = mustMarshalRuntimeValue(fields)
	return out, repairs, changed
}

func normalizeRuntimeHealthGuardSection(tunables map[string]json.RawMessage) (runtimeHealthGuardTunables, []string, bool) {
	def := defaultRuntimeHealthGuardTunables()
	var fields map[string]json.RawMessage
	changed := false
	if raw, ok := tunables["health"]; ok {
		if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
			changed = true
			fields = map[string]json.RawMessage{}
		}
	} else {
		changed = true
		fields = map[string]json.RawMessage{}
	}
	var repairs []string
	field := func(key string, defaultValue, minValue, maxValue int64) int64 {
		v, c, reason := normalizeRuntimeIntField(fields, key, defaultValue, minValue, maxValue)
		if c {
			changed = true
			repairs = append(repairs, reason)
			return defaultValue
		}
		return v
	}
	out := runtimeHealthGuardTunables{
		IntervalSeconds:     int(field("interval_seconds", int64(def.IntervalSeconds), 1, 300)),
		FailLimit:           int(field("fail_limit", int64(def.FailLimit), 1, 20)),
		ProbeTimeoutSeconds: int(field("probe_timeout_seconds", int64(def.ProbeTimeoutSeconds), 1, 60)),
		ProbeBudgetSeconds:  int(field("probe_budget_seconds", int64(def.ProbeBudgetSeconds), 1, 300)),
	}
	// 整次探测预算必须至少覆盖一个数据源，否则每轮都会在同一个截止点失败。
	if out.ProbeBudgetSeconds < out.ProbeTimeoutSeconds {
		out.ProbeTimeoutSeconds = def.ProbeTimeoutSeconds
		out.ProbeBudgetSeconds = def.ProbeBudgetSeconds
		changed = true
		repairs = append(repairs, "health: probe_budget_seconds 小于 probe_timeout_seconds，探测窗口成对回落默认值")
	}
	fields["interval_seconds"] = mustMarshalRuntimeValue(out.IntervalSeconds)
	fields["fail_limit"] = mustMarshalRuntimeValue(out.FailLimit)
	fields["probe_timeout_seconds"] = mustMarshalRuntimeValue(out.ProbeTimeoutSeconds)
	fields["probe_budget_seconds"] = mustMarshalRuntimeValue(out.ProbeBudgetSeconds)
	tunables["health"] = mustMarshalRuntimeValue(fields)
	return out, repairs, changed
}

func normalizeRuntimeRankingSection(tunables map[string]json.RawMessage) (runtimeRankingTunables, []string, bool) {
	def := defaultRuntimeRankingTunables()
	var fields map[string]json.RawMessage
	changed := false
	if raw, ok := tunables["ranking"]; ok {
		if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
			changed = true
			fields = map[string]json.RawMessage{}
		}
	} else {
		changed = true
		fields = map[string]json.RawMessage{}
	}
	var repairs []string
	field := func(key string, defaultValue, minValue, maxValue int64) int64 {
		v, c, reason := normalizeRuntimeIntField(fields, key, defaultValue, minValue, maxValue)
		if c {
			changed = true
			repairs = append(repairs, reason)
			return defaultValue
		}
		return v
	}
	out := runtimeRankingTunables{
		EndpointRankProbeCount: int(field("endpoint_rank_probe_count", int64(def.EndpointRankProbeCount), 1, 32)),
		MasqueRankProbeCount:   int(field("masque_rank_probe_count", int64(def.MasqueRankProbeCount), 1, 32)),
		RankSegmentMS:          int(field("rank_segment_ms", int64(def.RankSegmentMS), 50, 2000)),
	}
	if raw, ok := fields["speed_tier_ratio"]; ok {
		var got float64
		if err := json.Unmarshal(raw, &got); err != nil || got <= 1 || got > 10 {
			changed = true
			repairs = append(repairs, "speed_tier_ratio: 必须是大于1且不超过10的数值")
			out.SpeedTierRatio = def.SpeedTierRatio
		} else {
			out.SpeedTierRatio = got
		}
	} else {
		changed = true
		repairs = append(repairs, "speed_tier_ratio: 字段缺失")
		out.SpeedTierRatio = def.SpeedTierRatio
	}
	// MASQUE H3 单 IP 对应更多端口，默认测更多候选；若配置把 MASQUE 数量
	// 压到普通端点以下，成对恢复默认，防止有意的宽采样被静默破坏。
	if out.MasqueRankProbeCount < out.EndpointRankProbeCount {
		out.EndpointRankProbeCount = def.EndpointRankProbeCount
		out.MasqueRankProbeCount = def.MasqueRankProbeCount
		changed = true
		repairs = append(repairs, "ranking: masque_rank_probe_count 小于 endpoint_rank_probe_count，候选数量成对回落默认值")
	}
	fields["endpoint_rank_probe_count"] = mustMarshalRuntimeValue(out.EndpointRankProbeCount)
	fields["masque_rank_probe_count"] = mustMarshalRuntimeValue(out.MasqueRankProbeCount)
	fields["speed_tier_ratio"] = mustMarshalRuntimeValue(out.SpeedTierRatio)
	fields["rank_segment_ms"] = mustMarshalRuntimeValue(out.RankSegmentMS)
	tunables["ranking"] = mustMarshalRuntimeValue(fields)
	return out, repairs, changed
}

func normalizeRuntimeSubscriptionSection(tunables map[string]json.RawMessage) (runtimeSubscriptionTunables, []string, bool) {
	def := defaultRuntimeSubscriptionTunables()
	var fields map[string]json.RawMessage
	changed := false
	if raw, ok := tunables["subscription"]; ok {
		if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
			changed = true
			fields = map[string]json.RawMessage{}
		}
	} else {
		changed = true
		fields = map[string]json.RawMessage{}
	}
	var repairs []string
	field := func(key string, defaultValue, minValue, maxValue int64) int64 {
		v, c, reason := normalizeRuntimeIntField(fields, key, defaultValue, minValue, maxValue)
		if c {
			changed = true
			repairs = append(repairs, reason)
			return defaultValue
		}
		return v
	}
	out := runtimeSubscriptionTunables{
		FetchTimeoutSeconds: int(field("fetch_timeout_seconds", int64(def.FetchTimeoutSeconds), 1, 120)),
		TotalTimeoutSeconds: int(field("total_timeout_seconds", int64(def.TotalTimeoutSeconds), 1, 300)),
		MaxAttempts:         int(field("max_attempts", int64(def.MaxAttempts), 1, 10)),
		RetryDelayMS:        int(field("retry_delay_ms", int64(def.RetryDelayMS), 0, 10000)),
		DelayTestTimeoutMS:  int(field("delay_test_timeout_ms", int64(def.DelayTestTimeoutMS), 100, 60000)),
	}
	if out.TotalTimeoutSeconds < out.FetchTimeoutSeconds {
		out.FetchTimeoutSeconds = def.FetchTimeoutSeconds
		out.TotalTimeoutSeconds = def.TotalTimeoutSeconds
		changed = true
		repairs = append(repairs, "subscription: total_timeout_seconds 小于 fetch_timeout_seconds，父/子超时成对回落默认值")
	}
	fields["fetch_timeout_seconds"] = mustMarshalRuntimeValue(out.FetchTimeoutSeconds)
	fields["total_timeout_seconds"] = mustMarshalRuntimeValue(out.TotalTimeoutSeconds)
	fields["max_attempts"] = mustMarshalRuntimeValue(out.MaxAttempts)
	fields["retry_delay_ms"] = mustMarshalRuntimeValue(out.RetryDelayMS)
	fields["delay_test_timeout_ms"] = mustMarshalRuntimeValue(out.DelayTestTimeoutMS)
	tunables["subscription"] = mustMarshalRuntimeValue(fields)
	return out, repairs, changed
}

func normalizeRuntimeOpenVPNProbeSection(tunables map[string]json.RawMessage) (runtimeOpenVPNProbeTunables, []string, bool) {
	def := defaultRuntimeOpenVPNProbeTunables()
	var fields map[string]json.RawMessage
	changed := false
	if raw, ok := tunables["openvpn_probe"]; ok {
		if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
			changed = true
			fields = map[string]json.RawMessage{}
		}
	} else {
		changed = true
		fields = map[string]json.RawMessage{}
	}
	var repairs []string
	field := func(key string, defaultValue, minValue, maxValue int64, is64 bool) int64 {
		v, c, reason := normalizeRuntimeIntField(fields, key, defaultValue, minValue, maxValue)
		if c {
			changed = true
			repairs = append(repairs, reason)
			return defaultValue
		}
		return v
	}
	out := runtimeOpenVPNProbeTunables{
		HandshakeAttemptSeconds: int(field("handshake_attempt_seconds", int64(def.HandshakeAttemptSeconds), 1, 120, false)),
		ReachTimeoutSeconds:     int(field("reach_timeout_seconds", int64(def.ReachTimeoutSeconds), 1, 30, false)),
		MinSampleBytes:          field("min_sample_bytes", def.MinSampleBytes, 1024, 1<<20, true),
		DownloadWindowSeconds:   int(field("download_window_seconds", int64(def.DownloadWindowSeconds), 1, 60, false)),
		SampleWarmupMS:          int(field("sample_warmup_ms", int64(def.SampleWarmupMS), 0, 5000, false)),
		SampleSegmentMS:         int(field("sample_segment_ms", int64(def.SampleSegmentMS), 50, 5000, false)),
		BytesPerNode:            int(field("bytes_per_node", int64(def.BytesPerNode), 64<<10, 16<<20, false)),
		TotalBytes:              field("total_bytes", def.TotalBytes, 1<<20, 1<<30, true),
		TotalBytesCeiling:       field("total_bytes_ceiling", def.TotalBytesCeiling, 64<<20, 1<<30, true),
		PerNodeTimeoutSeconds:   int(field("per_node_timeout_seconds", int64(def.PerNodeTimeoutSeconds), 5, 180, false)),
		Concurrency:             int(field("concurrency", int64(def.Concurrency), 1, 32, false)),
		UDPAutoRankConcurrency:  int(field("udp_auto_rank_concurrency", int64(def.UDPAutoRankConcurrency), 1, 16, false)),
		ProbeMixedPort:          int(field("probe_mixed_port", int64(def.ProbeMixedPort), 1, 65535, false)),
		ProbeAPIPort:            int(field("probe_api_port", int64(def.ProbeAPIPort), 1, 65535, false)),
	}
	if out.MinSampleBytes > int64(out.BytesPerNode) {
		out.MinSampleBytes = def.MinSampleBytes
		out.BytesPerNode = def.BytesPerNode
		changed = true
		repairs = append(repairs, "openvpn_probe: min_sample_bytes > bytes_per_node，成对回落默认值")
	}
	if out.SampleWarmupMS+out.SampleSegmentMS >= out.DownloadWindowSeconds*1000 {
		out.DownloadWindowSeconds = def.DownloadWindowSeconds
		out.SampleWarmupMS = def.SampleWarmupMS
		out.SampleSegmentMS = def.SampleSegmentMS
		changed = true
		repairs = append(repairs, "openvpn_probe: 采样预热+分段不小于下载窗口，成组回落默认值")
	}
	if int64(out.BytesPerNode) > out.TotalBytes || out.TotalBytes > out.TotalBytesCeiling {
		out.BytesPerNode = def.BytesPerNode
		out.TotalBytes = def.TotalBytes
		out.TotalBytesCeiling = def.TotalBytesCeiling
		changed = true
		repairs = append(repairs, "openvpn_probe: 单节点/总字节/上限约束矛盾，成组回落默认值")
	}
	if out.PerNodeTimeoutSeconds < out.HandshakeAttemptSeconds+out.DownloadWindowSeconds {
		out.HandshakeAttemptSeconds = def.HandshakeAttemptSeconds
		out.DownloadWindowSeconds = def.DownloadWindowSeconds
		out.PerNodeTimeoutSeconds = def.PerNodeTimeoutSeconds
		changed = true
		repairs = append(repairs, "openvpn_probe: 单节点超时不足以覆盖握手+下载，成组回落默认值")
	}
	if out.UDPAutoRankConcurrency > out.Concurrency {
		out.Concurrency = def.Concurrency
		out.UDPAutoRankConcurrency = def.UDPAutoRankConcurrency
		changed = true
		repairs = append(repairs, "openvpn_probe: UDP 自动并发大于总并发，成对回落默认值")
	}
	if out.ProbeMixedPort == out.ProbeAPIPort {
		out.ProbeMixedPort = def.ProbeMixedPort
		out.ProbeAPIPort = def.ProbeAPIPort
		changed = true
		repairs = append(repairs, "openvpn_probe: 临时 mixed/API 端口相同，成对回落默认值")
	}
	fields["handshake_attempt_seconds"] = mustMarshalRuntimeValue(out.HandshakeAttemptSeconds)
	fields["reach_timeout_seconds"] = mustMarshalRuntimeValue(out.ReachTimeoutSeconds)
	fields["min_sample_bytes"] = mustMarshalRuntimeValue(out.MinSampleBytes)
	fields["download_window_seconds"] = mustMarshalRuntimeValue(out.DownloadWindowSeconds)
	fields["sample_warmup_ms"] = mustMarshalRuntimeValue(out.SampleWarmupMS)
	fields["sample_segment_ms"] = mustMarshalRuntimeValue(out.SampleSegmentMS)
	fields["bytes_per_node"] = mustMarshalRuntimeValue(out.BytesPerNode)
	fields["total_bytes"] = mustMarshalRuntimeValue(out.TotalBytes)
	fields["total_bytes_ceiling"] = mustMarshalRuntimeValue(out.TotalBytesCeiling)
	fields["per_node_timeout_seconds"] = mustMarshalRuntimeValue(out.PerNodeTimeoutSeconds)
	fields["concurrency"] = mustMarshalRuntimeValue(out.Concurrency)
	fields["udp_auto_rank_concurrency"] = mustMarshalRuntimeValue(out.UDPAutoRankConcurrency)
	fields["probe_mixed_port"] = mustMarshalRuntimeValue(out.ProbeMixedPort)
	fields["probe_api_port"] = mustMarshalRuntimeValue(out.ProbeAPIPort)
	tunables["openvpn_probe"] = mustMarshalRuntimeValue(fields)
	return out, repairs, changed
}

func normalizeRuntimeTrustedRegistrationURLField(fields map[string]json.RawMessage, key, defaultValue string) (string, bool, []string) {
	raw, ok := fields[key]
	if !ok {
		return defaultValue, true, []string{key + ": 字段缺失"}
	}
	var got string
	if err := json.Unmarshal(raw, &got); err != nil {
		return defaultValue, true, []string{key + ": 类型不是字符串"}
	}
	clean := strings.TrimSpace(got)
	u, err := url.Parse(clean)
	if err != nil || u == nil || u.Scheme != "https" || strings.ToLower(u.Hostname()) != "api.cloudflareclient.com" ||
		u.Port() != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !runtimeRegistrationPathRE.MatchString(u.EscapedPath()) {
		return defaultValue, true, []string{key + ": 只允许 https://api.cloudflareclient.com/v0aXXXX/reg（四位十六进制版本）"}
	}
	canonical := "https://api.cloudflareclient.com" + u.EscapedPath()
	return canonical, canonical != got, []string{}
}

func normalizeRuntimeMasqueConnectURI(fields map[string]json.RawMessage, key, defaultValue string) (string, bool, []string) {
	raw, ok := fields[key]
	if !ok {
		return defaultValue, true, []string{key + ": 字段缺失"}
	}
	var got string
	if err := json.Unmarshal(raw, &got); err != nil {
		return defaultValue, true, []string{key + ": 类型不是字符串"}
	}
	clean := strings.TrimSpace(got)
	u, err := url.Parse(clean)
	if err != nil || u == nil || u.Scheme != "https" || strings.ToLower(u.Hostname()) != "cloudflareaccess.com" ||
		u.Port() != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return defaultValue, true, []string{key + ": 只允许 https://cloudflareaccess.com"}
	}
	canonical := "https://cloudflareaccess.com"
	return canonical, canonical != got, []string{}
}

func normalizeRuntimeGeoDataSourceOrder(fields map[string]json.RawMessage, key string, defaults []string) ([]string, bool, []string) {
	raw, ok := fields[key]
	if !ok {
		return append([]string(nil), defaults...), true, []string{key + ": 字段缺失"}
	}
	var got []string
	if err := json.Unmarshal(raw, &got); err != nil || len(got) == 0 || len(got) > 5 {
		return append([]string(nil), defaults...), true, []string{key + ": 必须是1～5项的已批准Geo镜像标签列表"}
	}
	allowed := map[string]bool{
		"jsDelivr": true, "Fastly": true, "ghproxy.net": true, "gh-proxy.com": true, "github.com": true,
	}
	seen := map[string]bool{}
	for _, label := range got {
		if !allowed[label] || seen[label] {
			return append([]string(nil), defaults...), true, []string{key + ": 包含未知或重复Geo镜像标签"}
		}
		seen[label] = true
	}
	return append([]string(nil), got...), false, nil
}

func normalizeRuntimeDNSResolverSection(fields map[string]json.RawMessage, key string, def runtimeDNSResolverResources) (runtimeDNSResolverResources, bool, []string) {
	var nested map[string]json.RawMessage
	changed := false
	if raw, ok := fields[key]; ok {
		if err := json.Unmarshal(raw, &nested); err != nil || nested == nil {
			changed = true
			nested = map[string]json.RawMessage{}
		}
	} else {
		changed = true
		nested = map[string]json.RawMessage{}
	}
	var repairs []string
	ipList := func(name string, defaults []string) []string {
		raw, ok := nested[name]
		if !ok {
			changed = true
			repairs = append(repairs, name+": 字段缺失")
			return append([]string(nil), defaults...)
		}
		var got []string
		if err := json.Unmarshal(raw, &got); err != nil || len(got) == 0 || len(got) > 16 {
			changed = true
			repairs = append(repairs, name+": 必须是1～16项公网IP列表")
			return append([]string(nil), defaults...)
		}
		out := make([]string, 0, len(got))
		seen := map[string]bool{}
		bad := false
		for _, item := range got {
			addr, err := netip.ParseAddr(strings.TrimSpace(item))
			if err != nil || !isPublicResolverAddr(addr) || seen[addr.String()] {
				bad = true
				break
			}
			seen[addr.String()] = true
			out = append(out, addr.String())
		}
		if bad {
			changed = true
			repairs = append(repairs, name+": 含非法、非公网或重复IP")
			return append([]string(nil), defaults...)
		}
		return out
	}
	urlList := func(name string, defaults []string, family string) []string {
		raw, ok := nested[name]
		if !ok {
			changed = true
			repairs = append(repairs, name+": 字段缺失")
			return append([]string(nil), defaults...)
		}
		var got []string
		if err := json.Unmarshal(raw, &got); err != nil || len(got) == 0 || len(got) > 16 {
			changed = true
			repairs = append(repairs, name+": 必须是1～16项HTTPS DoH URL")
			return append([]string(nil), defaults...)
		}
		clean, reasons := normalizeRuntimeDoHList(got, family)
		if len(reasons) > 0 {
			changed = true
			repairs = append(repairs, name+": "+strings.Join(reasons, "；"))
			return append([]string(nil), defaults...)
		}
		return clean
	}
	domainList := func(name string, defaults []string) []string {
		raw, ok := nested[name]
		if !ok {
			changed = true
			repairs = append(repairs, name+": 字段缺失")
			return append([]string(nil), defaults...)
		}
		var got []string
		if err := json.Unmarshal(raw, &got); err != nil || len(got) == 0 || len(got) > 32 {
			changed = true
			repairs = append(repairs, name+": 必须是1～32项DNS服务域名")
			return append([]string(nil), defaults...)
		}
		out := make([]string, 0, len(got))
		seen := map[string]bool{}
		for _, item := range got {
			d := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(item), "."))
			if !runtimeDNSDomainRE.MatchString(d) || seen[d] {
				changed = true
				repairs = append(repairs, name+": 含非法或重复DNS域名")
				return append([]string(nil), defaults...)
			}
			seen[d] = true
			out = append(out, d)
		}
		return out
	}
	out := runtimeDNSResolverResources{
		DomesticResolverIPs:  ipList("domestic_resolver_ips", def.DomesticResolverIPs),
		DomesticBootstrapIPs: ipList("domestic_bootstrap_ips", def.DomesticBootstrapIPs),
		DomesticDoHURLs:      urlList("domestic_doh_urls", def.DomesticDoHURLs, "any"),
		ForeignDoHIPv4URLs:   urlList("foreign_doh_ipv4_urls", def.ForeignDoHIPv4URLs, "v4"),
		ForeignDoHIPv6URLs:   urlList("foreign_doh_ipv6_urls", def.ForeignDoHIPv6URLs, "v6"),
		DomesticDNSDomains:   domainList("domestic_dns_domains", def.DomesticDNSDomains),
	}
	nested["domestic_resolver_ips"] = mustMarshalRuntimeValue(out.DomesticResolverIPs)
	nested["domestic_bootstrap_ips"] = mustMarshalRuntimeValue(out.DomesticBootstrapIPs)
	nested["domestic_doh_urls"] = mustMarshalRuntimeValue(out.DomesticDoHURLs)
	nested["foreign_doh_ipv4_urls"] = mustMarshalRuntimeValue(out.ForeignDoHIPv4URLs)
	nested["foreign_doh_ipv6_urls"] = mustMarshalRuntimeValue(out.ForeignDoHIPv6URLs)
	nested["domestic_dns_domains"] = mustMarshalRuntimeValue(out.DomesticDNSDomains)
	fields[key] = mustMarshalRuntimeValue(nested)
	return out, changed, repairs
}

func isPublicResolverAddr(addr netip.Addr) bool {
	if !addr.IsValid() || !addr.IsGlobalUnicast() || addr.IsPrivate() || addr.IsLoopback() ||
		addr.IsLinkLocalUnicast() || addr.IsMulticast() || addr.IsUnspecified() {
		return false
	}
	addr = addr.Unmap()
	for _, prefix := range []netip.Prefix{
		netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("2001:db8::/32"),
	} {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}

func normalizeRuntimeDoHList(in []string, family string) ([]string, []string) {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	var reasons []string
	for i, raw := range in {
		clean := strings.TrimSpace(raw)
		u, err := url.Parse(clean)
		if err != nil || u == nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Hostname() == "" {
			reasons = append(reasons, fmt.Sprintf("第%d项不是合法HTTPS DoH URL", i+1))
			continue
		}
		host := u.Hostname()
		addr, addrErr := netip.ParseAddr(host)
		if addrErr == nil {
			if !isPublicResolverAddr(addr) || (family == "v4" && !addr.Is4()) || (family == "v6" && !addr.Is6()) {
				reasons = append(reasons, fmt.Sprintf("第%d项IP非公网或地址族不符", i+1))
				continue
			}
		} else if family == "v4" || family == "v6" {
			reasons = append(reasons, fmt.Sprintf("第%d项境外DoH必须使用指定地址族的IP字面量", i+1))
			continue
		} else if !runtimeDNSDomainRE.MatchString(strings.ToLower(host)) {
			reasons = append(reasons, fmt.Sprintf("第%d项DoH域名非法", i+1))
			continue
		}
		if seen[clean] {
			reasons = append(reasons, fmt.Sprintf("第%d项重复", i+1))
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	return out, reasons
}

func normalizeRuntimeIntField(fields map[string]json.RawMessage, key string, defaultValue, minValue, maxValue int64) (int64, bool, string) {
	raw, ok := fields[key]
	if !ok {
		return defaultValue, true, key + ": 字段缺失"
	}
	var got int64
	if err := json.Unmarshal(raw, &got); err != nil {
		return defaultValue, true, key + ": 类型不是整数"
	}
	if got < minValue || got > maxValue {
		return defaultValue, true, fmt.Sprintf("%s: %d 超出范围 %d..%d", key, got, minValue, maxValue)
	}
	return got, false, ""
}

func mustMarshalRuntimeValue(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		// 这里只序列化字符串、字符串列表和 RawMessage map，正常不可能失败。
		panic(fmt.Sprintf("序列化 runtime-resources 字段失败: %v", err))
	}
	return raw
}

func normalizeRuntimeURLListField(fields map[string]json.RawMessage, key string, defaults []string, policy runtimeURLPolicy) ([]string, bool, []string) {
	raw, ok := fields[key]
	if !ok {
		return append([]string(nil), defaults...), true, []string{key + ": 字段缺失"}
	}
	var got []string
	if err := json.Unmarshal(raw, &got); err != nil || got == nil {
		return append([]string(nil), defaults...), true, []string{key + ": 类型不是字符串列表"}
	}
	clean, reasons := normalizeRuntimeURLList(got, policy)
	if len(clean) == 0 {
		reasons = append(reasons, key+": 没有合法 URL，回落默认值")
		return append([]string(nil), defaults...), true, []string{key + ": " + strings.Join(reasons, "；")}
	}
	changed := !reflect.DeepEqual(got, clean)
	if !changed {
		return clean, false, nil
	}
	return clean, true, []string{key + ": " + strings.Join(reasons, "；")}
}

func normalizeRuntimeURLStringField(fields map[string]json.RawMessage, key, defaultValue string, policy runtimeURLPolicy) (string, bool, []string) {
	raw, ok := fields[key]
	if !ok {
		return defaultValue, true, []string{key + ": 字段缺失"}
	}
	var got string
	if err := json.Unmarshal(raw, &got); err != nil {
		return defaultValue, true, []string{key + ": 类型不是字符串"}
	}
	clean, reasons := normalizeRuntimeURL(got, policy)
	if len(reasons) > 0 {
		return defaultValue, true, []string{key + ": " + strings.Join(reasons, "；")}
	}
	if clean != got {
		return clean, true, []string{key + ": 已去除首尾空白"}
	}
	return clean, false, nil
}

func normalizeRuntimeURLList(in []string, policy runtimeURLPolicy) ([]string, []string) {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	var reasons []string
	for i, raw := range in {
		clean, why := normalizeRuntimeURL(raw, policy)
		if len(why) > 0 {
			reasons = append(reasons, fmt.Sprintf("第%d项无效(%s)", i+1, strings.Join(why, ",")))
			continue
		}
		if seen[clean] {
			reasons = append(reasons, fmt.Sprintf("第%d项重复", i+1))
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	if policy.Max > 0 && len(out) > policy.Max {
		reasons = append(reasons, fmt.Sprintf("超过 %d 项上限", policy.Max))
		out = out[:policy.Max]
	}
	return out, reasons
}

func normalizeRuntimeURL(raw string, policy runtimeURLPolicy) (string, []string) {
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return "", []string{"为空"}
	}
	if len(clean) > 2048 {
		return "", []string{"超过 2048 字节"}
	}
	probe := clean
	if policy.RequireBytePlaceholder {
		if strings.Count(probe, "%d") != 1 {
			return "", []string{"必须且只能包含一个 %d 占位符"}
		}
		probe = strings.Replace(probe, "%d", "0", 1)
	} else if strings.Contains(probe, "%d") {
		return "", []string{"只能在后端吞吐主 URL 中使用 %d"}
	}
	u, err := url.Parse(probe)
	if err != nil || u == nil || u.Scheme == "" || u.Host == "" || u.Opaque != "" {
		return "", []string{"不是绝对 URL"}
	}
	if u.User != nil {
		return "", []string{"不允许携带用户名或密码"}
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", []string{"缺少主机名"}
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" {
		legacyOK := (policy.AllowLegacyIPAPIHTTP && scheme == "http" && host == "ip-api.com") ||
			(policy.AllowGstaticProbeHTTP && scheme == "http" && host == "www.gstatic.com")
		if !legacyOK {
			return "", []string{"必须使用 HTTPS"}
		}
	}
	if policy.RequireIPv6LiteralHost {
		addr, err := netip.ParseAddr(strings.Trim(u.Hostname(), "[]"))
		if err != nil || !addr.Is6() || addr.Zone() != "" {
			return "", []string{"主机必须是 IPv6 字面量"}
		}
	}
	return clean, nil
}
