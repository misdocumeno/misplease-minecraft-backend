package main

import (
	"fmt"
	"net/http"
	"sync/atomic"
)

type Metrics struct {
	tcpStatus    atomic.Uint64
	tcpLogin     atomic.Uint64
	tcpOther     atomic.Uint64
	wakeRequests atomic.Uint64
	wakeFailures atomic.Uint64
	cacheHits    atomic.Uint64
	cacheMisses  atomic.Uint64
	statusFetch  atomic.Uint64
	heldLogins   atomic.Int64
	udpPackets   atomic.Uint64
	udpPings     atomic.Uint64
	udpWakes     atomic.Uint64
}

func (m *Metrics) handler(asleep func() bool) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		sleep := 0
		if asleep != nil && asleep() {
			sleep = 1
		}
		fmt.Fprintf(w, "# HELP gate_asleep Whether the proxy is currently published as asleep.\n")
		fmt.Fprintf(w, "# TYPE gate_asleep gauge\ngate_asleep %d\n", sleep)
		counter := func(name, help string, v uint64) {
			fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s counter\n%s %d\n", name, help, name, name, v)
		}
		gauge := func(name, help string, v int64) {
			fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s gauge\n%s %d\n", name, help, name, name, v)
		}
		counter("gate_tcp_connections_total", "Accepted TCP connections by handshake next-state.", m.tcpStatus.Load()+m.tcpLogin.Load()+m.tcpOther.Load())
		fmt.Fprintf(w, "gate_tcp_by_kind_total{kind=\"status\"} %d\n", m.tcpStatus.Load())
		fmt.Fprintf(w, "gate_tcp_by_kind_total{kind=\"login\"} %d\n", m.tcpLogin.Load())
		fmt.Fprintf(w, "gate_tcp_by_kind_total{kind=\"other\"} %d\n", m.tcpOther.Load())
		counter("gate_wake_requests_total", "Wake attempts made by the gate.", m.wakeRequests.Load())
		counter("gate_wake_failures_total", "Wake attempts that timed out or failed.", m.wakeFailures.Load())
		counter("gate_status_cache_hits_total", "Server-list requests answered from cache while asleep.", m.cacheHits.Load())
		counter("gate_status_cache_misses_total", "Server-list requests that could not use a cached response.", m.cacheMisses.Load())
		counter("gate_status_upstream_fetches_total", "Live server-list status fetches from Velocity.", m.statusFetch.Load())
		gauge("gate_held_logins", "Login connections currently waiting for the proxy to wake.", m.heldLogins.Load())
		counter("gate_udp_packets_total", "UDP packets received from clients.", m.udpPackets.Load())
		counter("gate_udp_pings_answered_total", "Bedrock unconnected pings answered by the gate while asleep.", m.udpPings.Load())
		counter("gate_udp_wakes_total", "Bedrock connection attempts that requested a wake.", m.udpWakes.Load())
	})
	return mux
}
