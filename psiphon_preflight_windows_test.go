//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestProbeExecutableLaunchPolicySuspended 用系统 where.exe 验证挂起创建与
// 立即终止路径。CREATE_SUSPENDED 保证目标程序入口从未执行，因此不会运行
// where 查询、访问网络或修改任何业务状态。
func TestProbeExecutableLaunchPolicySuspended(t *testing.T) {
	root := os.Getenv("WINDIR")
	if root == "" {
		t.Skip("WINDIR 未设置")
	}
	probe := filepath.Join(root, "System32", "where.exe")
	if err := probeExecutableLaunchPolicy(probe); err != nil {
		t.Fatalf("挂起探测系统可执行文件失败：%v", err)
	}
	if err := probeExecutableLaunchPolicy(filepath.Join(t.TempDir(), "missing.exe")); err == nil {
		t.Fatal("不存在的可执行文件不应通过预检")
	}
}

// TestProbeConfiguredPsiphonExecutableSuspended 是显式启用的现场只读探针：
// 设置 XEHN_PROBE_PSIPHON_EXE 后才创建挂起进程并立刻终止，用于确认当前机器
// 的策略是否允许目标 Psiphon 映像。默认跳过，不在常规测试中接触真实文件。
func TestProbeConfiguredPsiphonExecutableSuspended(t *testing.T) {
	path := os.Getenv("XEHN_PROBE_PSIPHON_EXE")
	if path == "" {
		t.Skip("未设置 XEHN_PROBE_PSIPHON_EXE")
	}
	if err := probeExecutableLaunchPolicy(path); err != nil {
		t.Fatalf("当前 Windows 策略不允许挂起加载 %s：%v", path, err)
	}
}
