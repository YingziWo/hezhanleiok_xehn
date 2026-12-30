package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// udpAutoRankConcurrency 限制自动排序同时启动的临时内核数。
// 手动延迟测试默认并发 10 是为尽快得到结果；自动刷新发生在后台，降低到 4 可减少
// 公共中继和前置信道被测试自身打满而误超时的概率，也把常驻资源占用控制在较低水平。
const udpAutoRankConcurrency = 4

// vpnGateAutoRankSummary 汇总一次 UDP 专用池自动测速，供日志和界面进度使用。
// Usable 包含真实下载测速成功以及“握手成功但下载样本不足”的可用节点；
// Failed 只统计确实尝试过但未被取消的失败节点。
type vpnGateAutoRankSummary struct {
	Total    int
	Usable   int
	Measured int
	Failed   int
	Skipped  int
	Err      error
}

type vpnGateProbeMeasurement struct {
	ID  string
	Bps int64
}

// vpnGateAutoRankEnabled 是节点排序与 UDP 专用池的唯一关联规则：
// 只有正式 UDP 模式开启且节点排序选择“速度优先”时，获取 UDP 资源后才做自动测速。
// 关闭 UDP 模式时原混合池保持原路径；UDP 模式关闭节点排序时只保存上游快照。
func vpnGateAutoRankEnabled(settings clientSettings) bool {
	return settings.OpenVPNUDPOnly && normalizeRank(settings.EndpointRank) == rankSpeed
}

// vpnGatePoolHasAutoRank 判断一个非空 UDP 池是否每个节点都已有自动测速结论。
// “unverified”也算已有结论，避免一次超时后每次连接都反复启动整池探针；
// 被取消或旧版本留下的空状态则触发下一轮补测。
func vpnGatePoolHasAutoRank(nodes []vpnGateNode) bool {
	if len(nodes) == 0 {
		return false
	}
	for _, n := range nodes {
		if n.AutoRankState == "" {
			return false
		}
	}
	return true
}

// vpnGateUDPNeedsAutoRank 决定刚建立或读到的 UDP 池是否必须在落盘前补做自动排序。
func vpnGateUDPNeedsAutoRank(settings clientSettings, nodes []vpnGateNode) bool {
	return vpnGateAutoRankEnabled(settings) && !vpnGatePoolHasAutoRank(nodes)
}

// vpnGateRefreshBlocksConnect 表示一轮自动排序刷新正在运行。
// 此时连接若读取旧专用缓存，会再启动一次补测，并可能用较窄的旧快照覆盖刷新后的完整结果；
// 因此界面连接入口必须等本轮刷新和自动排序全部结束。关闭自动排序的普通列表刷新不阻塞连接。
func vpnGateRefreshBlocksConnect(poolBusy, probeBusy bool, settings clientSettings) bool {
	return poolBusy && probeBusy && vpnGateAutoRankEnabled(settings)
}

// autoRankUDPVPNGateNodes 真实测速全部传入的 UDP 节点并排序。
// 它不会删除节点：坏节点排在后面，仍保留在快照中，避免把临时超时误当成永久下线。
func autoRankUDPVPNGateNodes(ctx context.Context, nodes []vpnGateNode, cfg ProbeConfig) ([]vpnGateNode, vpnGateAutoRankSummary) {
	summary := vpnGateAutoRankSummary{Total: len(nodes)}
	if len(nodes) == 0 {
		return nodes, summary
	}
	pnodes := make([]ProbeNode, 0, len(nodes))
	for _, n := range nodes {
		pnodes = append(pnodes, ProbeNode{
			ID:     n.id(),
			Region: strings.ToUpper(n.CountryShort),
			Server: n.IP,
			Port:   n.Port,
			Proto:  n.transport(),
		})
	}
	// 自动排序属于整个 UDP 池；TopN 清零防止调用方遗留的上限把后排节点永远留在“未检测”。
	cfg.TopN = 0
	cfg.AllowUDPExperimental = true
	cfg.Concurrency = udpAutoRankConcurrency
	// 下载探测从本机 mixed 端口发 HTTP，但 mihomo 的 MATCH 规则会把它交给 OpenVPN
	// 出站；节点 Profile 为 UDP 时，mihomoOpenVPNProxy 生成的仍是 proto: udp + udp: true。
	// 因此它验证的是“UDP OpenVPN 能真实握手并承载业务字节”，不是原生 SOCKS5 UDP 载荷测试；
	// 后者仍由现场 UDP 与真实连接回归覆盖，不能用这项排序结果代替。
	outcomes := RunOpenVPNProbe(ctx, cfg, pnodes)
	ranked, measurements, summary := applyVPNGateAutoRankOutcomes(ctx, nodes, outcomes)
	for _, m := range measurements {
		rememberVPNGateSpeed(m.ID, m.Bps)
	}
	return ranked, summary
}

