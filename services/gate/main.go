package main

import (
	"context"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func healthcheck() int {
	cfg := loadConfig()
	addr := cfg.MetricsAddr
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	if strings.HasPrefix(addr, "0.0.0.0:") {
		addr = "127.0.0.1:" + strings.TrimPrefix(addr, "0.0.0.0:")
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get("http://" + addr + "/healthz")
	if err != nil {
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}

	cfg := loadConfig()
	logger := log.New(os.Stdout, "", log.LstdFlags|log.LUTC)
	metrics := &Metrics{}

	var redis *Redis
	var hib HibernateAPI
	if cfg.RedisURL != "" {
		r, err := ParseRedisURL(cfg.RedisURL, 3*time.Second)
		if err != nil {
			logger.Printf("redis config error: %v (running fail-open)", err)
			hib = &StaticHibernate{}
		} else {
			redis = r
			hib = NewHibernate(redis, cfg.HibernateStateKey, cfg.WakeKey, cfg.ProxyName)
		}
	} else {
		logger.Printf("REDIS_URL unset; running fail-open")
		hib = &StaticHibernate{}
	}

	fallback := fallbackStatus(cfg.FallbackMOTD, cfg.FallbackVersion, cfg.FallbackMax)
	cache := NewStatusCache(redis, cfg.StatusCacheKey, cfg.StatusMaxAge, fallback)
	pong := NewPongCache(redis, cfg.PongCacheKey)
	loadCtx, loadCancel := context.WithTimeout(context.Background(), 3*time.Second)
	if err := cache.Load(loadCtx); err != nil {
		logger.Printf("status cache load failed: %v", err)
	}
	pong.Load(loadCtx)
	loadCancel()

	tracker := NewStateTracker(hib)
	waker := NewWaker(cfg, hib, metrics, logger)
	var maint *MaintenanceWatcher
	if redis != nil {
		maint = NewMaintenanceWatcher(redis, cfg.MaintenanceKey)
	} else {
		maint = NewMaintenanceWatcher(nil, cfg.MaintenanceKey)
	}
	gate := NewGate(cfg, logger, metrics, hib, tracker, cache, waker, maint)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go tracker.Run(ctx)
	go maint.Run(ctx)

	// Keep the cached status fresh while the proxy is awake.
	go func() {
		refresh := func() {
			if tracker.Asleep() {
				return
			}
			meta, ok := cache.Meta()
			if !ok {
				meta = StatusMeta{Host: cfg.StatusHost, Port: cfg.StatusPort, Protocol: cfg.StatusProtocol}
			}
			hs := Handshake{Protocol: meta.Protocol, Host: meta.Host, Port: meta.Port, NextState: 1}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			raw, err := fetchStatusRaw(ctx, cfg.UpstreamTCP, hs, 2*time.Second)
			if err != nil {
				return
			}
			_ = cache.Store(context.Background(), raw, meta)
			metrics.statusFetch.Add(1)
		}
		refresh()
		ticker := time.NewTicker(cfg.StatusRefresh)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				refresh()
			}
		}
	}()

	tcpLn, err := net.Listen("tcp", cfg.ListenTCP)
	if err != nil {
		logger.Fatalf("tcp listen %s: %v", cfg.ListenTCP, err)
	}
	logger.Printf("gate listening tcp=%s udp=%s upstream_tcp=%s upstream_udp=%s wake_timeout=%s",
		cfg.ListenTCP, cfg.ListenUDP, cfg.UpstreamTCP, cfg.UpstreamUDP, cfg.WakeTimeout)
	go gate.ServeTCP(ctx, tcpLn)

	if cfg.ListenBedrockTCP != "" {
		bedrockLn, err := net.Listen("tcp", cfg.ListenBedrockTCP)
		if err != nil {
			logger.Fatalf("bedrock tcp listen %s: %v", cfg.ListenBedrockTCP, err)
		}
		go gate.ServeRawTCP(ctx, bedrockLn, "bedrock-signaling")
	}

	if cfg.ListenUDP != "" {
		udp, err := newUDPServer(gate, pong)
		if err != nil {
			logger.Fatalf("udp listen %s: %v", cfg.ListenUDP, err)
		}
		go udp.Serve(ctx)
	}

	httpSrv := &http.Server{
		Addr:    cfg.MetricsAddr,
		Handler: metrics.handler(tracker.Asleep),
	}
	go func() {
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Printf("metrics server: %v", err)
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	_ = tcpLn.Close()
	logger.Printf("gate stopped")
}
