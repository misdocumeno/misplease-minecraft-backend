package main

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const defaultMaintenanceMessage = "&cServidor en mantenimiento. Probá de nuevo en unos minutos."

type MaintenanceState struct {
	Enabled bool
	Message string
}

var (
	maintenanceEnabledRe = regexp.MustCompile(`(?i)"enabled"\s*:\s*(true|false)`)
	maintenanceMessageRe = regexp.MustCompile(`"message"\s*:\s*"((?:\\.|[^"\\])*)"`)
)

func parseMaintenanceMessage(raw string) string {
	m := maintenanceMessageRe.FindStringSubmatch(raw)
	if m == nil {
		return defaultMaintenanceMessage
	}
	body := m[1]
	if unquoted, err := strconv.Unquote(`"` + body + `"`); err == nil {
		body = unquoted
	}
	body = strings.ReplaceAll(body, `\n`, "\n")
	if strings.TrimSpace(body) == "" {
		return defaultMaintenanceMessage
	}
	return body
}

// parseMaintenance mirrors VelocityMaintenancePlugin.parseEnabled/parseMessage.
func parseMaintenance(raw string, present bool) MaintenanceState {
	state := MaintenanceState{Message: defaultMaintenanceMessage}
	if !present {
		return state
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return state
	}
	switch strings.ToLower(trimmed) {
	case "1", "true", "on":
		state.Enabled = true
	case "0", "false", "off":
		state.Enabled = false
	default:
		if m := maintenanceEnabledRe.FindStringSubmatch(trimmed); m != nil {
			state.Enabled = strings.EqualFold(m[1], "true")
		}
	}
	if strings.Contains(trimmed, `"message"`) {
		state.Message = parseMaintenanceMessage(trimmed)
	}
	return state
}

type RedisGetter interface {
	GetString(ctx context.Context, key string) (string, bool, error)
}

// MaintenanceWatcher polls the Redis maintenance flag so status pings can
// reflect it while Velocity sleeps. Login checks call Refresh synchronously.
type MaintenanceWatcher struct {
	get   RedisGetter
	key   string
	mu    sync.RWMutex
	state MaintenanceState
}

func NewMaintenanceWatcher(get RedisGetter, key string) *MaintenanceWatcher {
	return &MaintenanceWatcher{get: get, key: key, state: MaintenanceState{Message: defaultMaintenanceMessage}}
}

func (m *MaintenanceWatcher) Refresh(ctx context.Context) MaintenanceState {
	if m == nil || m.get == nil {
		st := MaintenanceState{Message: defaultMaintenanceMessage}
		if m != nil {
			st = m.State()
		}
		return st
	}
	raw, ok, err := m.get.GetString(ctx, m.key)
	if err != nil {
		return m.State()
	}
	st := parseMaintenance(raw, ok)
	m.mu.Lock()
	m.state = st
	m.mu.Unlock()
	return st
}

func (m *MaintenanceWatcher) State() MaintenanceState {
	if m == nil {
		return MaintenanceState{Message: defaultMaintenanceMessage}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	st := m.state
	if st.Message == "" {
		st.Message = defaultMaintenanceMessage
	}
	return st
}

func (m *MaintenanceWatcher) Run(ctx context.Context) {
	if m == nil || m.get == nil {
		return
	}
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		refreshCtx, cancel := context.WithTimeout(ctx, time.Second)
		m.Refresh(refreshCtx)
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
