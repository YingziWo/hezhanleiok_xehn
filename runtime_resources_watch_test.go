package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRuntimeResourceChangeObserved(t *testing.T) {
	backups := map[string]struct{}{}
	if runtimeResourceChangeObserved([]byte("a"), nil, []byte("a"), nil, backups, backups) {
		t.Fatal("相同内容不应触发运行期修改告警")
	}
	if !runtimeResourceChangeObserved([]byte("a"), nil, []byte("b"), nil, backups, backups) {
		t.Fatal("内容变化应触发告警")
	}
	if !runtimeResourceChangeObserved([]byte("a"), nil, nil, os.ErrNotExist, backups, backups) {
		t.Fatal("运行中删除资源文件应触发告警并重建")
	}
	newBackup := map[string]struct{}{"runtime-resources.corrupt-1.bak": {}}
	if !runtimeResourceChangeObserved([]byte("a"), nil, []byte("a"), nil, backups, newBackup) {
		t.Fatal("另一实例新建损坏备份时，主实例也应触发告警")
	}
	if runtimeResourceChangeObserved([]byte("a"), nil, []byte("a"), nil, newBackup, newBackup) {
		t.Fatal("已知损坏备份不应重复触发告警")
	}
}

func TestRuntimeResourceBackupSet(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, runtimeResourcesFileName)
	backup := filepath.Join(dir, "runtime-resources.corrupt-20261230T083841.000000000Z.bak")
	if err := os.WriteFile(backup, []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := runtimeResourceBackupSet(path)
	if _, ok := got[filepath.Base(backup)]; !ok || len(got) != 1 {
		t.Fatalf("未识别损坏备份集合：%v", got)
	}
}
