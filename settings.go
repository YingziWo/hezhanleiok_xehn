package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/xhwarp/warp-client/internal/core"
)

// Pages of the shell. The window opens on the page the user left, so these
// values are persisted and must stay stable across releases.
const (
	pageHome     = "home"
	pageNodes    = "nodes"
	pageRules    = "rules"
	pageSettings = "settings"
	pageAbout    = "about"
	pageLogs     = "logs"
)

// Appearance. ThemeAuto follows the system's light/dark setting.
const (
	themeLight = "light"
	themeDark  = "dark"
	themeAuto  = "auto"
)

// UI languages.
const (
	langZH = "zh"
	langEN = "en"
)

// Routing presets. Four map onto rule sets around the exit; direct is the
// core's own `mode: direct`. legacyModeRule is what the old "rule" choice was
// called on disk and is migrated to custom when read.
const (
	modeBypass     = "bypass"
	modeBlacklist  = "blacklist"
	modeGlobal     = "global"
	modeDirect     = "direct"
	modeCustom     = "custom"
	legacyModeRule = "rule"
)

// Traffic capture: how applications reach the tunnel. The system proxy only
// catches apps that honour WinINET; a TUN device routes the whole machine and
// needs administrator rights (the core embeds wintun, so no extra DLL is needed).
const (
	captureProxy = "proxy"
	captureTun   = "tun"
)

// Tunnel address families. v4 and v6 restrict the tunnel to one family; both
// carries the two side by side. Nested protocols (wwarp, masque-mm) cannot use
// anything but v4: their inner MTU is below IPv6's 1280-byte minimum.
const (
	famV4   = "v4"
	famV6   = "v6"
	famBoth = "both"
)

