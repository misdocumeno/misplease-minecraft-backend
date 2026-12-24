package main

import (
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	ListenTCP          string
	ListenBedrockTCP   string
	ListenUDP          string
	UpstreamTCP        string
	UpstreamBedrockTCP string
	UpstreamUDP        string
	RedisURL           string
	HibernateStateKey  string
	WakeKey            string
	ProxyName          string
	WakeTimeout        time.Duration
	DialTimeout        time.Duration
	ProbeInterval      time.Duration
	StatusRefresh      time.Duration
	StatusMaxAge       time.Duration
	StatusCacheKey     string
	PongCacheKey       string
	VelocityToml       string
	MaintenanceKey     string
	StatusProtocolFile string
	StatusMaxProtocol  int32
	MetricsAddr        string
	StatusHost         string
	StatusPort         uint16
	StatusProtocol     int32
	FallbackMOTD       string
	FallbackVersion    string
	FallbackMax        int
}

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envDuration(key string, def time.Duration) time.Duration {
	raw := env(key, "")
	if raw == "" {
		return def
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return def
	}
	return d
}

func envInt(key string, def int) int {
	raw := env(key, "")
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	return n
}

func loadConfig() Config {
	statusProtocolFile := env("GATE_STATUS_PROTOCOL_FILE", "/config/gate-status.toml")
	return Config{
		ListenTCP:          env("GATE_LISTEN_TCP", ":25565"),
		ListenBedrockTCP:   env("GATE_LISTEN_BEDROCK_TCP", ":19132"),
		ListenUDP:          env("GATE_LISTEN_UDP", ":19132"),
		UpstreamTCP:        env("GATE_UPSTREAM_TCP", "velocity:25577"),
		UpstreamBedrockTCP: env("GATE_UPSTREAM_BEDROCK_TCP", "velocity:19132"),
		UpstreamUDP:        env("GATE_UPSTREAM_UDP", "velocity:19132"),
		RedisURL:           os.Getenv("REDIS_URL"),
		HibernateStateKey:  env("GATE_STATE_KEY", "misplease:hibernate:state"),
		WakeKey:            env("GATE_WAKE_KEY", "misplease:hibernate:wake:velocity"),
		ProxyName:          env("GATE_PROXY_NAME", "velocity"),
		WakeTimeout:        envDuration("GATE_WAKE_TIMEOUT", 25*time.Second),
		DialTimeout:        envDuration("GATE_DIAL_TIMEOUT", 5*time.Second),
		ProbeInterval:      envDuration("GATE_PROBE_INTERVAL", 250*time.Millisecond),
		StatusRefresh:      envDuration("GATE_STATUS_REFRESH", 5*time.Minute),
		StatusMaxAge:       envDuration("GATE_STATUS_MAX_AGE", 24*time.Hour),
		StatusCacheKey:     env("GATE_STATUS_CACHE_KEY", "misplease:proxy:status"),
		PongCacheKey:       env("GATE_PONG_CACHE_KEY", "misplease:proxy:raknet:status"),
		VelocityToml:       env("GATE_VELOCITY_TOML", "/config/velocity.toml"),
		MaintenanceKey:     env("GATE_MAINTENANCE_KEY", "misplease:maintenance"),
		StatusProtocolFile: statusProtocolFile,
		StatusMaxProtocol:  loadStatusMaxProtocol(statusProtocolFile),
		MetricsAddr:        env("GATE_METRICS_ADDR", ":9101"),
		StatusHost:         env("GATE_STATUS_HOST", "localhost"),
		StatusPort:         uint16(envInt("GATE_STATUS_PORT", 25565)),
		StatusProtocol:     int32(envInt("GATE_STATUS_PROTOCOL", 0)),
		FallbackMOTD:       env("GATE_FALLBACK_MOTD", "MisPlease"),
		FallbackVersion:    env("GATE_FALLBACK_VERSION", "1.21+"),
		FallbackMax:        envInt("GATE_FALLBACK_MAX", 20),
	}
}
