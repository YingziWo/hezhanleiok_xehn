package main

import (
	"bytes"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func captureSettingsLog(t *testing.T, fn func()) string {
	t.Helper()
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(old)
	fn()
	return buf.String()
}

func TestSettingsCorruptFileBackedUpAndLogged(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("WARP_CLIENT_HOME", dir)
	path := filepath.Join(dir, settingsName)
	broken := []byte(`{"proto":"awg",`)
	if err := os.WriteFile(path, broken, 0o600); err != nil {
		t.Fatal(err)
	}
	var got clientSettings
	logs := captureSettingsLog(t, func() { got = loadSettings() })
	if got.SchemaVersion != settingsSchemaVersion || got.Proto != protoAWG {
		t.Fatalf("损坏配置未回退到当前默认值：%+v", got)
	}
	backups, err := filepath.Glob(filepath.Join(dir, "settings.corrupt-*.bak"))
	if err != nil || len(backups) != 1 {
		t.Fatalf("损坏配置应保留一个备份：%v %v", backups, err)
	}
	raw, err := os.ReadFile(backups[0])
	if err != nil || !bytes.Equal(raw, broken) {
		t.Fatalf("损坏备份内容不一致：%v %q", err, raw)
	}
	if !strings.Contains(logs, "损坏") || !strings.Contains(logs, filepath.Base(backups[0])) {
		t.Fatalf("损坏回退缺少迁移日志：%q", logs)
	}
}

func TestSettingsSchemaMigrationLogsAndPersistsCurrentVersion(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("WARP_CLIENT_HOME", dir)
	path := filepath.Join(dir, settingsName)
	old := `{"schema_version":1,"tun":true,"ipv6":true,"proto":"awg"}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	var got clientSettings
	logs := captureSettingsLog(t, func() { got = loadSettings() })
	if got.SchemaVersion != settingsSchemaVersion || got.CaptureMode != captureTun || got.IPFamily != famV6 {
		t.Fatalf("v1 迁移结果错误：%+v", got)
	}
	for _, want := range []string{"schema 1 -> 3", "旧 tun 开关", "旧 ipv6 开关"} {
		if !strings.Contains(logs, want) {
			t.Fatalf("迁移日志缺少 %q：%q", want, logs)
		}
	}
	if err := saveSettings(got); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("原子保存后的 settings.json 不是有效 JSON：%v", err)
	}
	if string(fields["schema_version"]) != "3" {
		t.Fatalf("schema_version=%s，期望 3", fields["schema_version"])
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("原子保存后残留 settings.json.tmp：%v", err)
	}
}

func TestSettingsAtomicSaveReplacesValidFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("WARP_CLIENT_HOME", dir)
	path := filepath.Join(dir, settingsName)
	if err := os.WriteFile(path, []byte(`{"proto":"awg"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := defaultSettings()
	s.Proto = protoWG
	s.ControlCode = "ABCD-EFGH-JKMN-PQRS" // 旧字段不得再持久化或恢复远程停用语义
	if err := saveSettings(s); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("替换后的文件无效：%v", err)
	}
	if _, ok := fields["schema_version"]; !ok {
		t.Fatal("当前保存缺少 schema_version")
	}
	if _, ok := fields["control_code"]; ok {
		t.Fatal("旧远程控制字段不应再写入 settings.json")
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("临时文件未清理：%v", err)
	}
}