// clientSettings is the persisted preference set. It is deliberately separate
// from clientState: a session is ephemeral (it can end at any moment, and
// disconnect clears it), while these choices are the user's and must survive a
// restart, a crash, or a reconnect. Everything a settings page can change lives
// here, so the file is also the single place to look when asking "what is this
// install configured to do".
type clientSettings struct {
	// SchemaVersion 标记持久化结构版本；旧文件没有该字段时按 0 读取并在内存
	// 迁移，saveSettings 始终写当前版本。
	SchemaVersion int `json:"schema_version,omitempty"`
	// Appearance. Applied live — switching theme or language repaints the
	// window, it does not restart it.
	Theme string `json:"theme"`
	Lang  string `json:"lang"`

	// Session choices, remembered so a restart starts where you left off.
	Proto      string `json:"proto"`
	OuterProto string `json:"outer_proto"`
	InnerProto string `json:"inner_proto"`
	Rescan     bool   `json:"rescan"`
	Psiphon    bool   `json:"psiphon"`
	// OpenVPN is the V2 egress switch: a VPN Gate relay dialled from inside the
	// base protocol. Mutually exclusive with Psiphon — both replace the final
	// exit, and a session can only land in one place.
	OpenVPN    bool `json:"openvpn"`
	AutoRepair bool `json:"auto_repair"`
	// PsiphonRegion is the preferred Psiphon exit country (ISO alpha-2, upper
	// case). Empty means "automatic" — Psiphon picks the region itself.
	PsiphonRegion string `json:"psiphon_region"`
	// OpenVPNRegion is the preferred VPN Gate exit country (ISO alpha-2, upper
	// case). Empty means "automatic" — the fastest reachable node wins.
	OpenVPNRegion string `json:"openvpn_region"`
	// OpenVPNNode pins one relay inside that country (country-ip-port, the same
	// id the picker shows). Empty means "auto": the connect picks by latency.
	OpenVPNNode string `json:"openvpn_node"`
	// OpenVPNUDPOnly 是正式的“仅 UDP”模式开关。默认关闭；开启后选择器、
	// 连接、修复和测速只使用专用 UDP 节点池，固定节点只作为首选，失败后
	// 允许自动轮换其他 UDP 中继。旧键 openvpn_experimental_udp 在读取时迁移。
	OpenVPNUDPOnly bool `json:"openvpn_udp_only,omitempty"`
	// OpenVPNExperimentalUDP 只用于读取 p1.07～p1.05 的旧设置，迁移后清零且
	// 不再写回；保留字段是为了兼容旧 JSON，不代表当前界面仍是实验功能。
	OpenVPNExperimentalUDP bool `json:"openvpn_experimental_udp,omitempty"`
	// Pin is the endpoint the user picked as the default node; empty means the
	// fastest cached endpoint wins.
	Pin string `json:"pin"`

	// Mode B (Clash subscription): imported proxies are the base outbound.
	// ConnMode empty or "warp" keeps the original WARP pipeline untouched, so
	// an upgraded 1.0.4 install behaves exactly as before.
	ConnMode      string      `json:"conn_mode,omitempty"`
	Subscriptions []string    `json:"subscriptions,omitempty"`
	CustomProxies []ProxySpec `json:"custom_proxies,omitempty"`
	ActiveProxy   string      `json:"active_proxy,omitempty"`
	// SubAutoSelect makes the connect pick the lowest-latency measured proxy
	// instead of the one the user clicked. DelayMS is filled by the node
	// page's "延迟测试" action.
	SubAutoSelect bool `json:"sub_auto_select,omitempty"`
	// SubSources are the managed subscriptions (name + group + origin). Each
	// imported node carries the matching SubID. Subscriptions []string above is
	// the legacy URL-only list, kept so an old file still loads; loadSettings
	// migrates it into SubSources and normalize keeps the two in sync.
	SubSources []SubSource `json:"sub_sources,omitempty"`
	// ActiveSub is the subscription the node page is filtered to ("" = all).
	// It is a VIEW filter only: the connect pipeline still uses ActiveProxy
	// over the full CustomProxies, so switching the view never drops a tunnel.
	ActiveSub string `json:"active_sub,omitempty"`

	// Local proxy: where clients point, where the core's API listens, and
	// whether other devices on the LAN may use the mixed port.
	MixedPort int  `json:"mixed_port"`
	APIPort   int  `json:"api_port"`
	AllowLan  bool `json:"allow_lan"`
	// LanUser/LanPass gate the LAN listener. Empty means "no auth", which is the
	// common case on a home network; setting both makes mihomo demand
	// user:password on the mixed port.
	LanUser     string `json:"lan_user,omitempty"`
	LanPass     string `json:"lan_pass,omitempty"`
	CaptureMode string `json:"capture_mode"`

	// Network. IPFamily is the tunnel's address family (v4/v6/both); it is
	// separate from the endpoint scan family, which only ever asks whether the
	// cached endpoint pool is v4 or v6.
	IPFamily   string `json:"ip_family"`
	MTU        int    `json:"mtu"`
	TimeoutSec int    `json:"timeout_sec"`

	// Performance tuning. EndpointRank orders the working endpoints a connect
	// tries: "ping" (lowest latency, the historical default) or "speed"
	// (steady-state throughput tiers, latency only within a tier). Empty keeps
	// ping, so an upgraded install behaves exactly as before until opted in.
	EndpointRank string `json:"endpoint_rank,omitempty"`
	// IPStack and Congestion override the MASQUE inner gVisor stack and the QUIC
	// congestion controller. Empty keeps the shipped defaults (gvisor / bbr);
	// the renderer falls back to those if the running core rejects a choice.
	IPStack    string `json:"ip_stack,omitempty"`
	Congestion string `json:"congestion_controller,omitempty"`

	// DNS: DNSCustom is a comma separated resolver list (empty = not set);
	// DNSOff stops the client from handing any resolver to the tunnel at all;
	// DNSLeak routes resolver queries through the tunnel and, in TUN mode,
	// hijacks every port-53 packet so no query escapes outside the tunnel.
	DNSCustom string `json:"dns_custom"`
	DNSOff    bool   `json:"dns_off"`
	DNSLeak   bool   `json:"dns_leak"`

	// ProxyMode is the routing preset: bypass (mainland direct, rest proxied),
	// blacklist (only DomainProxy is proxied), global (everything proxied),
	// direct (nothing proxied), or custom (domain lists, rest proxied).
	ProxyMode string `json:"proxy_mode"`

	// Domain lists: comma separated suffixes routed straight (DomainDirect) or
	// through the exit (DomainProxy). They become DOMAIN-SUFFIX rules, which
	// need no geo data. The list order decides: proxy rules are emitted first,
	// so a domain in both lists goes through the tunnel.
	DomainDirect string `json:"domain_direct"`
	DomainProxy  string `json:"domain_proxy"`

	// Behaviour.
	AutoConnect bool `json:"auto_connect"`
	AutoStart   bool `json:"auto_start"`

	// ControlCode 仅用于读取旧版 settings.json 的兼容字段。远程停用功能已经
	// 移除，normalize 会清空它，后续保存不再写回。
	ControlCode string `json:"control_code,omitempty"`

	// Starred holds endpoints marked as favourites; the node list shows them
	// first and they survive a rescan.
	// Starred []string `json:"starred"`

	// Pre-capture-mode fields: read once to migrate an old settings.json, then
	// cleared by normalize so they are never written again. Pointers keep
	// "absent" distinguishable from an explicit false.
	Tun         *bool `json:"tun,omitempty"`
	SystemProxy *bool `json:"system_proxy,omitempty"`
	IPv6        *bool `json:"ipv6,omitempty"`

	// Starred holds endpoints marked as favourites; the node list shows them
	// first and they survive a rescan.
	Starred []string `json:"starred"`

	// StartupNoticeCount 记录启动提示框的触发计数器（0~9，满10归零）
	StartupNoticeCount int `json:"startup_notice_count"`
}

