package main

import (
	"context"
	"strconv"
	"strings"
	"sync"
)

type controlState struct {
	Stopped bool
	Reason  string
}

type controlManager struct {
	mu      sync.RWMutex
	code    string
	state   controlState
	onState func(controlState)
}

func newControlManager(onState func(controlState)) *controlManager {
	return &controlManager{
		code:    "DISABLED",
		onState: onState,
	}
}

func (m *controlManager) Start(ctx context.Context) {
	// 已移除后台定时轮询逻辑
}

func (m *controlManager) CheckNow(ctx context.Context) controlState {
	return controlState{Stopped: false}
}

func (m *controlManager) Code() string {
	return "DISABLED"
}

func (m *controlManager) State() controlState {
	return controlState{Stopped: false}
}

func (m *controlManager) BlockedReason() (string, bool) {
	return "", false
}

// 以下为原 control.go 中被其他文件复用的本地纯辅助函数（无网络及硬件采集行为）

func itoa(v int64) string {
	return strconv.FormatInt(v, 10)
}

func shortVersion() string {
	v := strings.TrimSpace(appVersion)
	if v == "" {
		return "dev"
	}
	return v
}

func normalizeControlCode(s string) string {
	return strings.ToUpper(strings.TrimSpace(s))
}

func tr(s string) string {
	return s
}
