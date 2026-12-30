package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/xhwarp/warp-client/internal/cache"
	"github.com/xhwarp/warp-client/internal/core"
)

// connectStage, when set by the native GUI, receives human-readable progress
// lines at each step of the connect pipeline. The CLI path never sets it, so
// its behaviour is unchanged.
var connectStage func(string)

func stageMsg(s string) {
	if connectStage != nil {
		connectStage(s)
	}
	// Also to the log. The GUI panel is in-memory, and the CLI installs no stage
	// sink at all, so every branch decision taken while connecting — which relay
	// was tried, why it was dropped, whether a pin was honoured — used to exist
	// only for the duration of one screen. The GUI redirects the log to
	// xehn.log, which is the file a "connect failed" report arrives with; a
	// headless run needs the same trace on stderr.
	log.Printf("[stage] %s", s)
}

// newTunDeviceName returns the Windows adapter name for a TUN session.
//
// The name matters because sing-tun derives the wintun device GUID from it with
// MD5: reusing a name after a crash collides with the phantom device node that
// crash left in HKLM\...\Enum\SWD\WINTUN, and WintunCreateAdapter then fails
// with 0xC0000035 while WintunOpenAdapter cannot open a device that is not
// present.
//
// Minting a fresh random name per connect dodged that collision at the cost of
// creating a brand new device every session — and because nothing ever opens
// the abandoned one again, one crash permanently added one 本地连接 N to the
// user's Network Connections. That is how a user ended up with eighteen.
//
// So: prefer a stable name, and fall back to a fresh one only when the device
// is actually stuck. With a stable name there is one adapter per machine,
// reused every session, which is also what makes the startup sweep able to
// adopt and remove it instead of leaving it behind.
func newTunDeviceName() string {
	return tunDeviceName
}

// tunDeviceName is the adapter name every session tries first. Fixed, so it
// maps to a single wintun device that gets reused rather than accumulating.
const tunDeviceName = "XEHN"

// freshTunDeviceName mints an unused XEHN-xxxxxx name. Used only as the retry
// after the stable name turned out to be blocked by a phantom device we could
// not remove — never as the default, because a new name here means a new
// permanent adapter.
func freshTunDeviceName() string {
	var b [3]byte
	if _, err := rand.Read(b[:]); err == nil {
		return fmt.Sprintf("XEHN-%x", b)
	}
	return fmt.Sprintf("XEHN-%x", uint32(time.Now().UnixNano()))
}

const (
	// connectMaxAttempts caps how many cached endpoints one connect tries in
	// best-first order before falling back to a fresh scan. Five, because on
	// DPI-torn networks the vanilla-WG pool loses endpoints to mid-stream
	// teardown faster than the scan retires them.
	connectMaxAttempts = 5
	// connectEarlyStop is how many durable endpoints the connect-path scan
	// verifies before it stops: enough for the ranking to pick a good one,
	// without paying a full handshake for every candidate the user is not
	// waiting on.
	connectEarlyStop = 4
	// psiphonTunnelWait bounds how long a Psiphon sidecar gets to reach a
	// server through a given underlay. 75s was measured on filtered networks
	// but with 5 serial candidates it turned a dead underlay into a
	// multi-minute connect; a healthy underlay is established in well under
	// 30s, and the health guard still repairs a genuinely slow one later.
	psiphonTunnelWait = 30 * time.Second
	// psiphonSocksWait: the local SOCKS listener binds in under a second. 60s
	// only made a dead sidecar look alive for a whole minute.
	psiphonSocksWait = 12 * time.Second
	// underlayProbeTimeout: how long the Psiphon underlay gets to prove itself.
	// The first SOCKS dial also triggers the AWG/WG handshake, and a cold
	// tunnel can take several seconds; a single 5s attempt treated a healthy
	// but cold endpoint as dead and rotated through all five. The probe retries
	// inside this window, so a real dead endpoint still costs seconds, not a
	// whole Psiphon wait.
	underlayProbeTimeout = 15 * time.Second
	// verifyRetryDelay spaces the two tunnel probes: the first request races
	// the WG handshake (whose trigger packet is dropped), so one retry absorbs
	// a healthy-but-slow endpoint.
	verifyRetryDelay = 2 * time.Second
	// openvpnMaxAttempts caps base-endpoint × relay combinations in one connect.
	// A VPN Gate relay that cannot handshake is common; the candidates arrive
	// already ordered (residential block first, then the datacenter fleet), so
	// four attempts give the failover chain room without turning one connect
	// into a multi-minute walk through dead nodes. It was six, which at 32s a
	// relay is the 3-minute connect users reported.
	openvpnMaxAttempts = 4
	// openvpnWarmupWindow is how long one relay gets to complete its OpenVPN
	// handshake. mihomo detaches the handshake from the inbound dial (see
	// openvpnHandshakeTimeout), so the outbound itself is the thing being
	// waited on; the window follows that ceiling automatically.
	openvpnWarmupWindow = time.Duration(openvpnHandshakeTimeout+2) * time.Second
	// openvpnProvenWarmupWindow is the window used once the path is known to
	// work — some candidate in this run either completed a handshake or was
	// rejected by the relay (AUTH_FAILED), which proves the carrier reaches the
	// relay's TLS layer and the relay itself answers.
	//
	// Measured 2026-12-10: successful handshakes took 2-5s and AUTH_FAILED came
	// back in 3-4s, while two silent relays burned 31s and 32s each — 64 of an
	// 84-second connect. After one relay has answered, a second one that says
	// nothing for 14 seconds is dead, not slow, and waiting 32 more seconds per
	// candidate only makes a failed relay look like a slow connect.
	openvpnProvenWarmupWindow = 14 * time.Second
	// openvpnWarmupProbeTimeout bounds ONE /proxies/delay call. It is the whole
	// handshake budget, not a per-request slice: the delay endpoint runs the
	// outbound's own dial, so giving it the full ceiling is what lets a relay
	// that needs 20-28s actually finish. The old code capped each request at 12s
	// through an inbound that had already given up at 5s, so nothing could link.
	openvpnWarmupProbeTimeout = time.Duration(openvpnHandshakeTimeout) * time.Second
	// openvpnSpeedProbeBytes / openvpnSpeedProbeTimeout bound the verification
	// transfer for an OpenVPN exit. The byte figure is a request cap now, not a
	// target: the read ends on the steady-state window, so the same transfer
	// both proves the relay carries traffic and measures it under the caliber
	// every other speed number in this program uses.
	//
	// It used to be 256 KiB "larger than the generic gate", on the theory that
	// more bytes beat slow start. It does not — 256 KiB is 20ms at 100 Mbit/s.
	// A public VPNGate relay needs a long TLS/HTTP first byte, which is why the
	// timeout stays generous; sampleSteady starts its warmup clock at the first
	// byte, so waiting for headers costs time but never fakes a slow reading.
	openvpnSpeedProbeBytes   = connectCapBytes
	openvpnSpeedProbeTimeout = 20 * time.Second
	// openvpnMinBps is the usable-speed floor. Relays below it make every page
	// crawl; the connect loop rotates past up to openvpnSpeedRetries of them,
	// then keeps the next working relay anyway because slow beats nothing.
	// The floor sits far above the generic gate's ~11 KB/s, which this relay
	// class was passing while delivering ~14 KB/s.
	openvpnMinBps       = 150 * 1024
	openvpnSpeedRetries = 2
	// warpMinBps is the downlink floor for a plain WARP/MASQUE session. The
	// picker ranks cached endpoints by ping only, so a handshake that passes
	// at a few tens of KB/s would otherwise be reported as "connected".
	// Below this the connect loop rotates to the next endpoint at most once.
	warpMinBps       = 256 * 1024
	warpSpeedRetries = 2
	// The verification transfer is only a request cap, so TCP slow start no
	// longer decides the reading — sampleSteady drops it. Re-measure once with
	// a fresh transfer before declaring the endpoint unusable: one bad draw
	// should not rotate a working endpoint.
	warpConfirmBytes   = connectCapBytes
	warpConfirmTimeout = 15 * time.Second
	// masqueColdProbeTimeout raises the per-source ceiling for the FIRST
	// data-plane probe of a MASQUE session. Unlike WireGuard, whose handshake
	// happens during WaitReady, mihomo dials CONNECT-IP lazily on the first
	// request through the outbound, and that exchange is what the probe then
	// races. Measured on this line against 162.159.198.1/2 (LAX, 279-333ms):
	// first request 2.58-4.13s on a good run and 7.18s on a bad one, second
	// request 0.71-3.04s. probeTimeout is 5s, so a cold but perfectly healthy
	// endpoint times out — and cancelling that request aborts the very dial it
	// was waiting for, so the 2s retry restarts the exchange from zero and
	// times out again. That is how four working MASQUE candidates produced
	// three "数据面验证失败" lines and a 90-second connect instead of one
	// 5-second one. 9s clears the worst healthy draw measured (7.18s) without
	// paying 12s per dead candidate.
	masqueColdProbeTimeout = 9 * time.Second
	// masqueColdProbeBudget is the whole-probe counterpart: it must leave room
	// for one slow source plus a second opinion, or the per-source ceiling just
	// gets clipped by the budget and changes nothing.
	masqueColdProbeBudget = 12 * time.Second
	// tunAdapterReadyWait 要覆盖 mihomo/Wintun 在旧适配器尚未释放时的内部
	// 重试窗口。现场日志中冲突约 15 秒后自行恢复；20 秒留出创建默认路由
	// 与接口进入 Up 状态的余量。核心 REST 就绪不等于宿主机 TUN 已可用。
	tunAdapterReadyWait = 20 * time.Second
	tunAdapterPoll      = 250 * time.Millisecond
)

// waitForTunReady 反复执行只读就绪探针，直到接口 Up 且默认路由已指向它。
// verify 与轮询间隔可注入，便于纯逻辑测试；调用方负责设置总超时和取消。
func waitForTunReady(ctx context.Context, interval time.Duration, verify func() error) error {
	if interval <= 0 {
		interval = tunAdapterPoll
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var lastErr error
	for {
		lastErr = verify()
		if lastErr == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w（最后一次探测：%w）", ctx.Err(), lastErr)
		case <-ticker.C:
		}
	}
}

// waitForRunningTunAdapter 把生产只读探针接入等待器，不修改适配器或路由。
func waitForRunningTunAdapter(ctx context.Context, name string) error {
	return waitForTunReady(ctx, tunAdapterPoll, func() error {
		return verifyRunningTunAdapter(name)
	})
}

// slowRelayError marks a relay that passed every data-plane check but measured
// below the usable-speed floor. The connect loop rotates past it without
// blacklisting it (the relay works, so a later connect may still use it when
// nothing faster is left), and the speed memory keeps it out of the front.
type slowRelayError struct{ bps int64 }

func (e *slowRelayError) Error() string {
	return fmt.Sprintf("出口实测速度过慢（≈%d KB/s，低于 %d KB/s）", e.bps/1024, openvpnMinBps/1024)
}

// openvpnSlowFallback 保存已完整通过数据面、只因速度低于门槛而暂未采用
// 的候选。所有更快候选失败后，它会按原基础端点/节点复验一次并接受慢连接。
type openvpnSlowFallback struct {
	ce   cachedEndpoint
	node vpnGateNode
	bps  int64
}

// pickOpenVPNSlowFallback 在多个已验证可用的慢候选中保留速度最高者。
// 它只做纯选择，不触碰核心或宿主网络，便于回归测试兜底策略。
func pickOpenVPNSlowFallback(cur *openvpnSlowFallback, ce cachedEndpoint, node vpnGateNode, bps int64) *openvpnSlowFallback {
	if cur == nil || bps > cur.bps {
		return &openvpnSlowFallback{ce: ce, node: node, bps: bps}
	}
	return cur
}

// openvpnFallbackWarmupBudget 是最后兜底复验的握手预算。它不是“已证明路径
// 的后续候选”，失败后已没有下一组可换，必须使用完整窗口吸收节点抖动。
func openvpnFallbackWarmupBudget() time.Duration {
	return openvpnWarmupWindow
}

// authRejectError marks a relay that answered the OpenVPN handshake with
// AUTH_FAILED. The rejection is definitive (a retry never succeeds) and it
// proves the base endpoint forwarded the handshake, so the connect loop drops
// this relay on every base at once — no base self-check, no repeat attempts.
type authRejectError struct{ reason string }

func (e *authRejectError) Error() string {
	return fmt.Sprintf("OpenVPN 出口认证被拒绝（%s），立即换节点", e.reason)
}

// openvpnPostHandshakeError 标记“OpenVPN 预热握手已经真实成功，但随后
// HTTPS/吞吐数据面验证失败”。它不等于节点完全可用，却足以证明当前底座
// 到中继的 OpenVPN 路径有应答；外层候选循环据此对后续底座启用较短握手
// 窗口，同时仍继续尝试其余底座，不能像 TCP 端口探测那样提前停止。
type openvpnPostHandshakeError struct{ err error }

func (e *openvpnPostHandshakeError) Error() string { return e.err.Error() }
func (e *openvpnPostHandshakeError) Unwrap() error { return e.err }

// openvpnFailureProvesHandshake 判断错误是否携带真实 OpenVPN 握手证据。
// 使用 errors.As 兼容 %w 包装，普通超时、本地核心错误和 TCP 端口探测结果
// 均不会满足该条件。
func openvpnFailureProvesHandshake(err error) bool {
	var target *openvpnPostHandshakeError
	return errors.As(err, &target)
}

// slowWarpError marks a WARP/MASQUE endpoint that passed every data-plane
// check but measured below the usable downlink floor. The endpoint works, so
// it must NOT be marked dead: the connect loop simply tries another one.
type slowWarpError struct{ bps int64 }

func (e *slowWarpError) Error() string {
	return fmt.Sprintf("端点下行实测过慢（≈%d KB/s，低于 %d KB/s）", e.bps/1024, warpMinBps/1024)
}

// proxyHelperAllowed gates the UAC elevation fallback: only the windowsgui
// build (double-clicked GUI) may relaunch itself elevated — a console binary
// would flash a terminal window — and only a process that is not elevated
// already (an elevated one never sees the block).
func proxyHelperAllowed() bool {
	return windowsGUIBuild == "1" && !core.IsElevated()
}