const (
	settingsName          = "settings.json"
	settingsSchemaVersion = 3
)

func defaultSettings() clientSettings {
	return clientSettings{
		SchemaVersion: settingsSchemaVersion,
		Theme:         themeLight,
		Lang:          langZH,
		Proto:         protoAWG,
		OuterProto:    protoWG,
		InnerProto:    protoWG,
		AutoRepair:    true,
		MixedPort:     core.DefaultMixedPort,
		APIPort:       core.DefaultAPIPort,
		CaptureMode:   captureProxy,
		IPFamily:      famV4,
		TimeoutSec:    2,
		DNSLeak:       true,
		// Global by default. The shipped rule set is the one that sends every
		// domain through the exit; 自定义 was the default before and it silently
		// ran on whatever the rule editor happened to contain, which on a fresh
		// install is "everything direct" — a first connect that looks broken
		// because nothing is being proxied.
		ProxyMode:    modeGlobal,
		EndpointRank: rankSpeed,
	}
}

func settingsPath() (string, error) {
	d, err := appDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, settingsName), nil
}

// loadSettings 返回持久化偏好。缺失文件是全新安装；损坏文件不再静默丢掉，
// 会先保留带时间戳的原始备份并记录日志，再回退默认值。旧结构在内存中迁移，
// 日志写明源版本、目标版本和具体迁移项。
func loadSettings() clientSettings {
	s := defaultSettings()
	// Unmarshal 到零版本对象，确保旧文件缺少 schema_version 时不会被默认值
	// 掩盖，从而能准确判断是否需要迁移和记录日志。
	s.SchemaVersion = 0
	p, err := settingsPath()
	if err != nil {
		return defaultSettings()
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return defaultSettings()
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		backup := backupCorruptSettings(p, raw)
		if backup != "" {
			log.Printf("settings: %s 损坏，已备份到 %s，本次使用出厂默认值：%v", settingsName, filepath.Base(backup), err)
		} else {
			log.Printf("settings: %s 损坏且备份失败，本次使用出厂默认值：%v", settingsName, err)
		}
		return defaultSettings()
	}
	fromVersion := s.SchemaVersion
	notes := migrateLegacySettings(raw, &s)
	s.normalize()
	if fromVersion != settingsSchemaVersion || len(notes) > 0 {
		if fromVersion < settingsSchemaVersion {
			notes = append([]string{fmt.Sprintf("schema %d -> %d", fromVersion, settingsSchemaVersion)}, notes...)
		}
		if len(notes) == 0 {
			notes = append(notes, "规范化字段")
		}
		log.Printf("settings: 已迁移 %s：%s", settingsName, strings.Join(notes, "；"))
	}
	return s
}

