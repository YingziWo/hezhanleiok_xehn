package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeVantageSnapshot 写出一个独立出口视角的快照，模拟直连与 WARP
// 在同一轮抓取得到的 nodes.json。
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
	writeVantageSnapshot(t, dir, "direct", []node{shared})
	writeVantageSnapshot(t, dir, "warp", []node{tcp, udp})
	got, count, err := mergeSnapshotsDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if count != 2 || len(got) != 2 {
		t.Fatalf("合并结果错误：vantages=%d nodes=%v", count, got)
	}
}

// TestUpdateWorkflowUsesCurlFormatForHTTPCode 防止 curl -w 的 %{http_code}
// 被误写成 shell 变量 ${http_code}；后者在 set -u 下会使云工作流失败。
func TestUpdateWorkflowUsesCurlFormatForHTTPCode(t *testing.T) {
	raw, err := os.ReadFile("../../.github/workflows/update-vpnpool.yml")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, "${http_code}") {
		t.Fatal("curl -w 不能使用未定义的 shell 变量 ${http_code}")
	}
	if got := strings.Count(text, "%{http_code}"); got < 2 {
		t.Fatalf("raw 与 CDN 验证都应使用 curl 格式串，实际出现 %d 次", got)
	}
	if strings.Contains(text, "upload-artifact") || strings.Contains(text, "download-artifact") {
		t.Fatal("update-vpnpool 不应再上传或下载 Artifact")
	}
}
