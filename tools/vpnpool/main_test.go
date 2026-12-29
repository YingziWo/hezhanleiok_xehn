package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// writeVantageSnapshot 写出一个独立出口视角的快照，模拟 Actions 矩阵中
// Ubuntu/Windows/macOS 各自上传的 nodes.json。
func writeVantageSnapshot(t *testing.T, dir, sub string, nodes []node) {
	t.Helper()
	target := filepath.Join(dir, sub)
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(poolSnapshot{Nodes: nodes})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "nodes.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestMergeSnapshotsDirUnionsIndependentVantages 验证不同出口快照会按
// IP+协议+端口去重合并，同一节点同时提供 TCP/UDP 时不会被错误丢掉。
func TestMergeSnapshotsDirUnionsIndependentVantages(t *testing.T) {
	dir := t.TempDir()
	shared := node{IP: "203.0.113.10", Port: 443, Proto: "tcp", Profile: "shared"}
	tcp := node{IP: "203.0.113.10", Port: 443, Proto: "tcp", Profile: "shared"}
	udp := node{IP: "203.0.113.10", Port: 1194, Proto: "udp", Profile: "udp"}
	writeVantageSnapshot(t, dir, "ubuntu", []node{shared})
	writeVantageSnapshot(t, dir, "windows", []node{tcp, udp})
	got, count, err := mergeSnapshotsDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if count != 2 || len(got) != 2 {
		t.Fatalf("合并结果错误：vantages=%d nodes=%v", count, got)
	}
}