// migrateLegacySettings 只负责把旧键转换成当前模型，兼容逻辑集中在 load
// 路径；返回值用于迁移日志，不记录任何账号或凭据内容。
func migrateLegacySettings(raw []byte, s *clientSettings) []string {
	var notes []string
	// 旧文件分别保存 tun/ipv6；只有新键确实缺失时才按旧开关迁移，避免覆盖
	// 用户在新版本中显式选择的值。
	var keys map[string]json.RawMessage
	if json.Unmarshal(raw, &keys) == nil {
		if _, ok := keys["capture_mode"]; !ok && s.Tun != nil && *s.Tun {
			s.CaptureMode = captureTun
			notes = append(notes, "旧 tun 开关 -> capture_mode=tun")
		}
		if _, ok := keys["ip_family"]; !ok && s.IPv6 != nil && *s.IPv6 {
			s.IPFamily = famV6
			notes = append(notes, "旧 ipv6 开关 -> ip_family=v6")
		}
	}
	var legacy struct {
		GeoSplit bool  `json:"geo_split"`
		OldUDP   *bool `json:"openvpn_experimental_udp"`
	}
	if json.Unmarshal(raw, &legacy) == nil && legacy.GeoSplit && s.ProxyMode == legacyModeRule {
		s.ProxyMode = modeBypass
		notes = append(notes, "旧 rule+geo_split -> bypass")
	}
	if legacy.OldUDP != nil {
		if _, hasNew := keys["openvpn_udp_only"]; !hasNew && *legacy.OldUDP {
			s.OpenVPNUDPOnly = true
			notes = append(notes, "旧 openvpn_experimental_udp=true -> openvpn_udp_only=true")
		}
		s.OpenVPNExperimentalUDP = false
	}
	if len(s.SubSources) == 0 && len(s.Subscriptions) > 0 {
		migrated := 0
		for _, u := range s.Subscriptions {
			if u = strings.TrimSpace(u); u != "" {
				s.SubSources = append(s.SubSources, SubSource{
					ID: newSubID(), Name: subNameFromURL(u), URL: u, Kind: "url",
				})
				migrated++
			}
		}
		if len(s.SubSources) == 1 {
			id := s.SubSources[0].ID
			for i := range s.CustomProxies {
				if s.CustomProxies[i].SubID == "" {
					s.CustomProxies[i].SubID = id
				}
			}
		}
		if migrated > 0 {
			notes = append(notes, fmt.Sprintf("旧 subscriptions 列表迁移 %d 项 -> sub_sources", migrated))
		}
	}
	return notes
}