// connect: register (if needed) → scan (cached) → pick best → render config →
// start mihomo core → verify the tunnel really passes traffic → set system
// proxy → report the exit IP/latency/country. A dark tunnel (dead or
// rate-silenced endpoint) is rotated out, never reported as success: it is
// exactly the state where the proxy is "connected" but every page times out.
// The system proxy is only touched AFTER the data plane is verified, so the
// host is never pointed at a tunnel that does not pass traffic.
func runConnectCmd(ctx context.Context, opts options) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !opts.hostChecked {
		if err := ensureHostOnline(ctx); err != nil {
			return err
		}
		opts.hostChecked = true
	}
	err := runConnectInner(ctx, opts)
	// The steps below report their own errors, and a step that dies because the
	// context was cancelled usually wraps that into "registration failed: ...".
	// The caller has to tell "the user cancelled" from "this failed", so the
	// cancellation wins whenever it is the real reason.
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func runConnectInner(ctx context.Context, opts options) error {
	// 递归重扫会把 opts.proto 改成承运协议；sessionProto 只在首次进入时
	// 从用户选择写入，之后跨递归保留，确保状态与日志仍记录真实会话类型。
	if opts.sessionProto == "" {
		opts.sessionProto = opts.proto
	}
	// Only a user-initiated connect applies the downlink floor. A health
	// repair calls startAndVerify directly and must never refuse a working
	// tunnel just because the network is slow at that moment.
	opts.speedGate = true
	if opts.mixedPort == 0 {
		opts.mixedPort = core.DefaultMixedPort
	}
	if opts.apiPort == 0 {
		opts.apiPort = core.DefaultAPIPort
	}
	// The core binds fixed ports; another Clash-family client on this machine
	// holds 7890 and every candidate then dies after the bind wait, which reads
	// as "all relays failed". Resolve once, before any mode branches, so the
	// system proxy, the probes and state.json all agree on the same ports.
	resolveCorePorts(&opts)
	// LAN sharing listens on 0.0.0.0, and Windows prompts for any non-loopback
	// listener unless a firewall rule already covers it. That prompt is the
	// "mihomo asks for network permission" report, and a user who dismisses it
	// leaves allow-lan enabled but unreachable. Adding the rule first means the
	// core never triggers the prompt, and the port actually answers from the LAN.
	if opts.allowLan {
		if err := core.EnsureLanFirewall(opts.mixedPort, coreBinaryPath(opts)); err != nil {
			stageMsg("局域网共享：未能自动放行端口 " + itoa(int64(opts.mixedPort)) + "（" + err.Error() + "）；若其它设备连不上，请手动允许 mihomo.exe 通过防火墙")
		} else {
			stageMsg("局域网共享：端口 " + itoa(int64(opts.mixedPort)) + " 已放行（专用/域网络）")
		}
	}
	// TUN needs an elevated process to create the adapter and edit routes. Fail
	// here, before any account/scan work, so the user sees the real reason
	// instead of a core that dies at startup with a driver error.
	if opts.tunMode && !core.IsElevated() {
		return fmt.Errorf("TUN 模式需要管理员权限：请以管理员身份重新运行本程序")
	}
	// Mode B: an imported Clash node is the first hop and WARP plays no part.
	// This has to branch before the account/scan work below — a subscription
	// connect that registered a WARP device and swept the endpoint space was
	// both a 1-2 minute detour and a lie about "订阅模式不使用 WARP".
	if opts.subURL != "" {
		if err := applySubscriptionURL(ctx, &opts); err != nil {
			return err
		}
	}
	if opts.connMode == "subscription" {
		return runConnectSubscription(ctx, opts)
	}
	// V2 OpenVPN exit: same two-axis shape as Psiphon (base protocol carries the
	// exit's dials), but the exit is mihomo's native openvpn outbound instead of
	// an external SOCKS sidecar, so it has its own node pool and verification.
	if opts.openvpnMode {
		return runConnectOpenVPN(ctx, opts)
	}
	// V1 Psiphon exit: Psiphon is an independent localhost SOCKS5 egress, not a
	// WARP transport. It has its own connect pipeline (no account, no scan, no
	// endpoint manager) and does not touch the WARP lifecycle below.
	if opts.psiphonMode {
		return runConnectPsiphon(ctx, opts)
	}
	// outer is a package global the nested scan sets; a long-lived GUI process
	// must not inherit a stale chain from an earlier run.
	if opts.through == "" {
		outer = nil
	}

	// The account globals (warpPrivateKey, masqueAcct, outerAcct) feed every
	// config render below. The warm-cache path never enters doScan, so the
	// account must be loaded-and-applied here: without it a cached connect
	// silently renders the hardcoded default device instead of the registered
	// one (and MASQUE/chain connects fail their account checks outright).
	if err := ensureAccount(ctx, opts); err != nil {
		return fmt.Errorf("account: %w", err)
	}

	// 后续阶段日志始终使用用户最初选择的协议名。
	userProto := opts.sessionProto
	// MASQUE H3 ports on the same Anycast IP show identical ping while per-port
	// QoS differs by an order of magnitude; auto-enable speed ranking unless the
	// environment explicitly forced ping-only selection.
	if userProto == protoMASQUE && opts.through == "" && !strings.EqualFold(strings.TrimSpace(os.Getenv("WARP_ENDPOINT_RANK")), rankPing) {
		opts.endpointRank = rankSpeed
	}
	label := protoLabel(userProto)
	stageMsg(fmt.Sprintf("[%s] 开始连接…", label))
	// The user is waiting on this connect and needs one endpoint, so stop the
	// scan once a few are verified (the ranking still has room to pick a good
	// one). A plain `scan` leaves this at 0 and measures everything.
	if opts.earlyStop == 0 {
		opts.earlyStop = connectEarlyStop
	}

	// 首次连接与健康修复共用同一套拓扑解析：GOOL 保留外层/内层 wg/awg
	// 配对，MASQUE in MASQUE 固定两层 masque；解析后 opts.proto 才是承运协议。
	if err := resolveChainOptions(ctx, &opts, label); err != nil {
		return err
	}

	// A cold cache means the scan step registers a WARP account and sweeps
	// the whole endpoint space — minutes, not seconds. Tell the user before
	// the silence so the click does not look dead.
	if opts.scanNow {
		stageMsg(fmt.Sprintf("[%s] 重新扫描端点，约 1-2 分钟，请稍候…", label))
	} else if _, ok := cachedScanFor(scanIdentityForOptions(opts, scanFamilyV6())); !ok {
		stageMsg(fmt.Sprintf("[%s] 首次使用：注册账号并扫描端点，约 1-2 分钟，请稍候…", label))
	}
	stageMsg(fmt.Sprintf("[%s] 扫描 WARP 端点…", label))
	results, run, err := runCachedScan(ctx, opts)
	if err != nil {
		return fmt.Errorf("scan failed: %w", err)
	}

	// 首次扫描会释放进程内外层 netstack；配置渲染仍需外层端点、协议与账号
	// 引用。统一重建轻量外层描述，后续健康修复也复用同一保证。
	if err := ensureOuterForRender(opts); err != nil {
		return err
	}

	// -pick pins one endpoint; otherwise the working set is tried in cached
	// (best-first) order until one passes live tunnel verification.
	var cands []cachedEndpoint
	if opts.pick != "" {
		best, ok := pickForced(results, opts.pick)
		if !ok {
			return fmt.Errorf("endpoint %q not in the cached scan (is -proto correct? try --scan-now)", opts.pick)
		}
		cands = []cachedEndpoint{best}
	} else {
		for _, ce := range results {
			if ce.Working && ce.Endpoint != "" {
				cands = append(cands, ce)
			}
		}
		if len(cands) > connectMaxAttempts {
			cands = cands[:connectMaxAttempts]
		}
		if len(cands) == 0 {
			// 扫描/缓存已明确给出零个可用端点时立即结束，不再自动重扫。
			// 反复扫描既浪费等待时间，也会掩盖“该协议没有资源”的结果。
			return fmt.Errorf("%w: no working endpoint found", errNoEndpointResource)
		}
	}
	stageMsg(fmt.Sprintf("[%s] 可用端点 %d 个，首选 %s (%s %s)",
		label, len(cands), cands[0].Endpoint, cands[0].Country, cands[0].Colo))
	fmt.Fprintln(os.Stderr, errPal.ok(fmt.Sprintf("best endpoint: %s (%s) → %s %s",
		cands[0].Endpoint, label, cands[0].Country, cands[0].Colo)))

	// Two hops need two edges. If the outer hop landed on the same endpoint the
	// inner one is about to use, the "second exit" would be one tunnel talking
	// to itself, so move the outer to the next working endpoint.
	if outer != nil && outer.run.isMASQUE() && strings.EqualFold(outer.endpoint, cands[0].Endpoint) {
		for _, ce := range results {
			if ce.Working && ce.Endpoint != "" && !strings.EqualFold(ce.Endpoint, cands[0].Endpoint) {
				stageMsg(fmt.Sprintf("[%s] 外层换一个边缘：%s", label, ce.Endpoint))
				outer.endpoint = ce.Endpoint
				break
			}
		}
	}
	if outer != nil && outer.run.isMASQUE() {
		stageMsg(fmt.Sprintf("[%s] 外层 %s → 内层 %s", label, outer.endpoint, cands[0].Endpoint))
	}

	cDir, err := coreDir()
	if err != nil {
		return err
	}
	stageMsg(fmt.Sprintf("[%s] 准备 Clash 核心…", label))
	// A read-only install falls back to %APPDATA% for writable data. Restore
	// the core/geodata shipped next to the exe before probing for them, or the
	// first launch would try (and often fail) to download a 60 MB core.
	syncBundledResources(cDir)
	bin, err := core.EnsureBinary(cDir, opts.corePath)
	if err != nil {
		return fmt.Errorf("Clash 核心不可用（应位于 %s）：%w；请放入 mihomo.exe 或用底栏「核心」按钮下载", core.CoreInDir(cDir), err)
	}
	// Capability gate: never render a protocol the running core cannot parse.
	// Each probe feeds the real binary a minimal config of exactly the shape
	// connect renders and asks `mihomo -t`; anything less than a clean pass
	// means "upgrade the core" — the honest answer up front instead of an
	// unknown-field error after the config is written.
	gates := []string{userProto}
	if opts.through != "" {
		gates = append(gates, opts.innerProto)
	}
	if userProto == protoWWarp {
		gates = append(gates, opts.outerProto)
	}
	for _, p := range gates {
		if !protoSupportedBy(bin, cDir, p) {
			return fmt.Errorf("当前 Core 不支持 %s 协议配置，请升级 Core（Mihomo 官方最新版）", protoLabel(p))
		}
	}
	stageMsg(fmt.Sprintf("[%s] Clash 核心就绪，协议配置校验通过", label))
	// A client that died without disconnecting (crash, Task Manager, security
	// software) leaves its core running; that core holds the mixed and API
	// ports, and every endpoint of this connect then fails with "port still in
	// use" no matter how good it is. state.json remembers one PID and is not
	// even written when the crash comes first, so sweep by binary path.
	if n := core.KillStaleCores(bin); n > 0 {
		stageMsg(fmt.Sprintf("[%s] 清理了 %d 个残留内核进程", label, n))
	}
	// A previous core can outlive its client (crash, kill -9 of the GUI): it
	// keeps the mixed/api ports bound and the new core fails to serve. Reap
	// any recorded PID before spawning our own — KillByPID verifies the image
	// path, so a recycled PID never takes out an unrelated process.
	if st, err := loadState(); err == nil && st.CorePID > 0 {
		// A live prior connect also left the system proxy pointing at itself.
		// Restore the pre-connect baseline now, so the snapshot this connect
		// takes captures the user's real proxy state instead of our leftovers.
		if st.Connected && !st.TUN && len(st.ProxySnap) > 0 {
			var snap core.ProxySnapshot
			if json.Unmarshal(st.ProxySnap, &snap) == nil {
				_ = core.UnsetSystemProxy(&snap)
			}
		}
		if kerr := core.KillByPID(st.CorePID, bin); kerr == nil {
			fmt.Fprintln(os.Stderr, errPal.warn(fmt.Sprintf("killed stale core (pid %d)", st.CorePID)))
		}
	}

	var lastErr error
	slowWarpRejects := 0
	for i, ce := range cands {
		if i > 0 {
			stageMsg(fmt.Sprintf("[%s] 端点 %s 隧道不通，换下一个…", label, cands[i-1].Endpoint))
		}
		stageMsg(fmt.Sprintf("[%s] 连接 %s（第 %d/%d 个）…", label, ce.Endpoint, i+1, len(cands)))
		state, serr := startAndVerify(ctx, opts, ce, run, bin, cDir, label, nil)
		if serr == nil {
			if err := saveState(state); err != nil {
				fmt.Fprintln(os.Stderr, errPal.warn("state not persisted: "+err.Error()))
			}
			stageMsg(fmt.Sprintf("[%s] 连接成功", label))
			fmt.Fprintln(os.Stderr, errPal.ok(state.statusLine()))
			if state.ProxyWarn != "" {
				fmt.Fprintln(os.Stderr, errPal.warn("系统代理设置被拦截: "+state.ProxyWarn))
				fmt.Fprintln(os.Stderr, errPal.warn(fmt.Sprintf("请手动把系统/浏览器代理指向 127.0.0.1:%d，或将本程序加入安全软件白名单后重连", opts.mixedPort)))
			}
			// Reaching here with tunMode means the core was already elevated
			// (the gate at the top of every entry point refuses otherwise), so
			// there is nothing to warn about.
			// A CLI connect returns while its core keeps serving, so no process
			// of ours is left to notice the moment the endpoint stops passing
			// traffic - the "connected, nothing loads" state this whole file
			// exists to prevent. Whichever frontend started it, the session
			// gets one watcher; ensureSessionGuard is idempotent, and the GUI
			// takes ownership of its own sessions from its status loop.
			// The settings page's "auto repair" switch is the one way out: with
			// it off the session simply is not watched.
			if !opts.noGuard {
				ensureSessionGuard(state)
			}
			return nil
		}
		lastErr = serr
		// A cancelled attempt stops here: marking the endpoint dead or trying
		// the next one would keep a session the user already abandoned alive,
		// and the retry loop could still end up reporting success.
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// A slow-but-working endpoint is not dead. Keep it in the cache and
		// spend the next attempt on a different one; after the retry budget
		// is used, accept the next working tunnel whatever its speed.
		var slowWarp *slowWarpError
		if errors.As(serr, &slowWarp) {
			slowWarpRejects++
			if slowWarpRejects > warpSpeedRetries {
				opts.acceptSlowWarp = true
				stageMsg(fmt.Sprintf("[%s] 连续 %d 个端点偏慢，后续保留当前连接", label, slowWarpRejects))
			}
			continue
		}
		fmt.Fprintln(os.Stderr, errPal.warn(fmt.Sprintf("endpoint %s: %v", ce.Endpoint, serr)))
		markEndpointDead(opts, ce)
		stageMsg(fmt.Sprintf("[%s] 端点 %s 已标记为 failed", label, ce.Endpoint))
	}

	// Every cached candidate failed: the cache is stale as a whole, not just
	// one endpoint. A fresh scan heals it for this connect and every later one.
	if opts.pick == "" && !opts.scanNow {
		stageMsg(fmt.Sprintf("[%s] 缓存端点全部失活，重新扫描端点，约 1-2 分钟…", label))
		opts.scanNow = true
		// A chain pins its outer endpoint once, so when every inner candidate
		// died the outer itself is the suspect. Drop an auto-picked outer so
		// the retry rescans and re-picks it; a -through the user asked for
		// stays pinned, exactly like -pick does for the inner.
		if opts.outerAutoPicked {
			opts.through = ""
			opts.outerAutoPicked = false
			stageMsg(fmt.Sprintf("[%s] 外层端点一并重选…", label))
		}
		return runConnectCmd(ctx, opts)
	}

	// Reflect reality in state.json: the stale core was reaped at the top, so
	// an untouched connected:true would leave the GUI showing a tunnel that
	// is not there.
	if st, err := loadState(); err == nil && st.Connected {
		st.Connected = false
		_ = saveState(st)
	}
	return fmt.Errorf("%w: tunnel verification failed on %d endpoint(s): %v", errNoEndpointResource, len(cands), lastErr)
}

