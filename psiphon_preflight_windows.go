//go:build windows

package main

import (
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// probeExecutableLaunchPolicy 只验证 Windows 是否允许为该映像创建进程。
// CREATE_SUSPENDED 让主线程保持挂起，创建成功后立即 TerminateProcess；
// 因而可安全用于智能应用控制/WDAC 预检，Psiphon 入口代码从未执行。
func probeExecutableLaunchPolicy(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	cmdLine, err := windows.UTF16PtrFromString(syscall.EscapeArg(abs))
	if err != nil {
		return err
	}
	var startup windows.StartupInfo
	startup.Cb = uint32(unsafe.Sizeof(startup))
	var info windows.ProcessInformation
	err = windows.CreateProcess(nil, cmdLine, nil, nil, false,
		windows.CREATE_SUSPENDED|windows.CREATE_NO_WINDOW, nil, nil, &startup, &info)
	if err != nil {
		return err
	}
	_ = windows.TerminateProcess(info.Process, 1)
	_ = windows.CloseHandle(info.Thread)
	return windows.CloseHandle(info.Process)
}