func saveSettings(s clientSettings) error {
	p, err := settingsPath()
	if err != nil {
		return err
	}
	s.normalize()
	if s.SchemaVersion < settingsSchemaVersion {
		s.SchemaVersion = settingsSchemaVersion
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeSettingsAtomic(p, raw)
}

func backupCorruptSettings(path string, raw []byte) string {
	stamp := time.Now().Format("20060102-150405.000")
	dst := strings.TrimSuffix(path, filepath.Ext(path)) + ".corrupt-" + stamp + ".bak"
	if err := os.WriteFile(dst, raw, 0o600); err != nil {
		return ""
	}
	return dst
}

// writeSettingsAtomic 写临时文件、Sync 落盘、关闭后再原子替换，避免断电或
// 进程被杀时把 settings.json 截成半个 JSON；失败时清掉临时文件保留旧配置。
func writeSettingsAtomic(path string, raw []byte) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("open %s: %w", tmp, err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("sync %s: %w", tmp, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	cleanup = false
	return nil
}

// normalize clamps everything that reaches the renderer. A hand-edited file
// must not be able to produce a core config that fails to parse, nor an
// unopenable window — a bad port, MTU or page name here would look like "the
// client is broken", not "the file is wrong".
func (s *clientSettings) normalize() {
	// Mode B defaults to off: an upgraded install must keep the WARP path.
	if s.ConnMode != "subscription" {
		s.ConnMode = "warp"
	}
	if len(s.SubSources) > 64 {
		s.SubSources = s.SubSources[:64]
	}
	seenSub := make(map[string]bool, len(s.SubSources))
	subs := s.SubSources[:0]
	for _, src := range s.SubSources {
		src.Name = strings.TrimSpace(src.Name)
		src.Group = strings.TrimSpace(src.Group)
		src.URL = strings.TrimSpace(src.URL)
		if src.ID == "" || seenSub[src.ID] {
			src.ID = newSubID()
		}
		seenSub[src.ID] = true
		if src.Name == "" {
			if src.URL != "" {
				src.Name = subNameFromURL(src.URL)
			} else {
				src.Name = "订阅"
			}
		}
		switch src.Kind {
		case "url", "file", "clipboard", "qr", "single":
		default:
			if src.URL != "" {
				src.Kind = "url"
			} else {
				src.Kind = "single"
			}
		}
		subs = append(subs, src)
	}
	s.SubSources = subs
	// The legacy URL-only list is migration input only; never persist it again.
	s.Subscriptions = nil
	// ActiveSub is a view filter: keep it only when it names a live source.
	if s.ActiveSub != "" && s.subSourceByID(s.ActiveSub) == nil {
		s.ActiveSub = ""
	}
	if len(s.CustomProxies) > 512 {
		s.CustomProxies = s.CustomProxies[:512]
	}
	switch s.Theme {
	case themeLight, themeDark, themeAuto:
	default:
		s.Theme = themeLight
	}
	switch s.Lang {
	case langZH, langEN:
	default:
		s.Lang = langZH
	}
	if s.Proto == "" {
		s.Proto = protoAWG
	}
	if _, err := parseProto(s.Proto); err != nil {
		s.Proto = protoAWG
	}
	if s.OuterProto == "" {
		s.OuterProto = protoWG
	}
	if s.InnerProto == "" {
		s.InnerProto = protoWG
	}
	// WARP 链式协议已由外层承载内层，不允许再残留第三层出口意图。
	// 这同时清洗旧版本可能写入的“GOOL + OpenVPN/Psiphon”不一致设置；
	// 订阅模式的前置节点不是 WARP proto，继续允许叠加出口。
	if s.ConnMode != "subscription" && protoChained(s.Proto) {
		s.Psiphon = false
		s.OpenVPN = false
	}
	if s.CaptureMode == "" {
		if s.Tun != nil && *s.Tun {
			s.CaptureMode = captureTun
		} else {
			s.CaptureMode = captureProxy
		}
	}
	switch s.CaptureMode {
	case captureProxy, captureTun:
	default:
		s.CaptureMode = captureProxy
	}
	if s.IPFamily == "" {
		if s.IPv6 != nil && *s.IPv6 {
			s.IPFamily = famV6
		} else {
			s.IPFamily = famV4
		}
	}
	switch s.IPFamily {
	case famV4, famV6, famBoth:
	default:
		s.IPFamily = famV4
	}
	// A nested tunnel's inner MTU (1220) is below IPv6's 1280-byte minimum, so
	// those protocols cannot carry v6 at all. Clamp rather than render a
	// config whose v6 half silently blackholes. Subscription mode has no WARP
	// tunnel: the imported node decides what it carries, so the proto gate
	// does not apply there.
	if s.ConnMode != "subscription" && !protoV6Capable(s.Proto) {
		s.IPFamily = famV4
	}
	// OpenVPN is IPv4-only end to end: VPN Gate hands out v4 relays and mihomo's
	// openvpn outbound carries no v6 half. Psiphon's exit is likewise v4 in
	// practice and unverified for v6, so both stacked exits lock the family.
	// The two exits also replace the same thing, so a file with both on is
	// resolved to the newer switch.
	if s.OpenVPN {
		s.Psiphon = false
	}
	if s.OpenVPN || s.Psiphon {
		s.IPFamily = famV4
	}
	s.Pin = strings.TrimSpace(s.Pin)
	if s.Pin != "" && s.IPFamily != famBoth {
		v6 := endpointIsV6(s.Pin)
		if (s.IPFamily == famV4 && v6) || (s.IPFamily == famV6 && !v6) {
			s.Pin = ""
		}
	}
	s.Tun, s.SystemProxy, s.IPv6 = nil, nil, nil
	switch s.ProxyMode {
	case modeBypass, modeBlacklist, modeGlobal, modeDirect, modeCustom:
	case legacyModeRule:
		// "rule" was the old on-disk name for 自定义. The user chose it, so it
		// stays 自定义 — only an unknown or empty value falls back to the
		// shipped default.
		s.ProxyMode = modeCustom
	default:
		s.ProxyMode = modeGlobal
	}
	// Internalized choices: the settings page no longer exposes these, so the
	// shipped defaults are forced on every load and save. A hand-edited file
	// cannot re-enable a knob the UI can no longer show or explain.
	s.APIPort = core.DefaultAPIPort
	s.MTU = 0
	s.TimeoutSec = 2
	s.Rescan = false
	s.AutoRepair = true
	s.DNSCustom = ""
	s.DNSOff = false
	s.DNSLeak = true

	// LAN credentials: a colon is the user/password separator inside mihomo's
	// single "user:pass" entry, so it cannot appear in either half; both are
	// trimmed so a stray space in the dialog does not silently change the
	// password. A half-filled pair is kept in the file (the user is midway
	// through filling it in) but apply() only renders a complete one.
	s.LanUser = strings.TrimSpace(strings.ReplaceAll(s.LanUser, ":", ""))
	s.LanPass = strings.TrimSpace(strings.ReplaceAll(s.LanPass, ":", ""))
	if s.MixedPort < 1 || s.MixedPort > 65535 {
		s.MixedPort = core.DefaultMixedPort
	}
	if s.APIPort == s.MixedPort {
		s.APIPort = s.MixedPort + 1
	}
	// Performance tuning: clamp to the known spellings so a hand-edited file
	// cannot render a transport the core rejects. Empty keeps the defaults.
	s.EndpointRank = normalizeRank(s.EndpointRank)
	s.IPStack = normalizeStack(s.IPStack)
	s.Congestion = normalizeCC(s.Congestion)
	// The egress region is an ISO alpha-2 hint or empty for automatic.
	s.PsiphonRegion = strings.ToUpper(strings.TrimSpace(s.PsiphonRegion))
	if len(s.PsiphonRegion) != 2 {
		s.PsiphonRegion = ""
	}
	s.OpenVPNRegion = strings.ToUpper(strings.TrimSpace(s.OpenVPNRegion))
	if len(s.OpenVPNRegion) != 2 {
		s.OpenVPNRegion = ""
	}
	s.OpenVPNNode = strings.TrimSpace(s.OpenVPNNode)
	// 旧 UDP 实验键只作为迁移输入，规范化后不再持久化。
	s.OpenVPNExperimentalUDP = false
	// 旧版远程控制字段只作为迁移输入读取，立即清空，确保下一代 settings 不
	// 再携带看似仍有远程停用能力的身份信息。
	s.ControlCode = ""
	out := s.Starred[:0]
	for _, e := range s.Starred {
		if e = strings.TrimSpace(e); e != "" {
			out = append(out, e)
		}
	}
	s.Starred = out

	if s.StartupNoticeCount < 0 || s.StartupNoticeCount >= 10 {
		s.StartupNoticeCount = 0
	}
	if s.SchemaVersion < settingsSchemaVersion {
		s.SchemaVersion = settingsSchemaVersion
	}

}

// domainDirectList / domainProxyList are the two domain suffix lists.
func (s clientSettings) domainDirectList() []string { return fieldList(s.DomainDirect) }
func (s clientSettings) domainProxyList() []string  { return fieldList(s.DomainProxy) }

// subSourceByID returns the managed subscription with this id, or nil. The
// pointer addresses the live slice element so callers may edit it in place.
func (s *clientSettings) subSourceByID(id string) *SubSource {
	if id == "" {
		return nil
	}
	for i := range s.SubSources {
		if s.SubSources[i].ID == id {
			return &s.SubSources[i]
		}
	}
	return nil
}

// nodesOfSub counts the imported nodes belonging to one subscription.
func (s *clientSettings) nodesOfSub(id string) int {
	n := 0
	for i := range s.CustomProxies {
		if s.CustomProxies[i].SubID == id {
			n++
		}
	}
	return n
}

// fieldList splits a comma/semicolon/whitespace separated list, de-duplicated.
func fieldList(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r' || r == '\t' || r == ' '
	})
	seen := make(map[string]bool, len(fields))
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		key := strings.ToLower(f)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, f)
	}
	return out
}