// runConnectPsiphon wires the V1 Psiphon exit as a two-axis session: the base
// protocol (WG/AWG/MASQUE) comes up first and its own outbound carries Psiphon's
// server dials, then Psiphon exposes a localhost SOCKS5 that becomes the client's
// final egress. The host's public exit is Psiphon's, not the base protocol's.
//
// Direct Psiphon — a bare socks5 exit with no base protocol (the "wrong plan 2")
// — is deliberately gone: on the networks V1 targets Psiphon cannot dial its own
// servers directly, so a session without an underlay never establishes a tunnel.
func runConnectPsiphon(ctx context.Context, opts options) error {
	if opts.mixedPort == 0 {
		opts.mixedPort = core.DefaultMixedPort
	}
	if opts.apiPort == 0 {
		opts.apiPort = core.DefaultAPIPort
	}
	// Same gate as the plain WARP path: the tun adapter and its routes are
	// created by the core, which inherits this process's (non-elevated) token.
	// Without the check the session is built, verified and reported connected,
	// and only then does mihomo fail to create the device — a driver error deep
	// in the core log instead of the one sentence that explains it.
	if opts.tunMode && !core.IsElevated() {
		return fmt.Errorf("TUN 模式需要管理员权限：请以管理员身份重新运行本程序")
	}
	// V1 supports Psiphon only on a plain WG/AWG/MASQUE underlay, never on a
	// chain — a WARP-in-WARP is two WARP devices and Psiphon's SOCKS has no
	// place in it. Refuse rather than render something undefined.
	if opts.proto == protoWWarp || opts.proto == protoMASQUEMASQUE || opts.through != "" {
		return fmt.Errorf("Psiphon 暂不支持与嵌套协议（GOOL / MASQUE in MASQUE）组合：请用 wg / awg / masque 作为基础协议")
	}
	// outer is a package global a nested scan sets; a long-lived GUI process must
	// not inherit a stale chain, or the config would name an outbound that is not
	// in the two-axis render (Psiphon never chains).
	outer = nil
	cDir, err := coreDir()
	if err != nil {
		return err
	}
	exe, err := resolvePsiphonExe(opts, cDir)
	if err != nil {
		return err
	}
	baseConfig, err := resolvePsiphonClientConfig(cDir)
	if err != nil {
		return err
	}

	label := protoLabel(opts.proto) + "+Psiphon"
	stageMsg(fmt.Sprintf("[%s] 开始连接：先起基础协议，Psiphon 骑在其上…", label))

	if err := ensureAccount(ctx, opts); err != nil {
		return fmt.Errorf("account: %w", err)
	}
	results, run, err := runCachedScan(ctx, opts)
	if err != nil {
		return fmt.Errorf("scan failed: %w", err)
	}
	var cands []cachedEndpoint
	if opts.pick != "" {
		best, ok := pickForced(results, opts.pick)
		if !ok {
			return fmt.Errorf("endpoint %q not in the cached scan (is -proto correct? try --scan-now)", opts.pick)
		}
		cands = []cachedEndpoint{best}
	} else {
		for _, ce := range results {
			if ce.Working && ce.Endpoint != "" {
				cands = append(cands, ce)
			}
		}
		if len(cands) > connectMaxAttempts {
			cands = cands[:connectMaxAttempts]
		}
		if len(cands) == 0 {
			// 没有可用基础端点时直接回报无资源，不在同一次点击里连续重扫。
			return fmt.Errorf("%w: no working endpoint found", errNoEndpointResource)
		}
	}

	// A read-only install falls back to %APPDATA% for writable data. Restore
	// the core/geodata shipped next to the exe before probing for them, or the
	// first launch would try (and often fail) to download a 60 MB core.
	syncBundledResources(cDir)
	bin, err := core.EnsureBinary(cDir, opts.corePath)
	if err != nil {
		return err
	}
	if !protoSupportedBy(bin, cDir, opts.proto) {
		return fmt.Errorf("当前 Core 不支持 %s 协议配置，请升级 Core（Mihomo 官方最新版）", protoLabel(opts.proto))
	}
	// Reap anything a previous session left behind: the core and the Psiphon
	// sidecar both outlive the CLI, and both hold ports the new session needs.
	if st, lerr := loadState(); lerr == nil {
		if st.Connected && !st.TUN && len(st.ProxySnap) > 0 {
			var snap core.ProxySnapshot
			if json.Unmarshal(st.ProxySnap, &snap) == nil {
				_ = core.UnsetSystemProxy(&snap)
			}
		}
		if st.CorePID > 0 {
			if kerr := core.KillByPID(st.CorePID, core.CoreInDir(cDir)); kerr == nil {
				fmt.Fprintln(os.Stderr, errPal.warn(fmt.Sprintf("killed stale core (pid %d)", st.CorePID)))
			}
		}
		if st.PsiphonPID > 0 {
			if kerr := core.KillByPID(st.PsiphonPID, exe); kerr == nil {
				fmt.Fprintln(os.Stderr, errPal.warn(fmt.Sprintf("killed stale psiphon (pid %d)", st.PsiphonPID)))
			}
		}
	}

	// A fixed local SOCKS port lets mihomo's config name the Psiphon exit before
	// Psiphon exists — Psiphon needs mihomo (its upstream) and mihomo's rules
	// need Psiphon's port, so a dynamic port would deadlock the two.
	psPort, err := pickFreePort()
	if err != nil {
		return err
	}
	launch := psiphonLaunch{
		ExePath:        exe,
		DataDir:        filepath.Join(cDir, "psiphon-data"),
		BaseConfigPath: baseConfig,
		Upstream:       fmt.Sprintf("socks5://127.0.0.1:%d", underlaySocksPort(opts.mixedPort)),
		SocksPort:      psPort,
		EgressRegion:   opts.psiphonRegion,
	}
	opts.psiphonMode = true
	opts.psiphonSocksPort = psPort

	var lastErr error
	for i, ce := range cands {
		if i > 0 {
			stageMsg(fmt.Sprintf("[%s] 基础端点 %s 不通，换下一个…", label, cands[i-1].Endpoint))
		}
		stageMsg(fmt.Sprintf("[%s] 连接基础端点 %s（第 %d/%d 个）…", label, ce.Endpoint, i+1, len(cands)))
		state, serr := connectPsiphonOn(ctx, opts, ce, run, bin, cDir, label, launch)
		if serr == nil {
			if err := saveState(state); err != nil {
				fmt.Fprintln(os.Stderr, errPal.warn("state not persisted: "+err.Error()))
			}
			stageMsg(fmt.Sprintf("[%s] 连接成功（出口 = Psiphon）", label))
			fmt.Fprintln(os.Stderr, errPal.ok(state.statusLine()))
			// Reaching here with tunMode means the core was already elevated
			// (the gate at the top of every entry point refuses otherwise), so
			// there is nothing to warn about.
			// A CLI connect returns while both cores keep serving, so the session
			// outlives this process and needs exactly one watcher. The guard is
			// Psiphon-aware: it repairs a Psiphon session by restarting Psiphon,
			// never by rotating the underlay (see psiphon_health.go).
			if !opts.noGuard {
				ensureSessionGuard(state)
			}
			return nil
		}
		// A blocked psiphon.exe is an environment problem, not a bad endpoint.
		// Retrying the remaining WARP endpoints (and rescanning afterwards)
		// only produced eight identical failures and a wall of misleading
		// "underlay 数据面不可用" follow-on errors.
		if errors.Is(serr, errPsiphonPolicyBlocked) {
			return fmt.Errorf("Psiphon 出口不可用（与基础端点无关，重试无用）：%w", serr)
		}
		lastErr = serr
		fmt.Fprintln(os.Stderr, errPal.warn(fmt.Sprintf("基础端点 %s: %v", ce.Endpoint, serr)))
		// Deliberately NOT markEndpointDead: a Psiphon tunnel failure does not
		// prove the underlay endpoint is dead (Psiphon owns its own servers),
		// and evicting a healthy WARP endpoint here would poison the cache.
	}
	// Every candidate failed: the scan snapshot is stale as a whole. Rescan
	// once (as runConnectCmd does) instead of reporting a dead network — a
	// fresh sweep is what finds endpoints the last one missed.
	if opts.pick == "" && !opts.scanNow {
		stageMsg(fmt.Sprintf("[%s] 基础端点全部不通，重新扫描端点…", label))
		opts.scanNow = true
		return runConnectPsiphon(ctx, opts)
	}
	return fmt.Errorf("%w: Psiphon 隧道验证失败于 %d 个基础端点: %v", errNoEndpointResource, len(cands), lastErr)
}

