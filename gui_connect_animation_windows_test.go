//go:build windows

package main

import (
	"math"
	"os"
	"strings"
	"testing"
)

// TestConnectingInwardHexFrame 验证连接中细蓝框半径从外圈平滑收向实体边缘，
// 且整个周期透明度始终可见；已连接的绿色外扩环保持不变。
func TestConnectingInwardHexFrame(t *testing.T) {
	const R = 100.0
	outer, a0 := connectingInwardHexFrame(R, 0)
	mid, am := connectingInwardHexFrame(R, connectingInwardPeriod/2)
	last, a1 := connectingInwardHexFrame(R, connectingInwardPeriod*0.999)
	if math.Abs(outer-R*connectingInwardOuter) > 1e-6 {
		t.Fatalf("起点未对齐外圈：%v", outer)
	}
	if !(outer > mid && mid > last) {
		t.Fatalf("细蓝框没有由外向内运动：outer=%v mid=%v last=%v", outer, mid, last)
	}
	if last < R*connectingInwardInner {
		t.Fatalf("内收越过实体边缘：%v < %v", last, R*connectingInwardInner)
	}
	if a0 < connectingInwardMinAlpha || a1 < connectingInwardMinAlpha || am <= a0 {
		t.Fatalf("透明度未在整个连接期间保持可见：start=%v mid=%v end=%v", a0, am, a1)
	}
	if math.Abs(am-(connectingInwardMinAlpha+connectingInwardPeakAlpha)) > 1e-6 {
		t.Fatalf("周期中点透明度错误：%v", am)
	}
}

// TestConnectingInwardPulseKeepsBufferedFrameCadence 验证蓝色连接中只在首页
// 以约30fps请求完整缓冲帧；不恢复会导致旧问题的局部帧混用或按钮整体闪烁。
func TestConnectingInwardPulseKeepsBufferedFrameCadence(t *testing.T) {
	spin, err := os.ReadFile("gui_native_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	body := string(spin)
	for _, want := range []string{
		"u.m.page == pageHome && u.m.connectFace() == connectFaceConnecting",
		"u.m.spin%2 == 0",
		"u.invalidateKeyBox()",
		"u.m.spin%62 != 0",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("连接中动画刷新条件缺失：%q", want)
		}
	}
	home, err := os.ReadFile("gui_page_home_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(home), "connectingInwardHexFrame(R, t)") {
		t.Fatal("paintConnectButton 未使用内收六边形帧")
	}
	bodyDraw := strings.Index(string(home), "u.hexFillGrad(c, main, from, to, cy, R)")
	pulseDraw := strings.Index(string(home), "u.hexStroke(c, mix(base, ring, visibleMix)")
	if bodyDraw < 0 || pulseDraw < 0 || pulseDraw <= bodyDraw {
		t.Fatal("蓝色内收环必须最后绘制在实体按钮之上，避免被光晕和外圈冲淡")
	}
}
