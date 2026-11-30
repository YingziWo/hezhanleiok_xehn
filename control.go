package main

import (
	"context"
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