// runConnectOpenVPN wires the V2 OpenVPN exit into the same two-axis shape as
// Psiphon: the base protocol (WG/AWG/MASQUE) comes up first and carries the
// exit's dials, then mihomo's native openvpn outbound — pointed at one VPN Gate
// relay — becomes the client's final egress. No external OpenVPN binary and no
// sidecar SOCKS port: dialer-proxy chains the outbounds inside one core.
func runConnectOpenVPN(ctx context.Context, opts options) error {
	// The relay pick lives only in settings — there are no command-line flags
	// for the region or the pin — so a `connect --openvpn` run that does not
	// apply them silently ignores the node the user pinned in the picker and
	// connects by ranking instead. That is the "I fixed a node and it used a
	// different one" report, reproduced headless.
	if s := loadSettings(); s.OpenVPNNode != "" || s.OpenVPNRegion != "" {
		if opts.openvpnRegion == "" {
			opts.openvpnRegion = s.OpenVPNRegion
		}
		if opts.openvpnNodePin == "" {
			opts.openvpnNodePin = s.OpenVPNNode
		}
	}
	if opts.mixedPort == 0 {
		opts.mixedPort = core.DefaultMixedPort
	}
	if opts.apiPort == 0 {
		opts.apiPort = core.DefaultAPIPort
	}
	// Same gate as the plain WARP path: the tun adapter and its routes are
	// created by the core, which inherits this process's (non-elevated) token.
	// Without the check the session is built, verified and reported connected,
	// and only then does mihomo fail to create the device — a driver error deep
	// in the core log instead of the one sentence that explains it.
	if opts.tunMode && !core.IsElevated() {
		return fmt.Errorf("TUN 模式需要管理员权限：请以管理员身份重新运行本程序")
	}
	// The relay rides the base protocol, so a nested base would need a third
	// outbound for no benefit. Refuse it here, exactly like Psiphon does.
	if protoChained(opts.proto) || opts.through != "" {
		return fmt.Errorf("OpenVPN 出口暂不支持与嵌套协议（GOOL / MASQUE in MASQUE）组合：请用 wg / awg / masque 作为基础协议")
	}
	// VPN Gate relays are IPv4-only, and mihomo's openvpn outbound cannot carry
	// an IPv6 tunnel. Forcing v4 here also keys the scan cache correctly and
	// keeps verifyTunnel from demanding an IPv6 round-trip the exit cannot do.
	opts.family = famV4
	opts.ipv6 = false
	outer = nil
	// An interactive connect shops for a usable exit; the health repair builds
	// its own options and deliberately leaves this off.
	opts.openvpnSpeedGate = true

	label := protoLabel(opts.proto) + "+OpenVPN"
	stageMsg(fmt.Sprintf("[%s] 开始连接：先起基础协议，再经 VPN Gate 节点出站…", label))

	if err := ensureAccount(ctx, opts); err != nil {
		return fmt.Errorf("account: %w", err)
	}
	stageMsg(fmt.Sprintf("[%s] 账号就绪，读取/扫描基础端点…", label))
	results, run, err := runCachedScan(ctx, opts)
	if err != nil {
		return fmt.Errorf("scan failed: %w", err)
	}
	var cands []cachedEndpoint
	if opts.pick != "" {
		best, ok := pickForced(results, opts.pick)
		if !ok {
			return fmt.Errorf("endpoint %q not in the cached scan (is -proto correct? try --scan-now)", opts.pick)
		}
		cands = []cachedEndpoint{best}
	} else {
		for _, ce := range results {
			if ce.Working && ce.Endpoint != "" {
				cands = append(cands, ce)
			}
		}
		if len(cands) > connectMaxAttempts {
			cands = cands[:connectMaxAttempts]
		}
		// A single cached endpoint is where a dead peer costs the most: every
		// combination rides it, so one bad endpoint looks like "all relays are
		// dead" for minutes. Verify it before spending a warmup on it.
		if len(cands) == 1 {
			stageMsg(fmt.Sprintf("[%s] 缓存里只有 1 个基础端点，先确认它能转发数据…", label))
			if berr := probeBaseEndpoint(ctx, opts, cands[0], run); berr != nil {
				stageMsg(fmt.Sprintf("[%s] %v，重新扫描…", label, berr))
				markEndpointDead(opts, cands[0])
				cands = nil
			}
		}
		if len(cands) == 0 {
			// 已扫描为零或唯一候选无法转发时立即结束级联尝试，避免出现日志
			// 已显示 0 个结果却仍继续重扫并启动 OpenVPN 组合的行为。
			return fmt.Errorf("%w: no working endpoint found", errNoEndpointResource)
		}
	}
	stageMsg(fmt.Sprintf("[%s] 基础端点 %d 个可用", label, len(cands)))

	cDir, err := coreDir()
	if err != nil {
		return err
	}
	stageMsg(fmt.Sprintf("[%s] 准备 Clash 核心…", label))
	// A read-only install falls back to %APPDATA% for writable data. Restore
	// the core/geodata shipped next to the exe before probing for them, or the
	// first launch would try (and often fail) to download a 60 MB core.
	syncBundledResources(cDir)
	bin, err := core.EnsureBinary(cDir, opts.corePath)
	if err != nil {
		return fmt.Errorf("Clash 核心不可用（应位于 %s）：%w；请放入 mihomo.exe 或用底栏「核心」按钮下载", core.CoreInDir(cDir), err)
	}
	if !protoSupportedBy(bin, cDir, opts.proto) {
		return fmt.Errorf("当前 Core 不支持 %s 协议配置，请升级 Core（Mihomo 官方最新版）", protoLabel(opts.proto))
	}
	if !protoSupportedBy(bin, cDir, probeOpenVPNProto) {
		return fmt.Errorf("当前 Core 不支持 OpenVPN 出站配置，请升级 Core（Mihomo 官方最新版）")
	}
	stageMsg(fmt.Sprintf("[%s] Clash 核心就绪，协议配置校验通过", label))
	// Reap anything a previous session left behind: the core outlives the CLI,
	// and its pid would otherwise keep the mixed port and the state file busy.
	if st, lerr := loadState(); lerr == nil {
		if st.Connected && !st.TUN && len(st.ProxySnap) > 0 {
			var snap core.ProxySnapshot
			if json.Unmarshal(st.ProxySnap, &snap) == nil {
				_ = core.UnsetSystemProxy(&snap)
			}
		}
		if st.CorePID > 0 {
			if kerr := core.KillByPID(st.CorePID, core.CoreInDir(cDir)); kerr == nil {
				fmt.Fprintln(os.Stderr, errPal.warn(fmt.Sprintf("killed stale core (pid %d)", st.CorePID)))
			}
		}
	}

	// The relay pool: cached list first, live fetch otherwise. VPN Gate is often
	// blocked from this network directly, so the fetch can ride the base scan's
	// netstack (fetchVPNGateViaWARP) before any session exists.
	nodes, err := vpnGateNodesForMode(ctx, results, run, opts.scanNow, opts.openvpnAllowUDP, &opts)
	if err != nil {
		return fmt.Errorf("获取 VPN Gate 节点失败: %w", err)
	}
	// The pin outlives the list. VPN Gate rewrites its catalogue constantly, so
	// a pinned address is often absent from the fetch that follows the pin —
	// which used to be reported as "not in the list" and then quietly replaced
	// by an automatic pick.
	nodes = withPinnedRelay(nodes, opts.openvpnNodePin)
	relays := vpnGateCandidates(ctx, nodes, opts.openvpnRegion, opts.openvpnNodePin, vpnGateConnectNodes)
	beforeTransportFilter := len(relays)
	relays = filterVPNGateRelaysByTransport(relays, opts.openvpnAllowUDP)
	// Reconnects should reuse the relay that last carried traffic instead of
	// walking the class/latency ladder again. A manual pin always wins, and a
	// region that still has relays of its own is not overridden.
	relays = preferLastGoodVPNGate(relays, opts.openvpnNodePin, opts.openvpnRegion)
	if len(relays) == 0 {
		if beforeTransportFilter > 0 && !opts.openvpnAllowUDP {
			return fmt.Errorf("当前节点均为 UDP 中继，TCP 模式不可用；请在出口地区窗口打开“UDP模式”后再试")
		}
		if opts.openvpnRegion != "" {
			return fmt.Errorf("VPN Gate 当前没有 %s 地区的可用节点，请换一个出口地区", opts.openvpnRegion)
		}
		return fmt.Errorf("VPN Gate 节点列表为空，请稍后重试")
	}
	measured := 0
	for _, n := range relays {
		if n.MeasuredBps > 0 {
			measured++
		}
	}
	if measured > 0 {
		stageMsg(fmt.Sprintf("[%s] 中继速度记忆：%d 个有实测记录，排序已按实测速度优先", label, measured))
	}
	stageMsg(fmt.Sprintf("[%s] 出口候选：%d 个基础端点 × %d 个 VPN Gate 节点（最多尝试 %d 组）",
		label, len(cands), len(relays), min(openvpnMaxAttempts, len(cands)*len(relays))))

	// Attempt order. A pinned relay is the user's explicit choice, so it gets
	// every base endpoint before anything else is considered: the old nested
	// loop gave it exactly one combination, and a single unlucky handshake
	// silently replaced the user's pick with the next relay in the list.
	type ovpnPair struct {
		ce  cachedEndpoint
		idx int
	}
	var pairs []ovpnPair
	selectedPin := opts.openvpnNodePin != "" && len(relays) > 0 && relays[0].id() == opts.openvpnNodePin
	// 仅 UDP 模式下固定节点是“首选”而非硬锁：先试用户选择，失败后由对角
	// 候选自动轮换其他 UDP 中继。普通 TCP 模式保留原有硬固定语义。
	pinned := openvpnPinIsHard(selectedPin, opts.openvpnAllowUDP)
	if selectedPin {
		// Self-heal the record: a pin that came from an older build (or from
		// settings written by hand) has no stored node yet, and the next list
		// refresh would drop it exactly like the report describes.
		if _, ok := loadPinnedRelay(opts.openvpnNodePin); !ok {
			savePinnedRelay(relays[0])
		}
	}
	if selectedPin && !pinned {
		stageMsg(fmt.Sprintf("[%s] UDP 模式：固定节点 %s 只作为首选，不可用时自动轮换其他 UDP 节点", label, opts.openvpnNodePin))
	}
	if opts.openvpnNodePin != "" && !selectedPin {
		stageMsg(fmt.Sprintf("[%s] 固定节点 %s 不在当前模式下可用的节点列表中，本次按排序自动选点", label, opts.openvpnNodePin))
	}
	if pinned {
		// A pin means "connect to THIS relay, or tell me you could not". Only
		// the base endpoints vary — they are the carrier, not the exit, and the
		// relay is reachable through any of them. Rotating to other relays after
		// the pin failed is what made a pinned connect look ignored: the session
		// landed on a different country's relay while the settings still showed
		// the pin. The user's requirement is explicit: 固定哪个节点就用哪个节点.
		//
		// 默认过滤已在上面移除 UDP；这里保留入口防线，旧调用绕过界面时
		// 仍不能用实验传输冒充已支持的稳定路径。
		if proto := ovpnProtoOf(relays[0]); !openvpnTransportAllowed(proto, opts.openvpnAllowUDP) {
			return fmt.Errorf("固定节点 %s 使用 UDP 传输；当前未开启“UDP模式”，请在出口地区窗口打开后再试",
				opts.openvpnNodePin)
		}
		for _, ce := range cands {
			pairs = append(pairs, ovpnPair{ce: ce, idx: 0})
		}
	} else {
		// Diagonal, not base-major. Each attempt advances both the base endpoint
		// and the relay, so one bad relay costs a single attempt instead of one
		// per base endpoint — and a bad base costs one instead of one per relay.
		// Base-major spent every attempt of a run on the same residential relay
		// while logging "switching relay", which is why the first OpenVPN
		// connect burned two minutes: four combinations, one relay, four
		// different bases, all of them 32s handshake timeouts.
		n := len(cands) * len(relays)
		for k := 0; k < n; k++ {
			pairs = append(pairs, ovpnPair{ce: cands[k%len(cands)], idx: k % len(relays)})
		}
	}
	// A hard pin has exactly one relay, so the attempt ceiling is "every base
	// endpoint once" — the global cap would otherwise stop the run before the
	// last carrier was tried.
	maxAttempts := openvpnMaxAttempts
	if pinned {
		maxAttempts = len(pairs)
	}
	total := min(maxAttempts, len(pairs))

	var lastErr error
	tried := 0
	slowRejects := 0
	deadCE := map[string]bool{}
	deadRelay := map[int]bool{}
	baseChecked := map[string]bool{}
	relayChecked := map[string]bool{}
	relayReachable := false
	pinGaveUp := false
	// pathProven 记录本次运行已经得到 OpenVPN 层的确切应答（认证被拒绝）。
	// 此时后续沉默的中继更可能是真不可用，可以使用较短握手窗口；TCP 端口
	// 能拨通并不能证明 UDP OpenVPN 路径有效，不能用来缩短 UDP 的窗口。
	pathProven := false
	// 自动模式曾验证可传数据、但速度低于门槛的节点先记住。若更快候选都
	// 失败，循环结束后回退到其中速度最高者；慢但可用远好于误报全部失败。
	var slowFallback *openvpnSlowFallback
	acceptResult := func(state clientState, node vpnGateNode) error {
		clearVPNGateFailure(node.id())
		rememberLastGoodVPNGate(node)
		if err := saveState(state); err != nil {
			fmt.Fprintln(os.Stderr, errPal.warn("state not persisted: "+err.Error()))
		}
		stageMsg(fmt.Sprintf("[%s] 连接成功（出口 = VPN Gate %s）", label, node.CountryShort))
		if opts.openvpnNodePin != "" && node.id() != opts.openvpnNodePin {
			stageMsg(fmt.Sprintf("[%s] 注意：固定节点 %s 本次未能连接，实际出口 = %s（你的固定选择仍保留）",
				label, opts.openvpnNodePin, node.id()))
		}
		if opts.openvpnRegion != "" && !strings.EqualFold(node.CountryShort, opts.openvpnRegion) {
			stageMsg(fmt.Sprintf("[%s] 注意：所选地区 %s 的节点都没连上，本次已改用 %s",
				label, opts.openvpnRegion, node.CountryShort))
		}
		fmt.Fprintln(os.Stderr, errPal.ok(state.statusLine()))
		if !opts.noGuard {
			ensureSessionGuard(state)
		}
		return nil
	}
	{
		for _, pr := range pairs {
			if tried >= maxAttempts {
				break
			}
			// A cancelled attempt must stop the retry loop here: without this
			// the loop kept going, started core after core, and finally
			// reported success for an attempt the user had already abandoned.
			if err := ctx.Err(); err != nil {
				return err
			}
			// A dead underlay fails every relay; skip it instead of burning the
			// remaining combinations on it. A relay that rejected the handshake
			// (AUTH_FAILED) fails on every underlay the same way — skip it too.
			if deadCE[pr.ce.Endpoint] || deadRelay[pr.idx] {
				continue
			}
			ce := pr.ce
			i := pr.idx
			tried++
			node := relays[i]
			opts.openvpnNode = &node
			stageMsg(fmt.Sprintf("[%s] 基础端点 %s + 出口节点 %s（%s，组合 %d/%d）…",
				label, ce.Endpoint, node.id(), node.CountryShort, tried, total))
			opts.openvpnWarmupBudget = 0
			if pathProven {
				opts.openvpnWarmupBudget = openvpnProvenWarmupWindow
			}
			state, serr := startAndVerify(ctx, opts, ce, run, bin, cDir, label, nil)
			if serr != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				// A local failure (port taken by another client, core never
				// bound) fails identically on every candidate. Say so once and
				// stop: eight 5-second attempts and a rescan loop turn a
				// one-line environment problem into "all nodes failed".
				if localCoreError(serr) {
					return fmt.Errorf("本地内核无法启动：%v（请关闭占用同一端口的其它代理客户端后重试）", serr)
				}
				var auth *authRejectError
				if errors.As(serr, &auth) {
					// The relay itself refused the credentials. The handshake
					// reached it, so the base endpoint is proven healthy — no
					// self-check — and another base would relay the same refusal,
					// so this relay is done for the whole run. One attempt, then
					// straight to the next relay: this is what turns a pinned
					// node's rejection from a five-base, multi-minute walk into a
					// two-second hand-off.
					//
					// It also proves the path: the carrier reached the relay and
					// the relay answered, so any later relay that stays silent is
					// dead rather than slow, and gets the shorter window.
					pathProven = true
					deadRelay[i] = true
					lastErr = serr
					markVPNGateFailed(node.id())
					if pinned && node.id() == opts.openvpnNodePin && !pinGaveUp {
						pinGaveUp = true
						stageMsg(fmt.Sprintf("[%s] 固定节点 %s 被中继拒绝（AUTH_FAILED），本次改用其他节点；你的固定选择仍保留",
							label, node.id()))
					} else {
						stageMsg(fmt.Sprintf("[%s] 中继 %s 拒绝认证（AUTH_FAILED），换下一个中继…", label, node.id()))
					}
					continue
				}
				var slow *slowRelayError
				if errors.As(serr, &slow) {
					// The relay works; only its throughput is unusable. Keep it
					// out of the failure memory — the speed memory already ranks
					// it behind everything else — and spend the next attempt on a
					// different relay.
					lastErr = serr
					// 完整数据面已经测出速度，当前路径显然真实可用；后续候选用
					// 较短握手窗口，避免慢节点之后的沉默节点继续耗尽 32 秒。
					pathProven = true
					slowFallback = pickOpenVPNSlowFallback(slowFallback, ce, node, slow.bps)
					slowRejects++
					stageMsg(fmt.Sprintf("[%s] 出口速度过慢（≈%d KB/s），换下一个中继…", label, slow.bps/1024))
					if slowRejects >= openvpnSpeedRetries {
						opts.openvpnAcceptSlow = true
						stageMsg(fmt.Sprintf("[%s] 已连续 %d 个中继偏慢，后续优先保持连接、不再因速度换节点", label, slowRejects))
					}
					continue
				}
				if openvpnFailureProvesHandshake(serr) {
					// 预热已拿到 OpenVPN 层真实应答，随后验证失败只说明当前底座
					// 这条路径不能稳定承载；它不能证明其他 UDP 底座也无效。记录
					// 路径证据以缩短后续窗口，但继续完整轮换。
					pathProven = true
					baseChecked[ce.Endpoint] = true
					relayChecked[node.id()] = true
					stageMsg(fmt.Sprintf("[%s] OpenVPN 握手已真实到达中继；后续候选使用缩短窗口，并继续验证其余基础端点…", label))
				}
				// A dead base endpoint fails EVERY relay identically, and a
				// WireGuard tunnel to a dead peer still "starts" — so the relay
				// gets blamed for eight attempts in a row. Prove the base once,
				// before spending the rest of the budget on it.
				if !baseChecked[ce.Endpoint] {
					baseChecked[ce.Endpoint] = true
					stageMsg(fmt.Sprintf("[%s] 自检基础端点 %s（确认它能转发数据）…", label, ce.Endpoint))
					if berr := probeBaseEndpoint(ctx, opts, ce, run); berr != nil {
						stageMsg(fmt.Sprintf("[%s] %v，换下一个基础端点…", label, berr))
						deadCE[ce.Endpoint] = true
						markEndpointDead(opts, ce)
						lastErr = berr
						continue
					}
					stageMsg(fmt.Sprintf("[%s] 基础端点正常，问题在中继 %s，换下一个中继…", label, node.id()))
				}
				// A relay whose port cannot be reached at all is not a slow
				// relay: it fails the handshake identically on every carrier, and
				// the 32s window is the only thing hiding that. Prove
				// reachability once per relay — after a failure, so a healthy
				// connect never pays for it — and stop re-burning the window on
				// an address that is simply gone.
				if !relayChecked[node.id()] {
					relayChecked[node.id()] = true
					if !openvpnTCPPortProbeApplies(ovpnProtoOf(node)) {
						// UDP 节点不能用 TCP SOCKS 端口探测判定“已下线”或“路径已证明”。
						// 不同 WARP 底座可能落在不同转发路径，必须让其余底座实际尝试握手。
						stageMsg(fmt.Sprintf("[%s] %s 是 UDP 中继，TCP 端口自检不能代表 UDP 握手；继续尝试其余基础端点…", label, node.id()))
					} else {
						stageMsg(fmt.Sprintf("[%s] 自检中继 %s 的端口能否从底座拨通…", label, node.id()))
						if rerr := probeRelayThroughCarrier(ctx, opts, ce, run, node.endpoint()); rerr != nil {
							if ctx.Err() != nil {
								return ctx.Err()
							}
							deadRelay[i] = true
							lastErr = rerr
							markVPNGateFailed(node.id())
							if pinned {
								stageMsg(fmt.Sprintf("[%s] %v —— 固定节点已下线，按你的固定选择停止", label, rerr))
								return fmt.Errorf("connect failed: 固定节点 %s 从底座拨不通（%v）。这不是慢，是中继已下线，请在节点列表里换一个；固定设置仍保留",
									node.id(), rerr)
							}
							stageMsg(fmt.Sprintf("[%s] %v，跳过该中继", label, rerr))
							continue
						}
						stageMsg(fmt.Sprintf("[%s] 中继 %s 的 TCP 端口可拨通，失败在 OpenVPN 握手阶段，换下一个基础端点…", label, node.id()))
						relayReachable = true
					}
				}
				if pinned && openvpnPinnedCanStopAfterTCPProbe(ovpnProtoOf(node), relayReachable, tried) {
					// 仅 TCP 中继沿用该提前结束优化：已有两个底座能连到中继 TCP
					// 端口但 OpenVPN 握手失败。UDP 不进入此分支，因为 TCP 端口
					// 可拨通不能证明 UDP 路径不可用，必须把其余底座都实际试完。
					stageMsg(fmt.Sprintf("[%s] 中继可拨通但握手始终不成功，不再更换基础端点", label))
					break
				}
			}
			if serr == nil {
				return acceptResult(state, node)
			}
			lastErr = serr
			fmt.Fprintln(os.Stderr, errPal.warn(fmt.Sprintf("组合 %s + %s: %v", ce.Endpoint, node.id(), serr)))
			// Deliberately NOT markEndpointDead: a relay failure says nothing
			// about the WARP underlay, and evicting a healthy endpoint here would
			// poison the scan cache for every later session.
			if strings.Contains(serr.Error(), "base endpoint") {
				deadCE[ce.Endpoint] = true
				continue
			}
			// The relay itself failed; the phone client's 10-minute memory keeps
			// the next attempt (or the automatic retry scan) off this node. A
			// local failure never reaches this point, so the pool stays honest.
			if !localCoreError(serr) {
				markVPNGateFailed(node.id())
			}
			if pinned && node.id() == opts.openvpnNodePin && !pinGaveUp && tried >= len(cands) {
				// The user's pick failed on every carrier. Under a hard pin there
				// is no rotation to announce — the run ends here, and the error
				// below says what to do about it.
				pinGaveUp = true
				stageMsg(fmt.Sprintf("[%s] 固定节点 %s 在 %d 个基础端点上都没握手成功",
					label, node.id(), len(cands)))
			}
		}
	}
	// 更快候选全部失败时，已完整通过数据面的偏慢节点是最可靠兜底。
	// 它是真实可用连接，不应因速度门槛被丢弃后向用户报告“全部组合失败”。
	if slowFallback != nil {
		stageMsg(fmt.Sprintf("[%s] 未找到更快的可用节点，回退到已验证可用的偏慢节点 %s（≈%d KB/s）…",
			label, slowFallback.node.id(), slowFallback.bps/1024))
		fallbackOpts := opts
		fallbackOpts.openvpnNode = &slowFallback.node
		fallbackOpts.openvpnAcceptSlow = true
		fallbackOpts.openvpnWarmupBudget = openvpnFallbackWarmupBudget()
		state, serr := startAndVerify(ctx, fallbackOpts, slowFallback.ce, run, bin, cDir, label, nil)
		if serr == nil {
			return acceptResult(state, slowFallback.node)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		lastErr = serr
		stageMsg(fmt.Sprintf("[%s] 偏慢兜底节点 %s 复验失败：%v", label, slowFallback.node.id(), serr))
	}
	// Every combination failed: the snapshot may be stale on both axes. One
	// fresh scan and a forced VPN Gate refetch, then report honestly.
	if opts.pick == "" && !opts.scanNow {
		stageMsg(fmt.Sprintf("[%s] 全部组合失败，重新扫描基础端点并刷新 VPN Gate 节点…", label))
		opts.scanNow = true
		return runConnectOpenVPN(ctx, opts)
	}
	if pinned {
		// Say plainly that the pin was respected and nothing was swapped behind
		// the user's back — that silence is what looked like the pin being
		// ignored. The settings still hold the pick, so one tap switches it.
		return fmt.Errorf("%w: 固定节点 %s 在 %d 个基础端点上都没连上：%v",
			errNoEndpointResource, opts.openvpnNodePin, len(cands), lastErr)
	}
	return fmt.Errorf("%w: OpenVPN 出口在 %d 个组合上均未通过验证: %v", errNoEndpointResource, tried, lastErr)
}

