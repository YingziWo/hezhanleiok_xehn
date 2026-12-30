package main

import (
	"os"
	"testing"
)

// TestLiveRunningTunCapture 直接对当前机器上正在运行的 TUN 执行生产只读核验。
// 默认跳过，只有明确设置 XEHN_LIVE_TUN_PROBE=1 才运行；它不创建会话、不启动
// 核心，也不修改网卡或路由，仅用于现场确认接口枚举与转发表读取真实可用。
func TestLiveRunningTunCapture(t *testing.T) {
	if os.Getenv("XEHN_LIVE_TUN_PROBE") != "1" {
		t.Skip("默认跳过现场 TUN 只读探针；需要时设置 XEHN_LIVE_TUN_PROBE=1")
	}
	name := os.Getenv("XEHN_LIVE_TUN_NAME")
	if name == "" {
		name = "XEHN"
	}
	if err := verifyRunningTunAdapter(name); err != nil {
		t.Fatalf("现场 TUN 接口 %q 的只读核验失败：%v", name, err)
	}
}
