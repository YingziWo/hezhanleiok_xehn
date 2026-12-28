package main

import "fmt"

// psiphonProbeResult 是启动时对 Psiphon 运行条件的预检结论。Checked 区分
// “尚未检测”和“检测后不可用”，避免界面把后台探测中的短暂状态误报成故障。
type psiphonProbeResult struct {
	Checked bool
	OK      bool
	Path    string
	Reason  string
}

// inspectPsiphonRuntime 依次检查可执行文件、官方配置和 Windows 是否允许
// 创建进程。launchProbe 可注入测试错误；生产路径只创建挂起进程并立即终止，
// 不执行 Psiphon 的任何代码，也不会访问网络、占用 SOCKS 端口或写数据目录。
func inspectPsiphonRuntime(opts options, cDir string, launchProbe func(string) error) psiphonProbeResult {
	result := psiphonProbeResult{Checked: true}
	exe, err := resolvePsiphonExe(opts, cDir)
	if err != nil {
		result.Reason = "Psiphon 不可用：缺少可执行的 core\\psiphon.exe"
		return result
	}
	result.Path = exe
	if _, err := resolvePsiphonClientConfig(cDir); err != nil {
		result.Reason = "Psiphon 不可用：缺少官方配置 core\\client.config"
		return result
	}
	if err := launchProbe(exe); err != nil {
		if isPolicyBlocked(err) {
			result.Reason = "Windows 代码完整性策略已阻止 psiphon.exe；请使用受信任签名的版本或检查智能应用控制"
			return result
		}
		result.Reason = fmt.Sprintf("Psiphon 进程无法启动：%v", err)
		return result
	}
	result.OK = true
	return result
}

// probePsiphonRuntime 是 GUI 启动预检入口，复用真实连接完全相同的路径解析。
func probePsiphonRuntime(opts options, cDir string) psiphonProbeResult {
	return inspectPsiphonRuntime(opts, cDir, probeExecutableLaunchPolicy)
}