// proxyDelayMS asks the core to dial through one named outbound and report the
// round-trip in milliseconds.
//
// This is the fix for "OpenVPN 连接要几分钟". The previous warm-up sent plain
// HTTP through the mixed port, and mihomo's inbound aborts a dial after 5s no
// matter what the outbound is doing. A cold VPN Gate relay needs 7-20s, so
// every request died at 5s with an opaque 502, the retry started a fresh dial,
// and the relay could never finish a handshake it was already most of the way
// through. Six candidates × 32s of that is the 2-3 minute connect measured on
// 1.1.55 (xehn.log: 03:11:03 → 03:13:22).
//
// /proxies/{name}/delay runs the outbound's OWN handshake with the timeout the
// caller passes — it does not go through an inbound at all — so one call is
// enough for the relay to link, and the answer is the real latency when it
// does.
func proxyDelayMS(ctx context.Context, apiPort int, name string, timeout time.Duration) (int, error) {
	if apiPort == 0 {
		return 0, fmt.Errorf("核心 API 端口未知")
	}
	if timeout <= 0 {
		timeout = time.Second
	}
	q := url.Values{}
	q.Set("timeout", strconv.FormatInt(timeout.Milliseconds(), 10))
	q.Set("url", "http://www.gstatic.com/generate_204")
	u := fmt.Sprintf("http://127.0.0.1:%d/proxies/%s/delay?%s",
		apiPort, url.PathEscape(name), q.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, err
	}
	client := &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var out struct {
		Delay   int    `json:"delay"`
		Message string `json:"message"`
	}
	if jerr := json.Unmarshal(body, &out); jerr != nil {
		return 0, fmt.Errorf("核心返回无法解析: %s", strings.TrimSpace(string(body)))
	}
	if resp.StatusCode != http.StatusOK || out.Delay <= 0 {
		msg := strings.TrimSpace(out.Message)
		if msg == "" {
			msg = strings.TrimSpace(string(body))
		}
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return 0, fmt.Errorf("%s", msg)
	}
	return out.Delay, nil
}

// warmupOpenVPN keeps triggering the chained openvpn outbound until it really
// carries a request. A relay that cannot link within the window is a dead
// candidate, not a slow one.
func warmupOpenVPN(ctx context.Context, mixedPort, apiPort int, label string, window time.Duration) error {
	_ = mixedPort // kept for callers/tests; the probe no longer dials the mixed port
	if window <= 0 {
		window = openvpnWarmupWindow
	}
	deadline := time.Now().Add(window)
	started := time.Now()
	attempts := 0
	var lastErr error
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		attempts++
		remain := time.Until(deadline)
		if remain > openvpnWarmupProbeTimeout {
			remain = openvpnWarmupProbeTimeout
		}
		ms, err := proxyDelayMS(ctx, apiPort, mihomoOpenVPNName, remain)
		if err == nil && ms > 0 {
			stageMsg(fmt.Sprintf("[%s] OpenVPN 中继握手完成（第 %d 次探测，%ds，%dms）",
				label, attempts, int(time.Since(started).Seconds()), ms))
			return nil
		}
		lastErr = err
		if attempts%2 == 0 {
			stageMsg(fmt.Sprintf("[%s] OpenVPN 中继握手中…（%ds）", label, int(time.Since(started).Seconds())))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("没有请求完成")
	}
	return fmt.Errorf("OpenVPN 中继握手超时（%s 内未建链）: %w", window, lastErr)
}

// watchOpenVPNLogs follows mihomo's log stream and reports a terminal relay
// failure. The warm-up's HTTP requests only see an opaque 502 when the
// outbound refuses the credentials, so the reason has to come from the core's
// own log. The stream disappearing (old core, no API) is harmless: warm-up
// then falls back to its time window.
func watchOpenVPNLogs(ctx context.Context, apiPort int) (<-chan string, func()) {
	fatal := make(chan string, 1)
	streamCtx, cancel := context.WithCancel(ctx)
	go func() {
		url := "http://127.0.0.1:" + strconv.Itoa(apiPort) + "/logs?level=info"
		req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, url, nil)
		if err != nil {
			return
		}
		client := &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
		resp, err := client.Do(req)
		if err != nil {
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return
		}
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 4096), 1<<20)
		for sc.Scan() {
			if reason := vpnAuthFailure(sc.Text()); reason != "" {
				select {
				case fatal <- reason:
				default:
				}
				return
			}
		}
	}()
	return fatal, cancel
}

// vpnAuthFailure recognises a definitive OpenVPN credential rejection. This
// must stay narrow: a handshake timeout may still succeed on a retry, an
// AUTH_FAILED never does.
func vpnAuthFailure(line string) string {
	low := strings.ToLower(line)
	if strings.Contains(low, "auth_failed") || strings.Contains(low, "openvpn authentication failed") {
		return "AUTH_FAILED"
	}
	return ""
}

// connectPsiphonOn runs one two-axis attempt: render the base-protocol + Psiphon
// config, start mihomo, let startAndVerify's hook bring Psiphon up behind it and
// wait for a real tunnel, then verify traffic through the mixed port (which now
// exits via Psiphon). The base protocol is never verified on its own — the only
// thing that matters is that the final exit passes real traffic.
func connectPsiphonOn(ctx context.Context, opts options, ce cachedEndpoint, run protoRun, bin, cDir, label string, l psiphonLaunch) (clientState, error) {
	l.EgressRegion = guardPsiphonRegion(label, l.EgressRegion)
	ps := &Psiphon{}
	state, err := startAndVerify(ctx, opts, ce, run, bin, cDir, label, func() error {
		// Fail fast. The scan verifies an endpoint inside its own netstack, which
		// says nothing about whether mihomo's outbound can actually forward
		// through it — and a dead underlay must cost seconds, not the whole
		// Psiphon tunnel wait. Probe the underlay inbound once before Psiphon.
		under := underlaySocksPort(opts.mixedPort)
		if err := probeUnderlaySocks(ctx, under, underlayProbeTimeout); err != nil {
			return fmt.Errorf("underlay 数据面不可用 (socks 127.0.0.1:%d): %w", under, err)
		}
		stageMsg(fmt.Sprintf("[%s] underlay 数据面可用，启动 Psiphon（上游 %s）…", label, l.Upstream))
		if err := ps.Start(ctx, l); err != nil {
			return fmt.Errorf("psiphon start: %w", err)
		}
		if err := ps.WaitForSocks(ctx, psiphonSocksWait); err != nil {
			return fmt.Errorf("psiphon socks not ready: %w", err)
		}
		stageMsg(fmt.Sprintf("[%s] Psiphon SOCKS 127.0.0.1:%d 就绪，等待隧道…", label, ps.Port()))
		if err := ps.WaitForTunnel(ctx, psiphonTunnelWait); err != nil {
			return err
		}
		stageMsg(fmt.Sprintf("[%s] Psiphon 隧道已建立", label))
		return nil
	})
	if err != nil {
		_ = ps.Stop()
		return clientState{}, err
	}
	// Give Psiphon another draw when it landed on an unusably slow server: the
	// exit alone decides its throughput (measured spread ~150–700 KB/s behind the
	// same underlay). A restart reuses the SAME SOCKS port, so mihomo's rendered
	// config keeps pointing at it. Slow-but-working is accepted, never failed.
	for attempt := 0; ; attempt++ {
		bps := measureDownBps(opts.mixedPort, psiphonSpeedProbeBytes, psiphonSpeedProbeTimeout)
		if bps <= 0 {
			break
		}
		stageMsg(fmt.Sprintf("[%s] Psiphon 出口速度 ≈ %d KB/s", label, bps/1024))
		if bps >= psiphonMinBps || attempt >= psiphonSpeedRetries {
			break
		}
		stageMsg(fmt.Sprintf("[%s] 出口过慢（<%d KB/s），重启 Psiphon 换服务器…", label, psiphonMinBps/1024))
		if serr := ps.Stop(); serr != nil {
			break
		}
		if serr := ps.Start(ctx, l); serr != nil {
			break
		}
		if serr := ps.WaitForSocks(ctx, psiphonSocksWait); serr != nil {
			break
		}
		if serr := ps.WaitForTunnel(ctx, psiphonTunnelWait); serr != nil {
			break
		}
	}
	// startAndVerify already proved a real request completed through the mixed
	// port (which exits via Psiphon) — record that as the terminal lifecycle
	// state, distinct from "SOCKS up" and "tunnel established".
	ps.MarkRealTrafficReady()
	// Refresh the egress-region list from the server entries Psiphon just
	// downloaded, once per connect. If the datastore is still locked by the
	// live process this silently no-ops; Stop() retries after exit.
	refreshPsiphonRegionsFromDataStore(l.DataDir)
	// Proto stays the base protocol (A1): the exit switch lives in PsiphonMode,
	// so a "WG" session with Psiphon on is Proto=wg + PsiphonMode=true, never a
	// fabricated "Psiphon" protocol that health/repair would mis-route.
	state.PsiphonMode = true
	state.PsiphonPID = ps.PID()
	state.PsiphonSocksPort = ps.Port()
	state.PsiphonRegion = l.EgressRegion
	return state, nil
}

// underlayProbeHost is an IP literal on purpose: the probe must not depend on
// the tunnel's DNS while the tunnel is still warming up. Cloudflare's 1.1.1.1
// answers HTTP on port 80 with a redirect, which is enough to prove a packet
// made the round trip.
const underlayProbeHost = "1.1.1.1:80"

