package main

import "testing"

func riskTestGeo(width float64) homeGeo {
	x := 230.0
	return homeGeo{x: x, cx: x + width/2, w: width}
}

// TestPickHomeRiskWidthIndexShrinksWithContentWidth 模拟 16/13/11/10/9pt
// 五档字形宽度：宽窗口用最大档，窗口越窄自动换小档，最终左右提示都必须
// 落在内容区安全边距内，不能从侧栏或右边界溢出。
func TestPickHomeRiskWidthIndexShrinksWithContentWidth(t *testing.T) {
	cases := []struct {
		name      string
		width     float64
		widths    []homeRiskWidths
		wantIndex int
	}{
		{
			name: "宽窗口保持16pt", width: 1200, wantIndex: 0,
			widths: []homeRiskWidths{{left: 300, timer: 100, right: 220}, {left: 250, timer: 82, right: 180}},
		},
		{
			name: "中等窗口降一档", width: 800, wantIndex: 1,
			widths: []homeRiskWidths{{left: 350, timer: 120, right: 300}, {left: 280, timer: 96, right: 240}, {left: 230, timer: 80, right: 200}},
		},
		{
			name: "窄窗口继续缩小", width: 624, wantIndex: 2,
			widths: []homeRiskWidths{{left: 350, timer: 120, right: 300}, {left: 300, timer: 100, right: 260}, {left: 220, timer: 76, right: 180}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := riskTestGeo(tc.width)
			got := pickHomeRiskWidthIndex(g, tc.widths, homeUptimeRiskGap, homeUptimeEdgePad)
			if got != tc.wantIndex {
				t.Fatalf("选中字号档=%d，期望 %d", got, tc.wantIndex)
			}
			if !homeRiskFits(g, tc.widths[got], homeUptimeRiskGap, homeUptimeEdgePad) {
				t.Fatalf("选中档仍越界：geo=%+v widths=%+v", g, tc.widths[got])
			}
		})
	}
}

func TestHomeRiskFitsRejectsOneSidedOverflow(t *testing.T) {
	g := riskTestGeo(624)
	// 总宽度看似不大，但右侧较长并中心固定在 cx 时仍会越过右边界，必须拒绝。
	if homeRiskFits(g, homeRiskWidths{left: 100, timer: 80, right: 300}, 12, 8) {
		t.Fatal("右侧越过内容区的布局不应被判定为可容纳")
	}
	// 左侧较长时同理，避免文字覆盖左侧导航。
	if homeRiskFits(g, homeRiskWidths{left: 300, timer: 80, right: 100}, 12, 8) {
		t.Fatal("左侧越过内容区的布局不应被判定为可容纳")
	}
}
