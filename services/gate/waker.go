package main

import (
	"context"
	"log"
	"sync"
	"time"
)

type wakeRun struct {
	done chan struct{}
	ok   bool
}

// Waker coalesces concurrent wakes: a login burst on TCP or RakNet asks once,
// waits for the same wake, and probes Velocity over a real status handshake
// (TCP connect succeeds even while the container is frozen).
type Waker struct {
	cfg     Config
	hib     HibernateAPI
	metrics *Metrics
	logger  *log.Logger

	mu      sync.Mutex
	running *wakeRun
}

func NewWaker(cfg Config, hib HibernateAPI, metrics *Metrics, logger *log.Logger) *Waker {
	return &Waker{cfg: cfg, hib: hib, metrics: metrics, logger: logger}
}

func (w *Waker) EnsureAwake(ctx context.Context, reason string) bool {
	w.mu.Lock()
	if w.running != nil {
		run := w.running
		w.mu.Unlock()
		select {
		case <-run.done:
			return run.ok
		case <-ctx.Done():
			return false
		}
	}
	run := &wakeRun{done: make(chan struct{})}
	w.running = run
	w.mu.Unlock()

	go func() {
		ok := w.doWake(reason)
		w.mu.Lock()
		run.ok = ok
		close(run.done)
		w.running = nil
		w.mu.Unlock()
	}()

	select {
	case <-run.done:
		return run.ok
	case <-ctx.Done():
		return false
	}
}

const probeTimeout = 500 * time.Millisecond

func (w *Waker) probe(ctx context.Context) bool {
	h := Handshake{
		Protocol:  w.cfg.StatusProtocol,
		Host:      w.cfg.StatusHost,
		Port:      w.cfg.StatusPort,
		NextState: 1,
	}
	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	_, err := fetchStatusRaw(probeCtx, w.cfg.UpstreamTCP, h, probeTimeout)
	return err == nil
}

func (w *Waker) doWake(reason string) bool {
	// Already awake (e.g. state lag): never touch Redis or add latency.
	if w.probe(context.Background()) {
		return true
	}
	w.metrics.wakeRequests.Add(1)
	w.logger.Printf("wake requested by %s", reason)

	wakeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	err := w.hib.RequestWake(wakeCtx)
	cancel()
	if err != nil {
		w.logger.Printf("wake request failed: %v", err)
	}

	deadline := time.Now().Add(w.cfg.WakeTimeout)
	for time.Now().Before(deadline) {
		if w.probe(context.Background()) {
			w.logger.Printf("proxy awake (requested by %s)", reason)
			return true
		}
		time.Sleep(w.cfg.ProbeInterval)
	}
	w.metrics.wakeFailures.Add(1)
	w.logger.Printf("wake timed out after %s (requested by %s)", w.cfg.WakeTimeout, reason)
	return false
}