// applyVPNGateAutoRankOutcomes 把探测结果写回节点，并生成缓存中的持久排序字段。
// 返回的 measurements 由调用方写入现有速度记忆，纯函数本身不触碰磁盘。
func applyVPNGateAutoRankOutcomes(ctx context.Context, nodes []vpnGateNode, outcomes []ProbeOutcome) ([]vpnGateNode, []vpnGateProbeMeasurement, vpnGateAutoRankSummary) {
	out := append([]vpnGateNode(nil), nodes...)
	summary := vpnGateAutoRankSummary{Total: len(out)}
	if len(out) == 0 {
		return out, nil, summary
	}
	if len(outcomes) != len(out) {
		summary.Skipped = len(out)
		summary.Err = fmt.Errorf("UDP 节点自动测速结果数量不一致：得到 %d，期望 %d", len(outcomes), len(out))
		return out, nil, summary
	}
	if err := sharedVPNGateProbeStartFailure(ctx, outcomes); err != nil {
		// 所有节点都在启动探测内核前以同一原因失败，通常是核心缺失、前置不可用或端口冲突。
		// 这是探测设施故障，不是 N 个中继同时损坏，必须保留原始池供连接继续使用。
		summary.Skipped = len(out)
		summary.Err = err
		return out, nil, summary
	}

	index := make(map[string]int, len(out))
	for i := range out {
		index[out[i].id()] = i
	}
	measurements := make([]vpnGateProbeMeasurement, 0, len(out))
	for _, o := range outcomes {
		i, ok := index[o.NodeID]
		if !ok {
			summary.Skipped++
			continue
		}
		n := &out[i]
		if ctx.Err() != nil && o.Err != nil && errors.Is(o.Err, ctx.Err()) {
			// 窗口关闭或用户取消时，尚未测到结果不能涂成“失败”；保持原状态。
			summary.Skipped++
			continue
		}
		switch {
		case o.Err == nil && o.Bps > 0:
			setVPNGateAutoRank(n, "ok", o.HandshakeMS, o.Bps, "")
			summary.Usable++
			summary.Measured++
			measurements = append(measurements, vpnGateProbeMeasurement{ID: n.id(), Bps: o.Bps})
		case o.HandshakeOnly || o.BudgetSkipped():
			// 握手已经证明路径可用；下载样本不足只代表速度未知，不能误判成失败。
			setVPNGateAutoRank(n, "partial", o.HandshakeMS, 0, "")
			summary.Usable++
		case errors.Is(o.Err, context.Canceled):
			summary.Skipped++
		default:
			reason := "失败"
			if o.Err != nil {
				reason = o.Err.Error()
			}
			// 自动测速不能用一次超时把公共节点定性为坏节点：VPN Gate 家宽中继会因
			// 瞬时拥塞、限流或探测并发而超过握手窗口。记为“未确认”，排在已证明可用的
			// 节点之后，但保留原有相对顺序，后续连接仍可尝试，且不写入失败记忆。
			setVPNGateAutoRank(n, "unverified", 0, 0, reason)
			summary.Failed++
		}
	}
	sortVPNGateNodesByAutoRank(out)
	return out, measurements, summary
}

// sharedVPNGateProbeStartFailure 只识别所有节点共有的探测设施错误。
// 单个节点的配置渲染错误仍作为该节点失败处理，不会被这里吞掉。
func sharedVPNGateProbeStartFailure(ctx context.Context, outcomes []ProbeOutcome) error {
	if ctx.Err() != nil || len(outcomes) == 0 {
		return nil
	}
	first := outcomes[0]
	if first.Stage != "start" || first.Err == nil || errors.Is(first.Err, context.Canceled) {
		return nil
	}
	for _, o := range outcomes[1:] {
		if o.Stage != "start" || o.Err == nil || o.Err.Error() != first.Err.Error() {
			return nil
		}
	}
	return first.Err
}

func setVPNGateAutoRank(n *vpnGateNode, state string, ms, bps int64, reason string) {
	n.AutoRankState = state
	n.AutoRankMS = ms
	n.AutoRankBps = bps
	n.AutoRankErr = reason
	n.ProbeState = state
	n.ProbeMS = ms
	n.MeasuredBps = bps
	n.ProbeErr = reason
	if state == "ok" || state == "partial" {
		n.LatencyMS = ms
	} else {
		n.LatencyMS = 0
	}
}

