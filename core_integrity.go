package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// bundledCoreSHA256 由 pack.ps1 按实际打入便携包的核心计算并注入。
// 它只用于完全离线的安装包完整性校验，不依赖 GitHub、系统代理或 XEHN 连接。
var bundledCoreSHA256 string

var errCoreBaseline = errors.New("未配置内置核心 SHA-256 基线")

// verifyBundledCoreFile 流式计算本地核心 SHA-256，并与编译时内嵌基线比较。
// 第二个返回值仅表示是否与内置基线完全一致；自备或已升级核心可能合法地
// 不同于内置基线，界面应显示“未确认来源”，不能据此伪称文件损坏。
func verifyBundledCoreFile(path string) (hash string, matched bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", false, err
	}
	hash = strings.ToUpper(hex.EncodeToString(h.Sum(nil)))
	want := strings.TrimSpace(bundledCoreSHA256)
	if want == "" {
		return hash, false, errCoreBaseline
	}
	if len(want) != sha256.Size*2 {
		return hash, false, fmt.Errorf("内置核心 SHA-256 基线格式错误")
	}
	if _, err := hex.DecodeString(want); err != nil {
		return hash, false, fmt.Errorf("内置核心 SHA-256 基线格式错误")
	}
	return hash, strings.EqualFold(hash, want), nil
}

func coreIntegrityLabel(hash string, matched bool, err error) string {
	switch {
	case errors.Is(err, errCoreBaseline):
		return "未配置内置基线"
	case err != nil:
		return "读取失败"
	case matched:
		return "内置SHA-256一致"
	default:
		return "哈希不同于内置基线"
	}
}
