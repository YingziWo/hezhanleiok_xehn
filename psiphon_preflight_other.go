//go:build !windows

package main

// probeExecutableLaunchPolicy 只实现 Windows 代码完整性策略预检；其他平台
// 仍由各自 OS 的进程创建逻辑负责，不从本函数制造平台误报。
func probeExecutableLaunchPolicy(string) error { return nil }