// starred reports whether an endpoint is a favourite.
func (s clientSettings) starred(endpoint string) bool {
	for _, e := range s.Starred {
		if e == endpoint {
			return true
		}
	}
	return false
}

// toggleStar adds or removes an endpoint from the favourites, returning the new
// list. Sorted on write so the file stays diff-friendly.
func toggleStar(list []string, endpoint string) []string {
	out := make([]string, 0, len(list)+1)
	found := false
	for _, e := range list {
		if e == endpoint {
			found = true
			continue
		}
		out = append(out, e)
	}
	if !found {
		out = append(out, endpoint)
	}
	sortStrings(out)
	return out
}

func sortStrings(v []string) {
	for i := 1; i < len(v); i++ {
		for j := i; j > 0 && v[j] < v[j-1]; j-- {
			v[j], v[j-1] = v[j-1], v[j]
		}
	}
}

// apply folds the preference file into the options a connect will run with.
// Session choices (proto, rescan, psiphon, pinned endpoint, protocol pair)
// stay the caller's: they describe this connect, not the preference file.
func (s clientSettings) apply(o *options) {
	if s.MixedPort > 0 {
		o.mixedPort = s.MixedPort
	}
	if s.APIPort > 0 {
		o.apiPort = s.APIPort
	}
	// LAN sharing has three states, and the middle one used to be a hole.
	//
	//   - both fields empty  → open proxy, which the settings page states
	//     outright ("留空表示不验证，局域网内任何人都能用"). The user chose it.
	//   - exactly one filled → the user clearly meant to require a password.
	//     Rendering an OPEN proxy here is the opposite of what they asked for,
	//     and it is silent: the hint says the pair "won't take effect", which
	//     reads as "LAN sharing is off" rather than "your proxy is unauthenticated".
	//     Treat it as off so a half-typed password can never publish the tunnel.
	//   - both filled        → authenticated, as configured.
	halfFilled := (s.LanUser == "") != (s.LanPass == "")
	o.allowLan = s.AllowLan && !halfFilled
	if s.AllowLan && s.LanUser != "" && s.LanPass != "" {
		o.lanAuth = s.LanUser + ":" + s.LanPass
	}
	o.family = s.IPFamily
	// The scan cache and the endpoint pools are keyed by a single family; a
	// dual-stack tunnel still scans v4 endpoints (it carries both either way).
	o.ipv6 = s.IPFamily == famV6
	o.mtu = s.MTU
	if s.TimeoutSec > 0 {
		o.timeoutSec = s.TimeoutSec
	}
	o.dns = strings.TrimSpace(s.DNSCustom)
	o.noDNS = s.DNSOff
	o.dnsLeak = s.DNSLeak && !s.DNSOff
	// Capture mode, not the old proxy switch: TUN also leaves WinINET alone.
	o.tunMode = s.CaptureMode == captureTun
	o.noProxy = s.CaptureMode != captureProxy
	o.proxyMode = s.ProxyMode
	o.domainDirect = s.domainDirectList()
	o.domainProxy = s.domainProxyList()
	o.noGuard = !s.AutoRepair
	o.endpointRank = normalizeRank(s.EndpointRank)
	o.ipStack = normalizeStack(s.IPStack)
	o.congestion = normalizeCC(s.Congestion)
	overrideTuningFromEnv(o)
	o.psiphonRegion = s.PsiphonRegion
	o.openvpnRegion = s.OpenVPNRegion
	o.openvpnNodePin = s.OpenVPNNode
	o.openvpnAllowUDP = s.OpenVPNUDPOnly
	// Mode B: imported Clash proxies become the base outbound. Leaving these
	// empty in mode A is exactly the previous behaviour.
	o.connMode = s.ConnMode
	o.customProxies = s.CustomProxies
	o.activeProxy = s.ActiveProxy
	if s.ConnMode == "subscription" && s.SubAutoSelect {
		if best := bestMeasuredProxy(s.CustomProxies); best != "" {
			o.activeProxy = best
		}
	}
}
