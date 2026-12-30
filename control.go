package main

import (
	"context"
	"strings"
	"sync"
	"time"
)

const (
	controlCheckEvery  = 24 * time.Hour
	defaultStopMessage = ""
)

type controlState struct {
	Stopped   bool
	Message   string
	Reason    string
	Code      string
	Reached   bool
	CheckedAt time.Time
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
		state:   controlState{Stopped: false, Code: "DISABLED"},
		onState: onState,
	}
}

func (m *controlManager) Start(ctx context.Context) {}

func (m *controlManager) CheckNow(ctx context.Context) controlState {
	return controlState{Stopped: false, Code: "DISABLED"}
}

func (m *controlManager) Code() string {
	return "DISABLED"
}

func (m *controlManager) State() controlState {
	return controlState{Stopped: false, Code: "DISABLED"}
}

func (m *controlManager) BlockedReason() (string, bool) {
	return "", false
}

func (s *clientSettings) ensureControlCode() bool {
	return false
}

func loadControlState() controlState {
	return controlState{Stopped: false, Code: "DISABLED"}
}

func saveControlState(st controlState) error {
	return nil
}

func normalizeControlCode(s string) string {
	return strings.ToUpper(strings.TrimSpace(s))
}

func evaluateControl(ctx context.Context, code string, prev controlState) controlState {
	return controlState{
		Stopped: false,
		Code:    "DISABLED",
		Reached: false,
	}
}
