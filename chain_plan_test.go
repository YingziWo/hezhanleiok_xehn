package main

import (
	"strings"
	"testing"
)

// TestNormalizeChainPlanKeepsAllFourGOOLPairs 验证 GOOL 的四种用户选择在
// 规范化后仍保留精确的外层/内层协议，并且扫描器使用外层协议作为承运者。
func TestNormalizeChainPlanKeepsAllFourGOOLPairs(t *testing.T) {
	pairs := [][2]string{
		{chainProtoWG, chainProtoWG},
		{chainProtoWG, chainProtoAWG},
		{chainProtoAWG, chainProtoWG},
		{chainProtoAWG, chainProtoAWG},
	}
	for _, pair := range pairs {
		t.Run(pair[0]+"+"+pair[1], func(t *testing.T) {
			got, err := normalizeChainPlan(chainPlan{
				UserProto:  chainProtoWWARP,
				OuterProto: pair[0],
				InnerProto: pair[1],
			})
			if err != nil {
				t.Fatalf("合法配对不应失败：%v", err)
			}
			if got.UserProto != chainProtoWWARP || got.OuterProto != pair[0] || got.InnerProto != pair[1] {
				t.Fatalf("规范结果丢失拓扑：%+v", got)
			}
			if got.effectiveProto() != pair[0] {
				t.Fatalf("effectiveProto=%q，期望外层 %q", got.effectiveProto(), pair[0])
			}
			if !got.chained() {
				t.Fatal("GOOL 必须仍被识别为链式会话")
			}
		})
	}
}

// TestNormalizeChainPlanMASQUEMASQUE 验证 MASQUE in MASQUE 无论旧状态或
// 外部输入如何，都规范为两层 masque，不能退化成单层 H3。
func TestNormalizeChainPlanMASQUEMASQUE(t *testing.T) {
	for _, in := range []chainPlan{
		{UserProto: chainProtoMASQUEMASQ},
		{UserProto: chainProtoMASQUEMASQ, OuterProto: chainProtoWG, InnerProto: chainProtoWG},
	} {
		got, err := normalizeChainPlan(in)
		if err != nil {
			t.Fatalf("MASQUE in MASQUE 规范化失败：%v", err)
		}
		if got.OuterProto != chainProtoMASQUE || got.InnerProto != chainProtoMASQUE {
			t.Fatalf("两层必须固定为 masque，得到 %+v", got)
		}
		if got.effectiveProto() != chainProtoMASQUE {
			t.Fatalf("effectiveProto=%q，期望 masque", got.effectiveProto())
		}
	}
}

func TestNormalizeChainPlanRejectsInvalidGOOL(t *testing.T) {
	cases := []chainPlan{
		{UserProto: chainProtoWWARP, OuterProto: chainProtoMASQUE, InnerProto: chainProtoWG},
		{UserProto: chainProtoWWARP, OuterProto: chainProtoWG, InnerProto: chainProtoMASQUE},
		{UserProto: chainProtoWWARP, OuterProto: chainProtoWG, InnerProto: ""},
	}
	for _, in := range cases {
		if _, err := normalizeChainPlan(in); err == nil || !strings.Contains(err.Error(), "外层/内层") {
			t.Fatalf("非法拓扑 %+v 应明确拒绝，得到 %v", in, err)
		}
	}
}

func TestNormalizeChainPlanDefaultsOuterWGForGOOL(t *testing.T) {
	got, err := normalizeChainPlan(chainPlan{UserProto: chainProtoWWARP, InnerProto: chainProtoAWG})
	if err != nil {
		t.Fatalf("外层缺省为 wg 时不应失败：%v", err)
	}
	if got.OuterProto != chainProtoWG || got.InnerProto != chainProtoAWG {
		t.Fatalf("默认外层 wg 与显式内层 awg 未保留：%+v", got)
	}
}

func TestPlainProtocolIsNotTurnedIntoChain(t *testing.T) {
	for _, proto := range []string{chainProtoWG, chainProtoAWG, chainProtoMASQUE, "masque-h2"} {
		got, err := normalizeChainPlan(chainPlan{UserProto: proto})
		if err != nil {
			t.Fatalf("普通协议 %q 规范化失败：%v", proto, err)
		}
		if got.chained() || got.effectiveProto() != proto {
			t.Fatalf("普通协议 %q 被错误改写为 %+v", proto, got)
		}
	}
}

