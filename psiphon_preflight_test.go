package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writePsiphonProbeFiles(t *testing.T, withExe, withConfig bool) string {
	t.Helper()
	dir := t.TempDir()
	if withExe {
		if err := os.WriteFile(filepath.Join(dir, "psiphon.exe"), []byte("MZ-placeholder"), 0o600); err != nil {
			t.Fatalf("写入占位 psiphon.exe：%v", err)
		}
	}
	if withConfig {
		if err := os.WriteFile(filepath.Join(dir, "client.config"), []byte("{}"), 0o600); err != nil {
			t.Fatalf("写入占位 client.config：%v", err)
		}
	}
	return dir
}

// TestResolvePsiphonExePrefersIsolatedBuild 确认便携目录同时存在上游原装
// psiphon.exe 与项目隔离构建 psiphon-xehn.exe 时会优先使用后者，删除自构建
// 后又能在不修改正式文件的情况下回落到原装 sidecar。
func TestResolvePsiphonExePrefersIsolatedBuild(t *testing.T) {
	t.Setenv("PSIPHON_EXE", "")
	dir := writePsiphonProbeFiles(t, true, true)
	custom := filepath.Join(dir, "psiphon-xehn.exe")
	if err := os.WriteFile(custom, []byte("MZ-custom"), 0o600); err != nil {
		t.Fatalf("写入隔离 sidecar 占位文件：%v", err)
	}
	if got, err := resolvePsiphonExe(options{}, dir); err != nil || got != custom {
		t.Fatalf("未优先选择隔离 sidecar：got=%q err=%v", got, err)
	}
	if err := os.Remove(custom); err != nil {
		t.Fatalf("删除隔离 sidecar 占位文件：%v", err)
	}
	want := filepath.Join(dir, "psiphon.exe")
	if got, err := resolvePsiphonExe(options{}, dir); err != nil || got != want {
		t.Fatalf("隔离 sidecar 不存在时未回落到原装文件：got=%q err=%v", got, err)
	}
}

// TestInspectPsiphonRuntimeFailures 验证缺失可执行文件、缺失官方配置及
// Windows 策略拒绝三种情况都会在启动预检阶段得到可直接展示的中文原因，
// 且前两种缺失不会调用进程探测。
func TestInspectPsiphonRuntimeFailures(t *testing.T) {
	t.Setenv("PSIPHON_EXE", "")
	t.Setenv("PSIPHON_CONFIG", "")

	t.Run("缺少可执行文件", func(t *testing.T) {
		dir := writePsiphonProbeFiles(t, false, true)
		called := false
		got := inspectPsiphonRuntime(options{}, dir, func(string) error {
			called = true
			return nil
		})
		if !got.Checked || got.OK || called || !strings.Contains(got.Reason, "psiphon.exe") {
			t.Fatalf("缺少可执行文件预检错误：%+v called=%v", got, called)
		}
	})

	t.Run("缺少官方配置", func(t *testing.T) {
		dir := writePsiphonProbeFiles(t, true, false)
		called := false
		got := inspectPsiphonRuntime(options{}, dir, func(string) error {
			called = true
			return nil
		})
		if !got.Checked || got.OK || called || !strings.Contains(got.Reason, "client.config") {
			t.Fatalf("缺少配置预检错误：%+v called=%v", got, called)
		}
	})

	t.Run("Windows策略阻止", func(t *testing.T) {
		dir := writePsiphonProbeFiles(t, true, true)
		got := inspectPsiphonRuntime(options{}, dir, func(string) error {
			return errors.New("CreateProcess: An Application Control policy has blocked this file (WinError 4551)")
		})
		if !got.Checked || got.OK || !strings.Contains(got.Reason, "代码完整性策略") || !strings.Contains(got.Reason, "签名") {
			t.Fatalf("策略阻止分类错误：%+v", got)
		}
	})
}

func TestInspectPsiphonRuntimeReady(t *testing.T) {
	t.Setenv("PSIPHON_EXE", "")
	t.Setenv("PSIPHON_CONFIG", "")
	dir := writePsiphonProbeFiles(t, true, true)
	probed := ""
	got := inspectPsiphonRuntime(options{}, dir, func(path string) error {
		probed = path
		return nil
	})
	if !got.Checked || !got.OK || got.Reason != "" {
		t.Fatalf("就绪预检错误：%+v", got)
	}
	if probed != got.Path || probed != filepath.Join(dir, "psiphon.exe") {
		t.Fatalf("未探测解析出的真实路径：probed=%q result=%q", probed, got.Path)
	}
}

// TestExitBlockReasonUsesPsiphonPreflight 确认设置页副标题与点击处理共用的
// 原因函数会先拦住“检测中”和“策略阻止”，只有预检通过才允许选择 Psiphon。
func TestExitBlockReasonUsesPsiphonPreflight(t *testing.T) {
	newUI := func(p psiphonProbeResult) *natUI {
		return &natUI{m: &natModel{
			proto: protoAWG, psiphonProbe: p,
			set: clientSettings{IPFamily: famV4},
		}}
	}
	if got := newUI(psiphonProbeResult{}).exitBlockReason("psiphon"); !strings.Contains(got, "正在检测") {
		t.Fatalf("未预检时未返回检测提示：%q", got)
	}
	blocked := psiphonProbeResult{Checked: true, Reason: "Windows 策略已阻止"}
	if got := newUI(blocked).exitBlockReason("psiphon"); got != blocked.Reason {
		t.Fatalf("策略阻止原因未透传：got=%q want=%q", got, blocked.Reason)
	}
	if got := newUI(psiphonProbeResult{Checked: true, OK: true}).exitBlockReason("psiphon"); got != "" {
		t.Fatalf("预检就绪仍被阻止：%q", got)
	}
}

// TestPsiphonActionCanDisableBlockedLegacySelection 验证保存过 psiphon=true
// 的用户在升级后遇到策略拦截时仍能关闭开关；若只能阻止开启而不能关闭，
// doConnect 的预检会把用户永久困在无法退出的旧设置里。
func TestPsiphonActionCanDisableBlockedLegacySelection(t *testing.T) {
	t.Setenv("WARP_CLIENT_HOME", t.TempDir())
	blocked := psiphonProbeResult{Checked: true, Reason: "Windows 策略已阻止"}
	m := newNatModel()
	m.proto = protoAWG
	m.set.IPFamily = famV4
	m.psiphonProbe = blocked
	u := &natUI{m: m}

	u.action("psiphon")
	if m.psiphon {
		t.Fatal("预检失败时不应允许新开启 Psiphon")
	}

	m.psiphon = true
	u.action("psiphon")
	if m.psiphon {
		t.Fatal("旧设置已开启且预检失败时，用户仍应能关闭 Psiphon")
	}
}
