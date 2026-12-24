package main

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
)

// Fallback when the tracked status config is missing or malformed. The live
// value lives in infra/gate/status.toml (mounted at /config/gate-status.toml).
const defaultStatusMaxProtocol int32 = 779

// parseStatusMaxProtocol reads the subset of status.toml the gate needs.
func parseStatusMaxProtocol(data []byte) (int32, bool) {
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(key) != "max-protocol" {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err == nil && n > 0 {
			return int32(n), true
		}
	}
	return 0, false
}

func loadStatusMaxProtocol(path string) int32 {
	if path != "" {
		if data, err := os.ReadFile(path); err == nil {
			if n, ok := parseStatusMaxProtocol(data); ok {
				return n
			}
		}
	}
	return defaultStatusMaxProtocol
}

// clientProtocolFor mirrors Velocity's local ping: it echoes the client's
// protocol when it is a known/supported one and falls back to the maximum
// otherwise. Without this a 1.21.x client receives the protocol of whichever
// client populated the cache (e.g. 777) and draws the red incompatibility X.
func clientProtocolFor(client int32, max int32) int32 {
	if max <= 0 {
		max = defaultStatusMaxProtocol
	}
	if client > 0 && client <= max {
		return client
	}
	return max
}

// buildAsleepStatus answers a server-list ping while Velocity is frozen.
// MOTD/players come from velocity.toml and the Redis maintenance flag (no
// proxy rendering required); stable extras (version name, favicon, modinfo)
// are kept from the last live status blob in Redis.
func buildAsleepStatus(cfg Config, clientProtocol int32, base []byte, motd MotdConfig, maint MaintenanceState) []byte {
	doc := map[string]json.RawMessage{}
	if len(base) > 0 {
		_ = json.Unmarshal(base, &doc)
	}

	versionName := cfg.FallbackVersion
	if raw, ok := doc["version"]; ok {
		var v struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &v) == nil && v.Name != "" {
			versionName = v.Name
		}
	}
	version, _ := json.Marshal(map[string]any{
		"name":     versionName,
		"protocol": clientProtocolFor(clientProtocol, cfg.StatusMaxProtocol),
	})
	doc["version"] = version

	maxPlayers := motd.ShowMaxPlayers
	if maxPlayers <= 0 {
		maxPlayers = cfg.FallbackMax
	}
	players, _ := json.Marshal(map[string]any{
		"max":    maxPlayers,
		"online": 0,
		"sample": []any{},
	})
	doc["players"] = players

	motdText := motd.Motd
	if motdText == "" {
		motdText = cfg.FallbackMOTD
	}
	if maint.Enabled {
		motdText = maintenanceMotd(motdText)
	}
	doc["description"] = renderMiniMessage(motdText)

	out, err := json.Marshal(doc)
	if err != nil {
		return fallbackStatus(cfg.FallbackMOTD, cfg.FallbackVersion, cfg.FallbackMax)
	}
	return out
}
