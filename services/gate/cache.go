package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"
)

type StatusMeta struct {
	Host     string `json:"host"`
	Port     uint16 `json:"port"`
	Protocol int32  `json:"protocol"`
}

type statusEnvelope struct {
	SavedAt  time.Time       `json:"savedAt"`
	Status   json.RawMessage `json:"status"`
	Host     string          `json:"host,omitempty"`
	Port     uint16          `json:"port,omitempty"`
	Protocol int32           `json:"protocol,omitempty"`
}

type StatusCache struct {
	mu       sync.RWMutex
	status   []byte
	savedAt  time.Time
	meta     StatusMeta
	hasMeta  bool
	maxAge   time.Duration
	fallback []byte
	redis    *Redis
	key      string
}

func NewStatusCache(redis *Redis, key string, maxAge time.Duration, fallback []byte) *StatusCache {
	return &StatusCache{redis: redis, key: key, maxAge: maxAge, fallback: fallback}
}

func (c *StatusCache) Load(ctx context.Context) error {
	if c.redis == nil {
		return nil
	}
	raw, ok, err := c.redis.GetString(ctx, c.key)
	if err != nil || !ok {
		return err
	}
	var env statusEnvelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		return err
	}
	if !json.Valid(env.Status) {
		return nil
	}
	c.mu.Lock()
	c.status = append([]byte(nil), env.Status...)
	c.savedAt = env.SavedAt
	if env.Host != "" {
		c.meta = StatusMeta{Host: env.Host, Port: env.Port, Protocol: env.Protocol}
		c.hasMeta = true
	}
	c.mu.Unlock()
	return nil
}

func (c *StatusCache) Store(ctx context.Context, raw []byte, meta StatusMeta) error {
	if !json.Valid(raw) {
		return json.Unmarshal(raw, new(any))
	}
	now := time.Now().UTC()
	c.mu.Lock()
	c.status = append([]byte(nil), raw...)
	c.savedAt = now
	c.meta = meta
	c.hasMeta = true
	c.mu.Unlock()
	if c.redis == nil {
		return nil
	}
	env := statusEnvelope{
		SavedAt: now, Status: json.RawMessage(raw),
		Host: meta.Host, Port: meta.Port, Protocol: meta.Protocol,
	}
	body, err := json.Marshal(env)
	if err != nil {
		return err
	}
	return c.redis.Set(ctx, c.key, string(body))
}

// Response returns the cached status, with online=0 while the proxy sleeps.
// If the cache is missing or older than maxAge, it falls back to the generic blob.
func (c *StatusCache) Response(patched bool) ([]byte, bool) {
	c.mu.RLock()
	raw := append([]byte(nil), c.status...)
	saved := c.savedAt
	c.mu.RUnlock()
	if len(raw) == 0 || (c.maxAge > 0 && time.Since(saved) > c.maxAge) {
		return append([]byte(nil), c.fallback...), false
	}
	if patched {
		out, err := patchStatus(raw, 0, true)
		if err != nil {
			return append([]byte(nil), c.fallback...), false
		}
		return out, true
	}
	out, err := patchStatus(raw, statusOnline(raw), false)
	if err != nil {
		return append([]byte(nil), c.fallback...), false
	}
	return out, true
}

// Base returns the raw cached status (used only for stable extras: version
// name, favicon, modinfo). It never serves MOTD/players/version.protocol:
// those are built from velocity.toml, the maintenance flag and the client.
func (c *StatusCache) Base() ([]byte, bool) {
	c.mu.RLock()
	raw := append([]byte(nil), c.status...)
	maxAge := c.maxAge
	saved := c.savedAt
	c.mu.RUnlock()
	if len(raw) == 0 {
		return nil, false
	}
	if maxAge > 0 && time.Since(saved) > maxAge {
		return nil, false
	}
	return raw, true
}

func (c *StatusCache) Meta() (StatusMeta, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.meta, c.hasMeta
}

func statusOnline(raw []byte) int {
	var doc struct {
		Players struct {
			Online int `json:"online"`
		} `json:"players"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return 0
	}
	return doc.Players.Online
}

type pongEnvelope struct {
	SavedAt time.Time `json:"savedAt"`
	GUID    string    `json:"guid"`
	Server  string    `json:"server"`
}

type PongCache struct {
	mu       sync.Mutex
	guid     []byte
	server   []byte
	savedAt  time.Time
	redis    *Redis
	key      string
	lastSave time.Time
}

func NewPongCache(redis *Redis, key string) *PongCache {
	return &PongCache{redis: redis, key: key}
}

func (c *PongCache) Load(ctx context.Context) {
	if c.redis == nil {
		return
	}
	raw, ok, err := c.redis.GetString(ctx, c.key)
	if err != nil || !ok {
		return
	}
	var env pongEnvelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil || env.Server == "" {
		return
	}
	guid, _ := hex.DecodeString(env.GUID)
	if len(guid) != 8 {
		guid = make([]byte, 8)
	}
	c.mu.Lock()
	c.guid = guid
	c.server = []byte(env.Server)
	c.savedAt = env.SavedAt
	c.mu.Unlock()
}

func (c *PongCache) Update(guid, server []byte) {
	if len(server) == 0 {
		return
	}
	c.mu.Lock()
	changed := string(c.server) != string(server) || string(c.guid) != string(guid)
	if !changed && time.Since(c.lastSave) < 5*time.Minute {
		c.mu.Unlock()
		return
	}
	c.guid = append([]byte(nil), guid...)
	c.server = append([]byte(nil), server...)
	c.savedAt = time.Now().UTC()
	c.lastSave = c.savedAt
	redis := c.redis
	key := c.key
	guidHex := hex.EncodeToString(c.guid)
	serverCopy := string(c.server)
	savedAt := c.savedAt
	c.mu.Unlock()
	if redis == nil {
		return
	}
	body, _ := json.Marshal(pongEnvelope{SavedAt: savedAt, GUID: guidHex, Server: serverCopy})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = redis.Set(ctx, key, string(body))
}

// Pong builds an unconnected pong for a client ping, patching online players
// to zero when the proxy is asleep.
func isRakNetPing(p []byte) bool {
	// Unconnected Ping: 0x01 | time (8) | magic (16) | client GUID (8).
	// Older clients omitted the GUID, so accept 25 bytes too.
	return len(p) >= 25 && p[0] == 0x01 && bytes.Equal(p[9:25], raknetMagic)
}

func (c *PongCache) Pong(ping []byte, asleep bool) []byte {
	if !isRakNetPing(ping) {
		return nil
	}
	c.mu.Lock()
	guid := append([]byte(nil), c.guid...)
	server := append([]byte(nil), c.server...)
	c.mu.Unlock()
	if len(guid) != 8 {
		guid = make([]byte, 8)
	}
	if len(server) == 0 {
		server = []byte("MCPE;MisPlease;0;1.21+;0;20;0;")
	}
	if asleep {
		server = patchBedrockOnline(server, 0)
	}
	return buildUnconnectedPong(ping[1:9], guid, server)
}