// probeUnderlaySocks proves the underlay carries data end to end. A cold
// WireGuard/AWG tunnel drops the first trigger packet and needs a retry, so a
// single attempt is not evidence of a dead endpoint: retry inside timeout.
func probeUnderlaySocks(ctx context.Context, port int, timeout time.Duration) error {
	if port <= 0 {
		return fmt.Errorf("underlay socks 端口未知")
	}
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			if lastErr != nil {
				return fmt.Errorf("underlay 无响应（基础协议 outbound 未承载流量）: %w", lastErr)
			}
			return fmt.Errorf("underlay 无响应（基础协议 outbound 未承载流量）")
		}
		attempt := remaining
		if attempt > 4*time.Second {
			attempt = 4 * time.Second
		}
		err := probeUnderlayOnce(ctx, port, attempt)
		if err == nil {
			return nil
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func probeUnderlayOnce(ctx context.Context, port int, timeout time.Duration) error {
	conn, err := socks5Dial(ctx, port, underlayProbeHost, timeout)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	host, _, _ := net.SplitHostPort(underlayProbeHost)
	if _, err := fmt.Fprintf(conn, "GET / HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", host); err != nil {
		return fmt.Errorf("underlay 写入失败: %w", err)
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return fmt.Errorf("underlay 无响应（基础协议 outbound 未承载流量）: %w", err)
	}
	if !strings.HasPrefix(line, "HTTP/") {
		return fmt.Errorf("underlay 响应异常: %q", strings.TrimSpace(line))
	}
	return nil
}

// socks5Dial opens a no-auth SOCKS5 connection through the localhost SOCKS at
// socksPort to addr ("host:port"), sending the host as a domain name so the exit
// resolves it (SOCKS5h) — the probe then never depends on the host's resolver.
func socks5Dial(ctx context.Context, socksPort int, addr string, timeout time.Duration) (net.Conn, error) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("probe addr %q: %w", addr, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return nil, fmt.Errorf("probe addr %q: %w", addr, err)
	}
	if host == "" || len(host) > 255 {
		return nil, fmt.Errorf("probe host %q invalid", host)
	}
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(socksPort)))
	if err != nil {
		return nil, fmt.Errorf("连接 underlay SOCKS 失败: %w", err)
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))
	// Greeting: VER=5, NMETHODS=1, METHODS=[0x00] (no auth).
	if _, err := conn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		conn.Close()
		return nil, err
	}
	var greeting [2]byte
	if _, err := io.ReadFull(conn, greeting[:]); err != nil {
		conn.Close()
		return nil, fmt.Errorf("underlay SOCKS 无响应: %w", err)
	}
	if greeting[0] != 0x05 || greeting[1] != 0x00 {
		conn.Close()
		return nil, fmt.Errorf("underlay SOCKS 未接受无认证 (% x)", greeting[:])
	}
	// CONNECT host:port. IP literals use ATYP 0x01/0x04 so the probe never
	// asks the tunnel's DNS to resolve an address it already has; names keep
	// the original SOCKS5h behaviour.
	var req []byte
	if addr, aerr := netip.ParseAddr(host); aerr == nil {
		if addr.Is4() {
			req = []byte{0x05, 0x01, 0x00, 0x01}
			a := addr.As4()
			req = append(req, a[:]...)
		} else {
			req = []byte{0x05, 0x01, 0x00, 0x04}
			a := addr.As16()
			req = append(req, a[:]...)
		}
	} else {
		req = []byte{0x05, 0x01, 0x00, 0x03, byte(len(host))}
		req = append(req, host...)
	}
	req = append(req, byte(port>>8), byte(port))
	if _, err := conn.Write(req); err != nil {
		conn.Close()
		return nil, err
	}
	var head [4]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		conn.Close()
		return nil, fmt.Errorf("underlay CONNECT 无响应: %w", err)
	}
	if head[1] != 0x00 {
		conn.Close()
		return nil, fmt.Errorf("underlay 拒绝 CONNECT (SOCKS code %d)", head[1])
	}
	// Drain the bound address that follows the reply head.
	var skip int
	switch head[3] {
	case 0x01:
		skip = 4 + 2
	case 0x04:
		skip = 16 + 2
	case 0x03:
		var l [1]byte
		if _, err := io.ReadFull(conn, l[:]); err != nil {
			conn.Close()
			return nil, err
		}
		skip = int(l[0]) + 2
	default:
		conn.Close()
		return nil, fmt.Errorf("underlay 响应地址类型未知 (%d)", head[3])
	}
	if _, err := io.ReadFull(conn, make([]byte, skip)); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// startAndVerify renders the config for one endpoint, starts the core, and
// proves the tunnel passes traffic through the local mixed port — all BEFORE
// the system proxy is touched, so the host is never pointed at a tunnel that
// does not pass traffic. Only after the data plane is verified is the proxy
// set (and a blocked proxy edit degrades to a warning, never a teardown of a
// working tunnel). On verification failure the core is stopped and nothing
// host-side was mutated, so the candidate loop retries on a clean machine.
// The optional afterReady hook runs once the core is listening but before the
// data plane is verified: the Psiphon exit uses it to bring its sidecar up (and
// wait for a real tunnel) so the verification below already exercises the final
// egress. Every non-Psiphon caller passes nil and the flow is unchanged.
func startAndVerify(ctx context.Context, opts options, ce cachedEndpoint, run protoRun, bin, cDir, label string, afterReady func() error) (clientState, error) {
	// Last gate before anything is rendered. The build ships no device identity,
	// so a repair in a process that never connected (app restarted with
	// auto-repair) must not write an empty private key into a config that then
	// looks valid and passes nothing.
	if err := validateAccountFor(opts); err != nil {
		return clientState{}, err
	}
	// 链式健康修复绕过 runConnectInner，且扫描会释放 outer；渲染前再次
	// 确认外层描述存在，保证生成的是两个 dialer-proxy 出站而非单层承运者。
	if err := ensureOuterForRender(opts); err != nil {
		return clientState{}, err
	}
	// Capability-gate the performance tunings before rendering: enable the
	// additive globals only if this core parses them, and fall back to the
	// shipped gvisor/bbr when a chosen ip-stack/cc override is unsupported.
	resolveTuning(&opts, bin, cDir)
	// Bypass mainland is the one preset that needs geodata to parse. A file
	// that passes the size floor but was truncated (an interrupted download, a
	// half-written copy) makes mihomo exit with "invalid wire-format data"
	// before the TUN adapter is ever created. Catch it here with a message the
	// user can act on, instead of letting the core die and reporting "not
	// ready".
	if opts.proxyMode == modeBypass {
		if err := core.GeoDataValidCached(cDir); err != nil {
			return clientState{}, fmt.Errorf("「绕过大陆」需要的 Geo 数据损坏：%w。请在设置页重新选择「绕过大陆」以下载修复", err)
		}
	}
	if opts.tunMode && opts.tunDevice == "" {
		// The stable name maps to one wintun device that sessions reuse. A
		// crash leaves that device behind as a phantom node, and the next
		// CreateAdapter on the same name fails with 0xC0000035 — the very
		// collision that made older builds mint a new name per connect and
		// accumulate adapters. Clear the orphan first, then reuse the name.
		opts.tunDevice = newTunDeviceName()
		if core.IsElevated() {
			if n, err := core.CleanStaleWintun(); err != nil {
				// Removal can legitimately fail; the tunnel attempt below is
				// what decides whether it actually matters.
				log.Printf("[connect] tun cleanup before connect: removed %d, still failing: %v", n, err)
			} else if n > 0 {
				log.Printf("[connect] tun cleanup before connect: removed %d stale adapter(s), reusing %q", n, opts.tunDevice)
			}
		}
	}
	stageMsg(fmt.Sprintf("[%s] 分流预设=%s，TUN=%v device=%s", label, opts.proxyMode, opts.tunMode, opts.tunDevice))
	// The panel is in-memory; this line is what makes a later "分流没生效"
	// report answerable from xehn.log instead of guesswork. dns= records which
	// resolver answers which half: "split" means mainland names go to a
	// domestic resolver and everything else leaves through the exit, so a
	// "domestic sites are slow" report can be checked against the actual mode
	// instead of the settings page.
	dnsMode := "single"
	if opts.proxyMode == modeBypass && geoDataReady() {
		cn := "none"
		if list := domesticDNSList(opts); len(list) > 0 {
			cn = list[0]
		}
		dnsMode = fmt.Sprintf("split(cn=%s intl=%s#%s)", cn, foreignDoH(opts, ""), dnsEgressGroup(opts))
	}
	log.Printf("[connect] preset=%s tun=%v device=%s dns=%s", opts.proxyMode, opts.tunMode, opts.tunDevice, dnsMode)
	configYAML, err := renderClientConfig(opts, ce, run)
	if err != nil {
		return clientState{}, err
	}
	c, err := core.New(core.Config{
		BinaryPath: bin,
		WorkDir:    cDir,
		MixedPort:  opts.mixedPort,
		APIPort:    opts.apiPort,
		TUN:        opts.tunMode,
		// A coreLog is attached only by the GUI (its log panel tee): that is
		// exactly the session type whose core must die with the client. The
		// CLI connect returns and leaves the core serving on purpose.
		TieCoreToClient: opts.coreLog != nil,
		LogWriter:       opts.coreLog,
	})
	if err != nil {
		return clientState{}, err
	}
	if c.Running() {
		return clientState{}, fmt.Errorf("core already running - disconnect first")
	}
	stageMsg(fmt.Sprintf("[%s] 生成并写入 Clash 配置…", label))
	if err := c.WriteConfig(configYAML); err != nil {
		return clientState{}, err
	}
	stageMsg(fmt.Sprintf("[%s] 启动 Clash 核心…", label))
	if err := c.Start(); err != nil {
		return clientState{}, err
	}
	stageMsg(fmt.Sprintf("[%s] Core 已启动 (PID=%d)，等待隧道就绪…", label, c.PID()))
	waitFor := 15 * time.Second
	if opts.psiphonMode {
		// mihomo binds its local mixed/API ports in ~1s; Psiphon's own
		// readiness is awaited separately in connectPsiphonOn's hook.
		waitFor = 8 * time.Second
	}
	waitCtx, cancel := context.WithTimeout(ctx, waitFor)
	defer cancel()
	if err := c.WaitReady(waitCtx); err != nil {
		_ = c.Stop()
		// A crash carries an actionable cause; say it here rather than leaving
		// the user with "not ready" five times in a row.
		var crash *core.CrashError
		if errors.As(err, &crash) {
			stageMsg(fmt.Sprintf("[%s] %s", label, crash.Hint()))
		}
		return clientState{}, err
	}
	if opts.tunMode {
		// WaitReady 只看 REST API；mihomo 可能在 WinTUN 尚未创建时就开始响应。
		// 此时提前预热会完成握手，但随后的 HTTPS 验证与失败停止会打断核心
		// 自己的 Wintun 冲突重试。必须先确认接口与默认路由真实就绪。
		stageMsg(fmt.Sprintf("[%s] 等待 TUN 适配器 %s 与默认路由就绪…", label, opts.tunDevice))
		tunCtx, cancelTun := context.WithTimeout(ctx, tunAdapterReadyWait)
		tunErr := waitForRunningTunAdapter(tunCtx, opts.tunDevice)
		cancelTun()
		if tunErr != nil {
			_ = c.Stop()
			return clientState{}, fmt.Errorf("TUN 适配器未就绪: %w", tunErr)
		}
	}
	stageMsg(fmt.Sprintf("[%s] 隧道就绪，开始数据面验证…", label))
	if afterReady != nil {
		if err := afterReady(); err != nil {
			_ = c.Stop()
			return clientState{}, err
		}
	}
	// The chained openvpn outbound handshakes lazily on its first dial and
	// outlives the inbound's 5s dial timeout, so the tunnel is warmed up with
	// repeated requests before verifyTunnel judges it. A relay that cannot link
	// within the window is a dead candidate, not a slow one.
	if opts.openvpnMode {
		// The window shrinks once this run has proof that the path works: a
		// relay that stays silent after another one answered is dead, and the
		// full window would only make the connect look slow. See
		// openvpnProvenWarmupWindow.
		warmWindow := openvpnWarmupWindow
		if opts.openvpnWarmupBudget > 0 && opts.openvpnWarmupBudget < warmWindow {
			warmWindow = opts.openvpnWarmupBudget
		}
		stageMsg(fmt.Sprintf("[%s] 预热 OpenVPN 中继（握手窗口 %s）…", label, warmWindow))
		warmCtx, cancelWarm := context.WithCancel(ctx)
		// Both select arms return or continue past this block; without a defer
		// the watcher's context stayed live on the success path (and on the
		// handshake-timeout path), leaking a goroutine per failed relay.
		defer cancelWarm()
		fatalCh, stopWatch := watchOpenVPNLogs(warmCtx, opts.apiPort)
		warmDone := make(chan error, 1)
		go func() { warmDone <- warmupOpenVPN(warmCtx, opts.mixedPort, opts.apiPort, label, warmWindow) }()
		select {
		case werr := <-warmDone:
			stopWatch()
			if werr != nil {
				_ = c.Stop()
				return clientState{}, werr
			}
		case reason := <-fatalCh:
			// AUTH_FAILED is terminal for this relay: retrying the same node
			// only spends the rest of the window before rotating anyway.
			cancelWarm()
			stopWatch()
			_ = c.Stop()
			return clientState{}, &authRejectError{reason: reason}
		}
	}

	// mihomo listening says nothing about the tunnel: with a dead endpoint the
	// proxy accepts CONNECT, the dial through the dark tunnel times out, and
	// every page fails. Only completed round-trips through the mixed port
	// (HTTPS, DNS via the hostname, optional IPv6, exit IP) prove it. The
	// system proxy is still untouched here — a failed candidate leaves no
	// host mutation to undo.
	probe, perr := verifyTunnel(opts, func(msg string) { stageMsg(fmt.Sprintf("[%s] %s", label, msg)) })
	if perr != nil {
		_ = c.Stop()
		verr := fmt.Errorf("数据面验证失败: %w", perr)
		if opts.openvpnMode {
			return clientState{}, &openvpnPostHandshakeError{err: verr}
		}
		return clientState{}, verr
	}

	// A relay that passed every data-plane check can still be unusable: the
	// verification transfer also measured its throughput, and a VPN Gate relay
	// under the floor makes every page crawl. Remember the measurement for the
	// picker's ranking, then rotate — bounded by the loop, so a network where
	// every relay is slow still ends connected instead of failing.
	if opts.openvpnMode && opts.openvpnNode != nil && probe.MeasuredBps > 0 {
		bps := probe.MeasuredBps
		rememberVPNGateSpeed(opts.openvpnNode.id(), bps)
		stageMsg(fmt.Sprintf("[%s] 出口实测速度 ≈ %d KB/s", label, bps/1024))
		// A pinned relay is the user's choice: report its speed, never rotate
		// away from it on speed alone. Say why it is slow when it is, though —
		// otherwise "为什么这么慢" has no answer in the log.
		if opts.openvpnNodePin != "" && bps < openvpnMinBps {
			stageMsg(fmt.Sprintf("[%s] 固定节点偏慢（≈%d KB/s，低于 %d KB/s）；取消固定可自动选更快的出口",
				label, bps/1024, openvpnMinBps/1024))
		}
		if opts.openvpnSpeedGate && opts.openvpnNodePin == "" && bps < openvpnMinBps {
			if !opts.openvpnAcceptSlow {
				_ = c.Stop()
				return clientState{}, &slowRelayError{bps: bps}
			}
			stageMsg(fmt.Sprintf("[%s] 出口偏慢（低于 %d KB/s），但已无更快的候选，保留当前连接", label, openvpnMinBps/1024))
		}
	}

	// A plain WARP/MASQUE endpoint can pass the small payload check yet
	// deliver only a few tens of KB/s. The picker ranked it by ping alone,
	// so rotate to another cached endpoint instead of calling that a usable
	// connection. Bounded: after warpSpeedRetries rejects the rest of the
	// candidates are accepted, so a genuinely slow network still connects.
	if opts.speedGate && !opts.openvpnMode && !opts.psiphonMode &&
		opts.pick == "" && !opts.acceptSlowWarp &&
		probe.MeasuredBps > 0 && probe.MeasuredBps < warpMinBps {
		bps := probe.MeasuredBps
		// A 128 KiB probe sits inside TCP slow start; a healthy endpoint can
		// look slow there. Confirm with a larger transfer on the now-warm
		// tunnel before giving up on a working endpoint.
		if confirm := measureDownBps(opts.mixedPort, warpConfirmBytes, warpConfirmTimeout); confirm >= warpMinBps {
			bps = confirm
			probe.MeasuredBps = confirm
			stageMsg(fmt.Sprintf("[%s] 复测下行 ≈ %d KB/s，端点正常", label, confirm/1024))
		} else {
			if confirm > 0 {
				bps = confirm
			}
			stageMsg(fmt.Sprintf("[%s] 下行实测 ≈ %d KB/s，低于 %d KB/s，换端点…", label, bps/1024, warpMinBps/1024))
			_ = c.Stop()
			return clientState{}, &slowWarpError{bps: bps}
		}
	}
	if probe.MeasuredBps > 0 {
		stageMsg(fmt.Sprintf("[%s] 下行实测 ≈ %d KB/s", label, probe.MeasuredBps/1024))
	}

	// 面向用户的会话名必须保留 wwarp/masque-mm，不能用实际渲染的承运协议
	// wg/awg/masque 覆盖，否则下一次健康修复会把两层会话误认成单层。
	protoName := run.name
	if opts.sessionProto != "" {
		protoName = opts.sessionProto
	} else if opts.through != "" {
		// 兼容未经过 runConnectInner/修复入口的旧调用：两层都是 masque 时
		// 识别为 masque-mm，其余 through 会话按历史语义识别为 GOOL。
		if run.isMASQUE() && outer != nil && outer.run.isMASQUE() {
			protoName = protoMASQUEMASQUE
		} else {
			protoName = protoWWarp
		}
	}
	// ce.Country/Colo describe the WARP *carrier* (usually US). For a
	// two-axis session (Psiphon / VPN Gate exit) the user-facing exit is a
	// different country: seeding the carrier geo is exactly what makes the
	// flag show US first and GB later. Leave those fields to the exit probe.
	country, colo, city := ce.Country, ce.Colo, ce.NodeCity
	if opts.psiphonMode || opts.openvpnMode {
		country, colo, city = "", "", ""
	}
	state := clientState{
		Proto:     protoName,
		Endpoint:  ce.Endpoint,
		Country:   country,
		Colo:      colo,
		NodeCity:  city,
		LatencyMS: ce.EpPingMS,
		TunLatMS:  ce.TunPingMS,
		Connected: true,
		MixedPort: opts.mixedPort,
		APIPort:   opts.apiPort,
		CorePID:   c.PID(),
		TUN:       opts.tunMode,
		TunDevice: opts.tunDevice,
		AllowLan:  opts.allowLan,
		Family:    opts.ipFamily(),
		NoProxy:   opts.noProxy,
		StartedAt: time.Now().Format(time.RFC3339),
		// Recorded so a health repair rebuilds the same session, not a default
		// one: see clientState.ProxyMode.
		ProxyMode:    opts.proxyMode,
		DNS:          opts.dns,
		DNSLeak:      opts.dnsLeak,
		DomainDirect: strings.Join(opts.domainDirect, ","),
		DomainProxy:  strings.Join(opts.domainProxy, ","),
	}
	// 外层端点可能已从首选换成另一个可用边；保存实际承载值而不是 opts 中
	// 最初的值。自动/固定标记决定修复时能否重新选择外层。
	recordChainPlan(&state, opts, run.name)
	state.MeasuredBps = probe.MeasuredBps
	// The exit descriptor travels in state: health repair rebuilds the session
	// from state.json alone, and without the relay it would silently drop the
	// OpenVPN exit and reconnect to the bare underlay.
	//
	// It also carries the exit's own geo, because ce.Country/ce.Colo describe
	// the WARP *carrier*. When the probe below only reaches an IP echo (VPN
	// Gate exits occasionally cannot reach Cloudflare), leaving the carrier's
	// country in place painted the underlay's flag on the home page while the
	// exit was Thai.
	if opts.openvpnMode && opts.openvpnNode != nil {
		node := *opts.openvpnNode
		state.OpenVPNMode = true
		state.OpenVPNRegion = opts.openvpnRegion
		state.OpenVPNNode = &node
		if cc := strings.ToUpper(node.CountryShort); cc != "" {
			state.Country = cc
		}
		state.Colo = ""
		state.NodeCity = ""
	}
	// The exit IP may legitimately stay empty when every probe URL refuses
	// this egress (CN nodes 403 speed.cloudflare.com): the round-trip itself
	// proved the tunnel. The status loop keeps filling the fields in live.
	state.ExitIP = probe.ExitIP
	state.ExitIPv6 = probe.ExitIPv6
	if probe.Country != "" {
		state.Country = probe.Country
	}
	if probe.Colo != "" {
		state.Colo = probe.Colo
	}
	if probe.NodeCity != "" {
		state.NodeCity = probe.NodeCity
	}

	// 数据面已经证明可用，现在才允许接管宿主机。TUN 不改 WinINET，由虚拟网卡
	// 与路由承载流量；-no-proxy 则要求应用自行指向 mixed-port。
	// 最后一个检查点：如果用户在验证期间取消，绝不能在此时把宿主机指向一个
	// 用户已经放弃的会话；直接返回取消错误，由调用方停止核心并清理。
	if err := ctx.Err(); err != nil {
		return clientState{}, err
	}
	proxyErr := ""
	if !opts.tunMode && !opts.noProxy {
		stageMsg(fmt.Sprintf("[%s] 数据面验证通过，设置系统代理…", label))
		snap, err := core.SetSystemProxy(opts.mixedPort)
		if err != nil && proxyHelperAllowed() {
			// 某些安全软件会拦截普通权限下的全部写入路径；改由一次 UAC 授权的
			// 后台助手完成，同会话后续的切换、断开和退出就不再反复弹窗。
			stageMsg(fmt.Sprintf("[%s] 代理写入被拦截，启动后台授权服务（仅本次需要 UAC 确认）…", label))
			if herr := core.SetSystemProxyElevated(opts.mixedPort); herr == nil {
				err = nil
			} else {
				stageMsg(fmt.Sprintf("[%s] 后台授权失败: %v", label, herr))
			}
		}
		if err != nil {
			// 核心与最终出口已经承载真实流量，不因宿主机代理写入失败而拆掉
			// 可用隧道；但必须把接管结论标为降级并保留原因，供界面显示“直连中”。
			proxyErr = err.Error()
			state.ProxyWarn = proxyErr
			stageMsg(fmt.Sprintf("[%s] 系统代理设置被拦截：请手动把系统/浏览器代理指向 127.0.0.1:%d", label, opts.mixedPort))
		} else if raw, err := json.Marshal(snap); err == nil {
			state.ProxySnap = raw
		}
	}
	tunLogErr := opts.tunMonitor.failureLine()
	tunAdapterErr := ""
	dnsGuardErr := ""
	if opts.tunMode {
		// mihomo 把 TUN 创建失败当成非致命错误，仍会继续服务 mixed-port。
		// 因此必须独立确认操作系统里确实有本次命名的 Started WinTUN 适配器。
		if tunLogErr == "" {
			if err := verifyRunningTunAdapter(opts.tunDevice); err != nil {
				tunAdapterErr = err.Error()
			}
		}
		// TUN 已接管 IP 流量，但 Windows 仍可能直接询问物理网卡上的 ISP DNS。
		// 启用防漏时必须等守护真实成功；失败或残留 IPv6 解析器都只算降级接管。
		if dnsLeakProtected(opts) {
			if err := guardHostDNS(opts.tunDevice); err != nil {
				dnsGuardErr = err.Error()
				stageMsg(fmt.Sprintf("[%s] DNS 守护失败：%v", label, err))
			} else {
				stageMsg(fmt.Sprintf("[%s] DNS 守护：%s", label, dnsGuardSummary()))
			}
		}
	}
	decision := classifyHostCapture(hostCaptureInput{
		tunMode:       opts.tunMode,
		noProxy:       opts.noProxy,
		proxyErr:      proxyErr,
		tunLogErr:     tunLogErr,
		tunAdapterErr: tunAdapterErr,
		dnsGuardErr:   dnsGuardErr,
	})
	state.CaptureReady = decision.ready
	state.CaptureWarn = decision.warn
	if decision.ready {
		stageMsg(fmt.Sprintf("[%s] 宿主机接管已确认", label))
	} else {
		stageMsg(fmt.Sprintf("[%s] 隧道已验证，但宿主机未完全接管：%s", label, decision.warn))
	}
	return state, nil
}

