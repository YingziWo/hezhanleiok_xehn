package main

import "fmt"

// 链式协议的拓扑必须独立于承载它的传输协议保存。wwarp 最终会以某个
// wg/awg 作为 opts.proto 去向扫描器拨号，masque-mm 最终会以 masque 去向
// 扫描器拨号；健康修复若只看最终承运协议，就会把两层会话降成单层。
const (
	chainProtoWG         = "wg"
	chainProtoAWG        = "awg"
	chainProtoMASQUE     = "masque"
	chainProtoWWARP      = "wwarp"
	chainProtoMASQUEMASQ = "masque-mm"
)

// chainPlan 是一次嵌套会话可序列化的完整协议拓扑。OuterEndpoint 记录实际
// 用于承载的端点，OuterAutoPicked 区分系统自动选择与用户固定的外层端点。
type chainPlan struct {
	UserProto       string
	OuterProto      string
	InnerProto      string
	OuterEndpoint   string
	OuterAutoPicked bool
}

func (p chainPlan) chained() bool {
	return p.UserProto == chainProtoWWARP || p.UserProto == chainProtoMASQUEMASQ
}

// effectiveProto 返回交给扫描器/核心的承运协议。普通协议保持自身不变；
// wwarp 以用户选择的外层承载协议拨号；masque-mm 固定使用 masque。
func (p chainPlan) effectiveProto() string {
	if p.chained() {
		return p.OuterProto
	}
	return p.UserProto
}

// normalizeChainPlan 把界面意图规范成唯一的链拓扑。
// wwarp 的合法配对只有 wg/awg 的四种组合；masque-mm 两层固定为 masque。
// 非链式协议不受此规则影响。
func normalizeChainPlan(p chainPlan) (chainPlan, error) {
	switch p.UserProto {
	case chainProtoMASQUEMASQ:
		p.OuterProto = chainProtoMASQUE
		p.InnerProto = chainProtoMASQUE
		return p, nil
	case chainProtoWWARP:
		if p.OuterProto == "" {
			p.OuterProto = chainProtoWG
		}
		for _, proto := range []string{p.OuterProto, p.InnerProto} {
			if proto != chainProtoWG && proto != chainProtoAWG {
				return chainPlan{}, fmt.Errorf("WARP-in-WARP 的外层/内层协议必须是 wg 或 awg，不是 %q", proto)
			}
		}
		return p, nil
	default:
		return p, nil
	}
}

// prepareChainRepairPlan 决定健康修复时是否保留上次的外层端点。
// 自动选择的外层端点不是用户的固定约束：清空端点让修复重新挑选，从而
// 在外层失效时仍能恢复相同的内外协议拓扑。用户固定的外层端点保持不变。
func prepareChainRepairPlan(p chainPlan) chainPlan {
	if p.chained() && p.OuterAutoPicked {
		p.OuterEndpoint = ""
	}
	return p
}

// chainPlanForRepair 从持久化字段构造修复计划。新状态应带完整拓扑；旧版
// GOOL 状态缺少外层/内层时，仅对此场景使用用户设置中的配对作为兼容回退。
// masque-mm 的协议固定，不依赖设置；未知用户协议不在此处构造链。
func chainPlanForRepair(userProto, outerProto, innerProto, outerEndpoint string, outerAuto bool, fallbackOuter, fallbackInner string) (chainPlan, error) {
	plan := chainPlan{
		UserProto:     userProto,
		OuterProto:    outerProto,
		InnerProto:    innerProto,
		OuterEndpoint: outerEndpoint,
		// 没有保存外层端点时无法固定旧值，只能按自动外层重新选择。
		OuterAutoPicked: outerAuto || outerEndpoint == "",
	}
	if !plan.chained() {
		return plan, nil
	}
	if userProto == chainProtoWWARP {
		if plan.OuterProto == "" {
			plan.OuterProto = fallbackOuter
		}
		if plan.InnerProto == "" {
			plan.InnerProto = fallbackInner
		}
	}
	plan, err := normalizeChainPlan(plan)
	if err != nil {
		return chainPlan{}, err
	}
	return prepareChainRepairPlan(plan), nil
}