// TestPrepareChainRepairPlanRePicksOnlyAutomaticOuter 验证修复策略：
// 自动选的外层允许重选，用户固定的外层端点必须原样保留。
func TestPrepareChainRepairPlanRePicksOnlyAutomaticOuter(t *testing.T) {
	auto := chainPlan{
		UserProto:       chainProtoWWARP,
		OuterProto:      chainProtoAWG,
		InnerProto:      chainProtoWG,
		OuterEndpoint:   "162.159.192.1:2408",
		OuterAutoPicked: true,
	}
	got := prepareChainRepairPlan(auto)
	if got.OuterEndpoint != "" {
		t.Fatalf("自动选择的外层应在修复时重新挑选，仍固定 %q", got.OuterEndpoint)
	}
	if got.OuterProto != auto.OuterProto || got.InnerProto != auto.InnerProto {
		t.Fatalf("重选外层不得改变内外协议：%+v", got)
	}
	if !got.OuterAutoPicked {
		t.Fatal("修复重选出的外层仍应标记为自动选择")
	}

	pinned := auto
	pinned.OuterAutoPicked = false
	got = prepareChainRepairPlan(pinned)
	if got.OuterEndpoint != pinned.OuterEndpoint {
		t.Fatalf("用户固定的外层端点被改写：得到 %q，期望 %q", got.OuterEndpoint, pinned.OuterEndpoint)
	}
}

// TestChainPlanForRepairPreservesEveryGOOLPair 模拟从 state.json 字段重建
// 健康修复计划：四种配对的自动外层应重选但不换协议，固定外层则原样保留。
func TestChainPlanForRepairPreservesEveryGOOLPair(t *testing.T) {
	pairs := [][2]string{
		{chainProtoWG, chainProtoWG},
		{chainProtoWG, chainProtoAWG},
		{chainProtoAWG, chainProtoWG},
		{chainProtoAWG, chainProtoAWG},
	}
	for _, pair := range pairs {
		t.Run(pair[0]+"+"+pair[1], func(t *testing.T) {
			autoPlan, err := chainPlanForRepair(
				chainProtoWWARP,
				pair[0],
				pair[1],
				"162.159.192.1:2408",
				true,
				chainProtoWG,
				chainProtoWG,
			)
			if err != nil {
				t.Fatalf("自动外层修复计划失败：%v", err)
			}
			if autoPlan.OuterProto != pair[0] || autoPlan.InnerProto != pair[1] ||
				autoPlan.effectiveProto() != pair[0] || autoPlan.UserProto != chainProtoWWARP {
				t.Fatalf("修复计划丢失 GOOL 拓扑：%+v", autoPlan)
			}
			if autoPlan.OuterEndpoint != "" || !autoPlan.OuterAutoPicked {
				t.Fatalf("自动外层应允许重新选点：%+v", autoPlan)
			}

			fixedPlan, err := chainPlanForRepair(
				chainProtoWWARP,
				pair[0],
				pair[1],
				"162.159.192.2:500",
				false,
				chainProtoWG,
				chainProtoWG,
			)
			if err != nil {
				t.Fatalf("固定外层修复计划失败：%v", err)
			}
			if fixedPlan.OuterProto != pair[0] || fixedPlan.InnerProto != pair[1] ||
				fixedPlan.OuterEndpoint != "162.159.192.2:500" || fixedPlan.OuterAutoPicked {
				t.Fatalf("固定外层修复不应改写端点或拓扑：%+v", fixedPlan)
			}
		})
	}
}

func TestChainPlanForRepairMASQUEMASQUE(t *testing.T) {
	plan, err := chainPlanForRepair(
		chainProtoMASQUEMASQ,
		"", "", "162.159.198.2:443", true,
		chainProtoWG, chainProtoWG,
	)
	if err != nil {
		t.Fatalf("MASQUE in MASQUE 修复计划失败：%v", err)
	}
	if plan.OuterProto != chainProtoMASQUE || plan.InnerProto != chainProtoMASQUE ||
		plan.effectiveProto() != chainProtoMASQUE || plan.UserProto != chainProtoMASQUEMASQ {
		t.Fatalf("MASQUE in MASQUE 修复计划退化：%+v", plan)
	}
	if plan.OuterEndpoint != "" || !plan.OuterAutoPicked {
		t.Fatalf("自动 MASQUE 外层应允许重选：%+v", plan)
	}
}

func TestChainPlanForRepairOldGOOLFallsBackToSettingsPair(t *testing.T) {
	plan, err := chainPlanForRepair(
		chainProtoWWARP,
		"", "", "", false,
		chainProtoAWG, chainProtoWG,
	)
	if err != nil {
		t.Fatalf("旧状态兼容回退失败：%v", err)
	}
	if plan.OuterProto != chainProtoAWG || plan.InnerProto != chainProtoWG {
		t.Fatalf("旧状态未采用设置中的配对：%+v", plan)
	}
	if plan.OuterEndpoint != "" || !plan.OuterAutoPicked {
		t.Fatalf("旧状态缺外层端点时应自动重选：%+v", plan)
	}
}

func TestChainPlanForRepairRejectsInvalidSavedPair(t *testing.T) {
	if _, err := chainPlanForRepair(
		chainProtoWWARP, chainProtoAWG, chainProtoMASQUE, "", true,
		chainProtoWG, chainProtoWG,
	); err == nil {
		t.Fatal("持久化了非法 GOOL 内层时必须报错，不能静默改成单层")
	}
}
