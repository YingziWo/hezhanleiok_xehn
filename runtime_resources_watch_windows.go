package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// runtimeResourcesWatchLoop 让已经运行的 GUI 也能发现资源文件在运行期间被改写。
// 运行中的协议参数仍使用启动快照，不热更新；这里只负责即时修复损坏文件并提示用户。
func (u *natUI) runtimeResourcesWatchLoop() {
	path, err := runtimeResourcesPath()
	if err != nil {
		return
	}
	previousRaw, previousReadErr := os.ReadFile(path)
	previousBackups := runtimeResourceBackupSet(path)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-u.ctx.Done():
			return
		case <-ticker.C:
		}
		currentRaw, readErr := os.ReadFile(path)
		currentBackups := runtimeResourceBackupSet(path)
		if !runtimeResourceChangeObserved(previousRaw, previousReadErr, currentRaw, readErr, previousBackups, currentBackups) {
			continue
		}
		// 文件被删除、截断或写入非法 JSON 时复用启动加载器：它负责备份、默认回落与原子写回。
		// 合法自定义值不会写回，但主实例仍不热应用，等下次启动生效。
		if readErr == nil || os.IsNotExist(readErr) {
			_, _ = loadRuntimeResourcesAt(path)
		}
		previousRaw, previousReadErr = os.ReadFile(path)
		// 重新读取备份集合，把本函数刚创建的 .corrupt 备份纳入已知集合，避免下一轮重复告警。
		previousBackups = runtimeResourceBackupSet(path)
		u.sync(func() {
			u.addRuntimeResourceModificationWarning(true)
			u.invalidate()
		})
	}
}

// runtimeResourceChangeObserved 只比较内容与损坏备份集合，不用 mtime 判断，
// 避免编辑器重写相同内容、时间同步或杀毒软件触碰时间戳造成误报。
func runtimeResourceChangeObserved(previousRaw []byte, previousErr error, currentRaw []byte, currentErr error, previousBackups, currentBackups map[string]struct{}) bool {
	previousExists := previousErr == nil
	currentExists := currentErr == nil
	if previousExists != currentExists {
		return true
	}
	if currentExists && !bytes.Equal(previousRaw, currentRaw) {
		return true
	}
	for name := range currentBackups {
		if _, ok := previousBackups[name]; !ok {
			return true
		}
	}
	return false
}

func runtimeResourceBackupSet(path string) map[string]struct{} {
	out := map[string]struct{}{}
	dir := filepath.Dir(path)
	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	prefix := base + ".corrupt-"
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() && strings.HasPrefix(name, prefix) && strings.HasSuffix(name, ".bak") {
			out[name] = struct{}{}
		}
	}
	return out
}
