package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBundledCoreHashVerificationIsOffline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mihomo.exe")
	if err := os.WriteFile(path, []byte("offline-core-fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	previous := bundledCoreSHA256
	defer func() { bundledCoreSHA256 = previous }()

	bundledCoreSHA256 = ""
	hash, matched, err := verifyBundledCoreFile(path)
	if !errors.Is(err, errCoreBaseline) || matched || len(hash) != 64 {
		t.Fatalf("缺少内嵌基线时应明确降级：hash=%q matched=%v err=%v", hash, matched, err)
	}
	bundledCoreSHA256 = hash
	got, matched, err := verifyBundledCoreFile(path)
	if err != nil || !matched || got != hash {
		t.Fatalf("相同文件未通过离线基线校验：got=%q matched=%v err=%v", got, matched, err)
	}
	bundledCoreSHA256 = strings.Repeat("0", 64)
	got, matched, err = verifyBundledCoreFile(path)
	if err != nil || matched || got != hash {
		t.Fatalf("不同文件应报告哈希不同：got=%q matched=%v err=%v", got, matched, err)
	}
}
