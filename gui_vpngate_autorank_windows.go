package main

import (
	"context"
	"fmt"
)

// connectBlockedByVPNGateRefresh 在自动排序刷新期间拦住所有会启动新连接的界面入口。
// 只记录一次明确原因并重绘，不取消用户正在进行的节点刷新。
func (u *natUI) connectBlockedByVPNGateRefresh() bool {
	if !vpnGateRefreshBlocksConnect(u.m.vpnPoolBusy, u.m.vpnProbeBusy, u.m.set) {
		return false
	}
	u.addLog(tr("VPN Gate 节点正在刷新并自动测速，请完成后再连接"), true)
	u.invalidate()
	return true
}

// refreshBlockedByActiveConnect 阻止在连接启动或协议切换过程中再开启 VPN Gate 刷新。
// 双向互斥后，连接入口和刷新入口不会同时操作同一份专用缓存。
func (u *natUI) refreshBlockedByActiveConnect() bool {
	if !u.m.connecting && !u.m.working {
		return false
	}
	u.addLog(tr("正在连接或切换协议，请完成后再刷新 VPN Gate 节点"), false)
	u.invalidate()
	return true
}

// autoRankUDPVPNGatePool 在后台对刚获取的 UDP 专用池执行真实握手与下载测速。
// 设置、协议和固定端点均由 GUI 线程在启动刷新时快照传入，探测线程不再回读界面模型。
// 没有可用 WARP 底座时直接返回原池，不启动一批注定失败的直连探测。
func (u *natUI) autoRankUDPVPNGatePool(ctx context.Context, nodes []vpnGateNode, set clientSettings, proto, pin string) ([]vpnGateNode, vpnGateAutoRankSummary) {
	summary := vpnGateAutoRankSummary{Total: len(nodes), Skipped: len(nodes)}
	if len(nodes) == 0 {
		return nodes, summary
	}
	byID := make(map[string]vpnGateNode, len(nodes))
	for _, n := range nodes {
		byID[n.id()] = n
	}
	subMode := set.ConnMode == "subscription"
	var subOpts options
	var carrier *probeCarrier
	if subMode {
		set.apply(&subOpts)
	} else {
		var err error
		carrier, err = prepareVPNProbeCarrier(ctx, set, proto, pin)
		if err != nil {
			summary.Err = err
			return nodes, summary
		}
	}
	cfg := DefaultProbeConfig()
	cfg.AllowUDPExperimental = true
	cfg.SkipReachCheck = true
	cfg.Render = func(nodeID string) ([]byte, error) {
		n, ok := byID[nodeID]
		if !ok {
			return nil, fmt.Errorf("自动测速找不到节点 %s", nodeID)
		}
		return renderVPNProbeConfig(n, subMode, subOpts, carrier, cfg.MixedPort, cfg.APIPort)
	}
	cfg.Progress = func(done, total int, current string) {
		u.sync(func() {
			u.m.vpnProbeDone = done
			u.m.vpnProbeTotal = total
			u.m.vpnProbeCurrent = current
			u.invalidate()
		})
	}
	return autoRankUDPVPNGateNodes(ctx, nodes, cfg)
}
