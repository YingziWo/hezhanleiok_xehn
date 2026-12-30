package main

import (
	"context"
	"fmt"
)

func chainPlanFromOptions(opts options) chainPlan {
	userProto := opts.sessionProto
	if userProto == "" {
		userProto = opts.proto
	}
	return chainPlan{
		UserProto:       userProto,
		OuterProto:      opts.outerProto,
		InnerProto:      opts.innerProto,
		OuterEndpoint:   opts.through,
		OuterAutoPicked: opts.outerAutoPicked,
	}
}

// resolveChainOptions 是首次连接和健康修复共用的链拓扑解析入口。
// 它先规范协议配对；只有缺少外层端点（首次连接或自动外层修复）时才重新
// 选择端点。解析完成后 opts.proto 才是交给扫描器/渲染器的承运协议。
func resolveChainOptions(ctx context.Context, opts *options, label string) error {
	plan, err := normalizeChainPlan(chainPlanFromOptions(*opts))
	if err != nil {
		return err
	}
	if !plan.chained() {
		// 普通会话绝不能让上一次链式会话遗留的轻量外层描述参与渲染。
		outer = nil
		return nil
	}
	// 修复可能发生在与上次连接不同的进程；旧全局 outer 不可复用，先清空，
	// 让后面的自动选点或渲染前重建都基于本次持久化的真实拓扑。
	outer = nil
	// 先把已保存的协议配对放回 options，pickOuterEndpoint 会据此复制外层
	// 扫描参数；之后才允许把 sessionProto 对应的外层端点写入 through。
	opts.outerProto = plan.OuterProto
	opts.innerProto = plan.InnerProto
	if plan.OuterEndpoint == "" {
		stageMsg(fmt.Sprintf("[%s] 选择外层端点…", label))
		if plan.UserProto == chainProtoWWARP {
			if _, ok := cachedScanFor(plainScanIdentity(plan.OuterProto, scanFamilyV6())); !ok {
				stageMsg(fmt.Sprintf("[%s] 外层端点无缓存，先扫描外层（约 1-2 分钟）…", label))
			}
		}
		endpoint, pickErr := pickOuterEndpoint(ctx, *opts)
		if pickErr != nil {
			return pickErr
		}
		plan.OuterEndpoint = endpoint
		plan.OuterAutoPicked = true
		stageMsg(fmt.Sprintf("[%s] 外层端点 %s", label, endpoint))
	}
	opts.through = plan.OuterEndpoint
	opts.outerAutoPicked = plan.OuterAutoPicked
	opts.proto = plan.effectiveProto()
	if opts.tunnelParallel == defaultTunnelJobs {
		opts.tunnelParallel = nestedTunnelJobs
	}
	return nil
}

// ensureOuterForRender 在真正渲染 mihomo 配置前重建外层身份的轻量描述。
// doScan 的进程内 netstack 会在返回时释放 outer；健康修复不会再经过
// runConnectInner 的重建段，因此这里必须独立保证两层出站不会退化成单层。
// 该函数只恢复端点、协议与账号引用，不启动额外隧道或占用端口。
func ensureOuterForRender(opts options) error {
	if opts.through == "" || outer != nil {
		return nil
	}
	endpoint, err := parseEndpointSpec("-through", opts.through)
	if err != nil {
		return err
	}
	outerRun, err := parseProto(opts.proto)
	if err != nil {
		return err
	}
	// MASQUE 外层使用与内层相同的已注册 MASQUE 设备；WG/AWG 外层必须
	// 有独立的 outer 账号，不能拿内层私钥去认证。
	if outerAcct == nil && !outerRun.isMASQUE() {
		return fmt.Errorf("account holds no outer device: run \"register\" again")
	}
	outer = &nest{
		run:      outerRun,
		endpoint: endpoint,
		label:    fmt.Sprintf("%s (%s)", endpoint, outerRun.name),
	}
	return nil
}

// recordChainPlan 把本次真正用于渲染的链拓扑写入会话状态。外层端点取
// outer.endpoint（可能已换成另一个边），而不是 opts.through 中最初的值；
// 这样进程重启或 guard 接管后仍能按同一内外层协议重建修复计划。
func recordChainPlan(state *clientState, opts options, innerProto string) {
	if state == nil || opts.through == "" || outer == nil {
		return
	}
	state.OuterProto = outer.run.name
	state.InnerProto = innerProto
	state.OuterEndpoint = outer.endpoint
	state.OuterAutoPicked = opts.outerAutoPicked
}