// markEndpointDead persists a tunnel-verification failure in the scan cache so
// later connects skip straight past the endpoint instead of timing out on it
// again. Endpoints CF has silenced for this network only recover on a fresh
// scan, which is also the only thing that un-does the mark.
func markEndpointDead(opts options, ce cachedEndpoint) {
	store, err := cache.Open(cache.Options{TTL: scanTTL})
	if err != nil {
		return
	}
	// 失效端点必须写回与本次扫描完全相同的协议组合；否则嵌套扫描淘汰的
	// 只可能是别的组合，当前组合下次仍会挑中同一个坏点。
	id := scanIdentityForOptions(opts, scanFamilyV6())
	cs, ok := loadCachedScan(store, id)
	if !ok {
		return
	}
	changed := false
	for i := range cs.Results {
		if cs.Results[i].Endpoint == ce.Endpoint && cs.Results[i].Working {
			cs.Results[i].Working = false
			changed = true
		}
	}
	if !changed {
		return
	}
	putCachedScan(store, id, cs)
}

// pickOuterEndpoint resolves the outer carrier endpoint for a WARP-in-WARP
// connect: it runs (or loads) the ordinary cached scan for the outer protocol
// and returns its best working endpoint. The outer half of a chain is just a
// plain tunnel, so its scan is the plain one — never the chained scan, which
// is what the inner half uses.
func outerEndpointScanOptions(opts options) options {
	outerOpts := opts
	outerOpts.proto = opts.outerProto
	outerOpts.sessionProto = opts.outerProto
	outerOpts.outerProto = ""
	outerOpts.innerProto = ""
	outerOpts.through = ""
	// 重新扫描重试必须连同外层一起刷新，否则同一个已失效的外层会从旧缓存
	// 被重新选中，内层再怎么换端点也无法恢复。
	outerOpts.scanNow = opts.scanNow
	outerOpts.pick = ""
	return outerOpts
}

func pickOuterEndpoint(ctx context.Context, opts options) (string, error) {
	outerOpts := outerEndpointScanOptions(opts)
	results, _, err := runCachedScan(ctx, outerOpts)
	if err != nil {
		return "", fmt.Errorf("outer endpoint scan failed: %w", err)
	}
	best, ok := pickBest(results)
	if !ok {
		return "", fmt.Errorf("%w: no working outer endpoint for %s", errNoEndpointResource, opts.outerProto)
	}
	return best.Endpoint, nil
}

// restoreHostProxy puts WinINET back the way it was before the session, and
// falls back to simply switching it off when no snapshot was persisted: a
// connect that died before saving one still left the proxy pointing at a port
// that is about to stop listening, and "no internet after quitting" is exactly
// that leftover.
func restoreHostProxy(state clientState) {
	if state.TUN || state.NoProxy {
		return
	}
	var snap core.ProxySnapshot
	if len(state.ProxySnap) > 0 && json.Unmarshal(state.ProxySnap, &snap) == nil {
		err := core.UnsetSystemProxy(&snap)
		if err == nil {
			return
		}
		if proxyHelperAllowed() && core.RestoreSystemProxyElevated(&snap) == nil {
			return
		}
		fmt.Fprintln(os.Stderr, errPal.warn("restore system proxy: "+err.Error()))
	} else if core.SystemProxyEnabledAt(state.MixedPort) {
		// No snapshot: the proxy is ours, so switch it off rather than leave the
		// host pointed at a dead port.
		off := &core.ProxySnapshot{}
		if err := core.UnsetSystemProxy(off); err != nil {
			if proxyHelperAllowed() {
				_ = core.RestoreSystemProxyElevated(off)
			}
			fmt.Fprintln(os.Stderr, errPal.warn("clear system proxy: "+err.Error()))
		}
	}
	if core.SystemProxyEnabledAt(state.MixedPort) {
		// Restoring the snapshot is not enough when the snapshot itself points at
		// our own mixed port: that happens when a previous exit failed to clean
		// up, so every later connect records the dead proxy as "what the user
		// had" and faithfully restores it. Force it off instead of only warning —
		// a leftover proxy is the "closed the app and now nothing loads" report,
		// and a warning the user never sees does not fix their browser.
		off := &core.ProxySnapshot{}
		if err := core.UnsetSystemProxy(off); err != nil {
			if proxyHelperAllowed() {
				_ = core.RestoreSystemProxyElevated(off)
			}
			fmt.Fprintln(os.Stderr, errPal.warn("clear system proxy: "+err.Error()))
		}
	}
	if core.SystemProxyEnabledAt(state.MixedPort) {
		fmt.Fprintln(os.Stderr, errPal.warn(fmt.Sprintf(
			"系统代理仍指向 127.0.0.1:%d，请手动关闭系统代理，或以管理员身份运行本程序后断开", state.MixedPort)))
	}
}

