//go:build !windows

package main

import "fmt"

// verifyRunningTunAdapter 在非 Windows 构建中无法核对 WinTUN，因此明确返回
// 未确认，避免把尚未验证的宿主机接管误报为成功。
func verifyRunningTunAdapter(string) error {
	return fmt.Errorf("WinTUN 适配器核对仅支持 Windows")
}
