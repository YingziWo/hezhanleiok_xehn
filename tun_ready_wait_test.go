//go:build windows

package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestWaitForTunReadyPollsUntilRoutesReady 验证 REST 已就绪但 TUN 尚未创建时，
// 候选验证会继续等待，直到接口 Up 且默认路由指向 TUN 的只读探针成功。
func TestWaitForTunReadyPollsUntilRoutesReady(t *testing.T) {
	attempts := 0
	err := waitForTunReady(context.Background(), time.Millisecond, func() error {
		attempts++
		if attempts < 3 {
			return errors.New("TUN 尚未就绪")
		}
		return nil
	})
	if err != nil || attempts != 3 {
		t.Fatalf("轮询未在探针成功后结束：attempts=%d err=%v", attempts, err)
	}
}

// TestWaitForTunReadyHonorsContext 验证接口持续不就绪时不会无限阻塞候选循环，
// 而是返回最后探测错误并由调用方停止当前候选核心。
func TestWaitForTunReadyHonorsContext(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancel()
	last := errors.New("默认路由仍指向上行网卡")
	start := time.Now()
	err := waitForTunReady(ctx, time.Millisecond, func() error { return last })
	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, last) {
		t.Fatalf("超时错误未保留上下文与最后探针原因：%v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("TUN 等待超时未及时退出：%v", time.Since(start))
	}
}