// clearProxyIfOurs is the state-less fallback: with no state file there is no
// snapshot to restore, but a host proxy still pointing at our port has to go.
// Covers every port this install could have used (the configured one and the
// default), so a hand-edited port does not escape the cleanup.
func clearProxyIfOurs(ports ...int) {
	for _, port := range ports {
		if port <= 0 || !core.SystemProxyEnabledAt(port) {
			continue
		}
		off := &core.ProxySnapshot{}
		if err := core.UnsetSystemProxy(off); err != nil {
			if proxyHelperAllowed() {
				_ = core.RestoreSystemProxyElevated(off)
			}
			fmt.Fprintln(os.Stderr, errPal.warn("clear system proxy: "+err.Error()))
			return
		}
	}
}

// disconnect stops the core and restores the system proxy.
// coreBinaryPath resolves the bundled core, for the program-level firewall rule
// that stops Windows asking "allow mihomo.exe?" on the first shared connect.
func coreBinaryPath(opts options) string {
	if opts.corePath != "" {
		return opts.corePath
	}
	cDir, err := coreDir()
	if err != nil {
		return ""
	}
	return core.CoreInDir(cDir)
}

func runDisconnectCmd(ctx context.Context, opts options) error {
	state, err := loadState()
	if err != nil {
		// No state file means no snapshot, but the host proxy may still point at
		// this client's port from a session that died badly. Clean it anyway:
		// returning here is what left users with a dead proxy and no internet.
		ports := []int{opts.mixedPort, core.DefaultMixedPort}
		if s := loadSettings(); s.MixedPort > 0 {
			ports = append(ports, s.MixedPort)
		}
		clearProxyIfOurs(ports...)
		restoreHostDNS()
		return err
	}
	cDir, err := coreDir()
	if err != nil {
		return err
	}
	bin := core.CoreInDir(cDir)
	if opts.corePath != "" {
		bin = opts.corePath
	}
	c, err := core.New(core.Config{
		BinaryPath: bin,
		WorkDir:    cDir,
		MixedPort:  state.MixedPort,
		APIPort:    state.APIPort,
		TUN:        state.TUN,
	})
	if err != nil {
		return err
	}
	// The host proxy goes first. It is a local registry write, and leaving it
	// pointing at a mixed port whose core is about to die is the failure users
	// actually feel — every page times out until they find the Windows proxy
	// settings. Restoring before the process kills means a wedged kill (or the
	// caller's timeout) cannot strand it.
	restoreHostProxy(state)
	// The resolver guard goes back with the proxy, before the core is killed:
	// leaving the adapters pointed at a tunnel that is about to disappear is the
	// "no internet after quitting" report.
	restoreHostDNS()

	if state.CorePID > 0 {
		// The core was started by an earlier connect (CLI: a different process,
		// GUI: a different Core instance), so only the recorded pid can reach
		// it. The image path is verified before the kill: a reused pid must
		// never take an unrelated process down with it.
		if err := core.KillByPID(state.CorePID, bin); err != nil {
			fmt.Fprintln(os.Stderr, errPal.warn(err.Error()))
		}
	} else if err := c.Stop(); err != nil {
		fmt.Fprintln(os.Stderr, errPal.warn("stop core: "+err.Error()))
	}
	// The recorded pid is only ONE core. Every connect retry, every health
	// repair and every OpenVPN/latency probe starts its own, and a session that
	// went through several of those leaves the earlier ones running — the
	// "tray exit left a dozen mihomo processes" report. They are all the same
	// image in the same core directory, and KillStaleCores re-checks each image
	// path before touching it, so this cannot reach another program's mihomo.
	if n := core.KillStaleCores(bin); n > 0 {
		fmt.Fprintln(os.Stderr, errPal.ok(fmt.Sprintf("cleaned up %d stray core process(es)", n)))
	}
	// Stop the external Psiphon process before restoring the host proxy, so no
	// traffic is left pointing at a dead localhost SOCKS listener.
	if state.PsiphonMode && state.PsiphonPID > 0 {
		if pexe, perr := resolvePsiphonExe(opts, cDir); perr == nil {
			if kerr := core.KillByPID(state.PsiphonPID, pexe); kerr != nil {
				fmt.Fprintln(os.Stderr, errPal.warn("stop psiphon: "+kerr.Error()))
			}
		} else {
			fmt.Fprintln(os.Stderr, errPal.warn("psiphon exe not found: "+perr.Error()))
		}
	}
	state.Connected = false
	// 隧道断开后，上一次会话的宿主机接管结论也失效，避免旧降级原因或旧的
	// “已接管”标记被后续状态读取误用。
	state.CaptureReady = false
	state.CaptureWarn = ""
	// 链拓扑只属于已结束的会话，断开时一并清除，避免下次读取旧外层端点。
	state.OuterProto = ""
	state.InnerProto = ""
	state.OuterEndpoint = ""
	state.OuterAutoPicked = false
	// The recorded core is gone now; zero the pid so a later connect does not
	// "kill" it again (KillByPID treats an already-dead pid as success, which
	// printed a misleading "killed stale core" line on every connect).
	state.CorePID = 0
	state.PsiphonMode = false
	state.PsiphonPID = 0
	state.PsiphonSocksPort = 0
	// The OpenVPN exit is part of the same session: clearing it here is what
	// keeps a later health repair or reconnect from resurrecting a relay the
	// user already disconnected.
	state.OpenVPNMode = false
	state.OpenVPNRegion = ""
	state.OpenVPNNode = nil
	state.TunDevice = ""
	_ = saveState(state)
	// The core is stopped, so nothing holds the tunnel adapter open any more.
	// Closing a wintun handle leaves the device installed (measured), so
	// without this the disconnect still adds one 本地连接 N to Network
	// Connections. Must come after the kill, never before.
	reapOwnTunAdapters()
	fmt.Fprintln(os.Stderr, errPal.ok("disconnected"))
	return nil
}

// runStatusCmd reports the recorded connection plus whether it is actually
// carrying traffic right now. A recorded state alone is not evidence of
// anything: an endpoint torn down after connect leaves connected:true in the
// file while every page the user opens times out, which is exactly the report
// this command must never give.
func runStatusCmd(ctx context.Context, opts options) error {
	state, err := loadState()
	if err != nil {
		return err
	}
	// A live run can report the current exit even if state was lost.
	if state.Connected && state.MixedPort > 0 {
		// A connected session must never be left unattended, and status is the
		// one command run against a session that may have gone wrong: if the
		// guard is gone (killed, crashed, its claim stale), a successor starts
		// here. No-op when the session already has an owner.
		ensureSessionGuard(state)
		if probe, perr := fetchSessionProbe(state.MixedPort, state.Family); perr == nil {
			state.ExitIP = probe.ExitIP
			if probe.ExitIPv6 != "" {
				state.ExitIPv6 = probe.ExitIPv6
			}
			if probe.Country != "" {
				state.Country = probe.Country
			}
			if probe.Colo != "" {
				state.Colo = probe.Colo
			}
		} else {
			// The file says connected and the data plane says nothing - say
			// both, and say it in the status line, not only afterwards.
			fmt.Fprintln(os.Stdout, "connected (tunnel up, INTERNET UNAVAILABLE)")
			fmt.Fprintf(os.Stdout, "  %-18s %v\n", "data-plane", perr)
			fmt.Fprintf(os.Stdout, "  %-18s %s\n", "hint", "端点可能已失效，运行 disconnect 后重新 connect 会自动换端点")
			rows := [][2]string{
				{"session", state.sessionLabel()},
				{"protocol", state.Proto},
				{"endpoint", state.Endpoint},
				{"relay", relayRow(state)},
				{"mixed port", strconv.Itoa(state.MixedPort)},
			}
			for _, r := range rows {
				if r[1] == "" || r[1] == "?" {
					continue
				}
				fmt.Fprintf(os.Stdout, "  %-18s %s\n", r[0], r[1])
			}
			return nil
		}
	}
	fmt.Fprintln(os.Stdout, state.statusLine())
	if state.Connected {
		rows := [][2]string{
			{"session", state.sessionLabel()},
			{"protocol", state.Proto},
			{"endpoint", state.Endpoint},
			{"relay", relayRow(state)},
			{"exit IP", state.ExitIP},
			{"exit IPv6", distinctExitIPv6(state)},
			{"country", state.Country},
			{"colo", state.Colo},
			{"node city", state.NodeCity},
			{"endpoint latency", latencyStr(time.Duration(state.LatencyMS) * time.Millisecond)},
			{"in-tunnel latency", latencyStr(time.Duration(state.TunLatMS) * time.Millisecond)},
			{"mixed port", strconv.Itoa(state.MixedPort)},
			{"tun", strconv.FormatBool(state.TUN)},
			{"started", state.StartedAt},
		}
		for _, r := range rows {
			if r[1] == "" || r[1] == "?" {
				continue
			}
			fmt.Fprintf(os.Stdout, "  %-18s %s\n", r[0], r[1])
		}
	}
	return nil
}

// runFixTunCmd removes the wintun adapters that crashed TUN sessions left
// behind.
//
// Why they pile up: sing-tun derives the device GUID from the adapter name by
// MD5, so reusing a name after a crash collides with the phantom node the crash
// left in the registry. newTunDeviceName() dodges that by minting a fresh
// XEHN-xxxxxx per connect — which means every crash permanently leaves one
// adapter nobody will ever open again. Nothing removed them, so they accumulate
// as 本地连接 N in Network Connections until the list is unusable.
//
// Two safety rules, both deliberate:
//
//   - Never touch the machine while a session is up. `pnputil /remove-device`
//     on a device the live core holds open rips the interface out from under
//     it mid-session; the core then logs "Start TUN listening error" and keeps
//     serving a mixed port that routes nothing.
//   - List first, delete only with -y. This is a destructive machine-wide edit
//     and the user should see what is about to go.
func runFixTunCmd(ctx context.Context, opts options) error {
	// fix-tun is normally started through a UAC prompt, which gives it a fresh
	// console that closes the moment it exits — so whatever it printed is gone
	// by the time the user looks. Mirror the whole report into the log file the
	// client already owns, so the run can be checked after the fact.
	var report strings.Builder
	say := func(format string, a ...any) {
		line := fmt.Sprintf(format, a...)
		fmt.Fprintln(os.Stdout, line)
		report.WriteString(line + "\n")
	}
	defer func() {
		if home, herr := appDir(); herr == nil {
			_ = os.WriteFile(filepath.Join(home, "tun-cleanup.log"),
				[]byte(report.String()), 0o644)
		}
	}()

	if st, err := loadState(); err == nil && st.Connected {
		return fmt.Errorf("会话正在运行，请先断开再清理网卡（正在使用的网卡不能被删除）")
	}
	if !core.IsElevated() {
		return fmt.Errorf("清理网卡需要管理员权限：请以管理员身份重新运行本程序")
	}

	adapters, err := core.WintunAdapters()
	if err != nil {
		return fmt.Errorf("枚举 wintun 设备失败: %w", err)
	}
	if len(adapters) == 0 {
		say("没有残留的 wintun 网卡，无需清理")
		return nil
	}

	// Split into three buckets instead of one list, because they lead to
	// different outcomes and the user is looking at a console that will vanish
	// in a second. "Every branch that changes what the user sees gets a line"
	// is the rule; a bare total would leave the skipped ones unexplained.
	var ours, live, foreign []core.WintunAdapter
	for _, a := range adapters {
		switch {
		case a.Started:
			live = append(live, a)
		case a.Ours():
			ours = append(ours, a)
		default:
			foreign = append(foreign, a)
		}
	}

	say("发现 %d 个 wintun 设备：\n", len(adapters))
	if len(ours) > 0 {
		say("可清理的残留网卡（%d 个，本程序崩溃遗留）：", len(ours))
		for _, a := range ours {
			say("  %-22s %s", a.Description, a.InstanceID)
		}
	}
	if len(live) > 0 {
		say("正在使用中，跳过（%d 个）：", len(live))
		for _, a := range live {
			say("  %-22s %s", a.Description, a.InstanceID)
		}
	}
	if len(foreign) > 0 {
		say("其它软件的网卡，不动（%d 个）：", len(foreign))
		for _, a := range foreign {
			say("  %-22s %s", a.Description, a.InstanceID)
		}
	}
	say("")
	say("注：只删除本程序（XEHN-*）遗留且未连接的网卡；其它 VPN 的网卡即使断着也保留。")

	if len(ours) == 0 {
		say("\n没有需要清理的网卡")
		return nil
	}

	if !opts.fixTunYes {
		say("\n以上仅为列出结果，未删除任何内容。")
		say("确认要删除请加 -y：xehn fix-tun -y")
		say("（删除后这些 本地连接 N 会从「网络连接」里消失，不影响任何正在使用的网络）")
		return nil
	}

	removed, firstErr := core.CleanStaleWintun()
	say("\n已删除 %d / %d 个可清理网卡", removed, len(ours))
	if firstErr != nil {
		return fmt.Errorf("部分设备删除失败（通常是仍被占用）: %w", firstErr)
	}
	if removed > 0 {
		say("清理完成：残留网卡已移除")
	}
	return nil
}

// runListCmd prints the cached scan results for the selected protocol.
func runListCmd(ctx context.Context, opts options) error {
	store, err := cache.Open(cache.Options{TTL: scanTTL})
	if err != nil {
		return err
	}
	id := scanIntentIdentity(opts.proto, opts.outerProto, opts.innerProto, scanFamilyV6())
	cs, ok := loadCachedScan(store, id)
	if !ok {
		fmt.Fprintf(os.Stdout, "no cached scan for user=%s outer=%s inner=%s ipv6=%t\n",
			id.UserProto, id.OuterProto, id.InnerProto, id.IPv6)
		return nil
	}
	fmt.Fprintf(os.Stdout, "cached scan: proto=%s ipv6=%t at=%s (%d endpoints)\n", cs.Proto, cs.IPv6, cs.At.Format(time.RFC3339), len(cs.Results))
	fmt.Fprintf(os.Stdout, "%-24s %-10s %-12s %-6s %-8s %-8s %-8s\n", "ENDPOINT", "COUNTRY", "COLO", "NODE", "EP-PING", "TUN-PING", "LOSS")
	for _, ce := range cs.Results {
		fmt.Fprintf(os.Stdout, "%-24s %-10s %-12s %-6s %-8s %-8s %.0f%%\n",
			ce.Endpoint, ce.Country, ce.Colo, ce.NodeCity,
			latencyStr(time.Duration(ce.EpPingMS)*time.Millisecond),
			latencyStr(time.Duration(ce.TunPingMS)*time.Millisecond),
			ce.Loss,
		)
	}
	return nil
}