// hydrateVPNGateAutoRank 把 UDP 专用快照中的排序结果恢复到会话态字段，
// 让重启后的列表、延迟测试和候选构造继续使用同一份真实测速结论。
func hydrateVPNGateAutoRank(n *vpnGateNode) {
	if n.AutoRankState == "" {
		return
	}
	n.ProbeState = n.AutoRankState
	n.ProbeMS = n.AutoRankMS
	n.MeasuredBps = n.AutoRankBps
	n.ProbeErr = n.AutoRankErr
	if n.AutoRankState == "ok" || n.AutoRankState == "partial" {
		n.LatencyMS = n.AutoRankMS
	}
}

// vpnGateAutoRankTier 给出自动测速后的稳定分层：
// 0=已测到真实速率，1=仅握手可用，2=未测或本轮未确认，3=明确判坏（保留兼容）。
func vpnGateAutoRankTier(n vpnGateNode) int {
	switch n.AutoRankState {
	case "ok":
		if n.AutoRankBps > 0 {
			return 0
		}
	case "partial":
		return 1
	case "unverified":
		return 2
	case "fail":
		return 3
	}
	return 2
}

func vpnGateAutoRankBefore(a, b vpnGateNode) bool {
	at, bt := vpnGateAutoRankTier(a), vpnGateAutoRankTier(b)
	if at != bt {
		return at < bt
	}
	if at == 0 && a.AutoRankBps != b.AutoRankBps {
		return a.AutoRankBps > b.AutoRankBps
	}
	if at == 1 && a.AutoRankMS != b.AutoRankMS {
		if a.AutoRankMS == 0 {
			return false
		}
		if b.AutoRankMS == 0 {
			return true
		}
		return a.AutoRankMS < b.AutoRankMS
	}
	return false
}

func sortVPNGateNodesByAutoRank(nodes []vpnGateNode) {
	sort.SliceStable(nodes, func(i, j int) bool {
		return vpnGateAutoRankBefore(nodes[i], nodes[j])
	})
}

// autoRankUDPVPNGateNodesForConnect 服务于交互连接路径中“缓存为空或过期、刚刚重新拉取”的 UDP 池。
// 它复用与手动延迟测试相同的 WARP 底座和 OpenVPN 探针；没有可用底座时保留原始池，
// 不用直连结果误判只能经隧道到达的公共中继。健康修复不会调用本函数。
func autoRankUDPVPNGateNodesForConnect(ctx context.Context, nodes []vpnGateNode, opts options, results []cachedEndpoint, run protoRun) ([]vpnGateNode, vpnGateAutoRankSummary, bool) {
	summary := vpnGateAutoRankSummary{Total: len(nodes), Skipped: len(nodes)}
	if len(nodes) == 0 {
		return nodes, summary, false
	}
	prefer := opts.pick
	if prefer == "" {
		prefer = loadVPNGateUnderlay()
	}
	if prefer == "" {
		if st, err := loadState(); err == nil && st.Endpoint != "" && st.Proto == opts.proto {
			prefer = st.Endpoint
		}
	}
	var ce cachedEndpoint
	ok := false
	if prefer != "" {
		ce, ok = pickForced(results, prefer)
	}
	if !ok {
		ce, ok = pickBest(results)
	}
	if !ok {
		summary.Err = errors.New("缓存里没有可用的 WARP 底座")
		return nodes, summary, false
	}

	byID := make(map[string]vpnGateNode, len(nodes))
	for _, n := range nodes {
		byID[n.id()] = n
	}
	cfg := DefaultProbeConfig()
	cfg.AllowUDPExperimental = true
	cfg.SkipReachCheck = true
	cfg.CoreBin = coreBinaryPath(opts)
	cfg.Render = func(nodeID string) ([]byte, error) {
		n, found := byID[nodeID]
		if !found {
			return nil, fmt.Errorf("自动测速找不到节点 %s", nodeID)
		}
		prof, err := parseOVPNProfile(n.Profile)
		if err != nil {
			return nil, fmt.Errorf("节点 %s 的 OpenVPN 配置无效: %w", nodeID, err)
		}
		return probeCarrierExitConfig(opts, ce, run, prof, cfg.MixedPort, cfg.APIPort)
	}
	ranked, summary := autoRankUDPVPNGateNodes(ctx, nodes, cfg)
	return ranked, summary, summary.Err == nil
}
