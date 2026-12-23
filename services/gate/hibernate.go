package main

import (
	"context"
	"encoding/json"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// HibernateAPI is the small surface the gate needs from Redis. Keeping it an
// interface lets integration tests use an in-memory implementation.
type HibernateAPI interface {
	IsAsleep(ctx context.Context) (bool, error)
	RequestWake(ctx context.Context) error
}

type Hibernate struct {
	redis    *Redis
	stateKey string
	wakeKey  string
	proxy    string

	mu         sync.Mutex
	lastAsleep bool
	lastSet    time.Time
}

func NewHibernate(redis *Redis, stateKey, wakeKey, proxy string) *Hibernate {
	return &Hibernate{redis: redis, stateKey: stateKey, wakeKey: wakeKey, proxy: proxy}
}

func (h *Hibernate) IsAsleep(ctx context.Context) (bool, error) {
	raw, ok, err := h.redis.GetString(ctx, h.stateKey)
	if err != nil {
		h.mu.Lock()
		defer h.mu.Unlock()
		if time.Since(h.lastSet) < 30*time.Second {
			return h.lastAsleep, err
		}
		return false, err
	}
	asleep := false
	if ok && raw != "" {
		var state map[string]any
		if err := json.Unmarshal([]byte(raw), &state); err == nil {
			if v, ok := state[h.proxy]; ok {
				asleep = valueIsAsleep(v)
			}
		}
	}
	h.mu.Lock()
	h.lastAsleep = asleep
	h.lastSet = time.Now()
	h.mu.Unlock()
	return asleep, nil
}

func valueIsAsleep(v any) bool {
	switch t := v.(type) {
	case string:
		return t == "asleep"
	case bool:
		return t
	default:
		return false
	}
}

func (h *Hibernate) RequestWake(ctx context.Context) error {
	_, err := h.redis.SetNXEX(ctx, h.wakeKey, strconv.FormatInt(time.Now().UnixMilli(), 10), 120)
	return err
}

// StateTracker polls the hibernate state for cheap UDP/status decisions. Login
// refreshes synchronously so the freeze race window is only Redis latency.
type StateTracker struct {
	h      HibernateAPI
	asleep atomic.Bool
}

func NewStateTracker(h HibernateAPI) *StateTracker {
	return &StateTracker{h: h}
}

func (t *StateTracker) Run(ctx context.Context) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		t.Refresh(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (t *StateTracker) Refresh(ctx context.Context) bool {
	v, err := t.h.IsAsleep(ctx)
	if err == nil {
		t.asleep.Store(v)
	}
	return t.asleep.Load()
}

func (t *StateTracker) Asleep() bool {
	return t.asleep.Load()
}

// StaticHibernate is a fail-open fallback used only when REDIS_URL is absent
// (local experiments/tests). Production always has Redis.
type StaticHibernate struct {
	mu     sync.Mutex
	asleep bool
	wakes  int
}

func (s *StaticHibernate) IsAsleep(context.Context) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.asleep, nil
}

func (s *StaticHibernate) RequestWake(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wakes++
	return nil
}
