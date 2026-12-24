package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"sync"
	"time"
)

type Gate struct {
	cfg     Config
	logger  *log.Logger
	metrics *Metrics
	hib     HibernateAPI
	tracker *StateTracker
	cache   *StatusCache
	waker   *Waker
	motd    *MotdSource
	maint   *MaintenanceWatcher
}

func NewGate(cfg Config, logger *log.Logger, metrics *Metrics, hib HibernateAPI, tracker *StateTracker, cache *StatusCache, waker *Waker, maint *MaintenanceWatcher) *Gate {
	return &Gate{
		cfg: cfg, logger: logger, metrics: metrics, hib: hib, tracker: tracker,
		cache: cache, waker: waker,
		motd:  NewMotdSource(cfg.VelocityToml, cfg.FallbackMOTD, cfg.FallbackMax),
		maint: maint,
	}
}

func (g *Gate) asleepStatus(clientProtocol int32) []byte {
	base, ok := g.cache.Base()
	if ok {
		g.metrics.cacheHits.Add(1)
	} else {
		g.metrics.cacheMisses.Add(1)
	}
	return buildAsleepStatus(g.cfg, clientProtocol, base, g.motd.Current(), g.maint.State())
}

// fetchStatusRaw asks Velocity for its status with a normal status handshake.
// It is used both as the readiness probe and to refresh the cached blob.
func fetchStatusRaw(ctx context.Context, addr string, h Handshake, timeout time.Duration) ([]byte, error) {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	deadline := time.Now().Add(timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)
	h.NextState = 1
	if _, err := conn.Write(encodeHandshake(h)); err != nil {
		return nil, err
	}
	if _, err := conn.Write(statusRequestPacket()); err != nil {
		return nil, err
	}
	_, payload, err := readPacketRaw(conn, maxPacketSize)
	if err != nil {
		return nil, err
	}
	r := bytes.NewReader(payload)
	id, _, err := readVarInt(r)
	if err != nil {
		return nil, err
	}
	if id != 0x00 {
		return nil, fmt.Errorf("unexpected status packet id %#x", id)
	}
	raw, err := readString(r)
	if err != nil {
		return nil, err
	}
	if !json.Valid([]byte(raw)) {
		return nil, errors.New("status response is not valid JSON")
	}
	return []byte(raw), nil
}

func (g *Gate) ServeTCP(ctx context.Context, ln net.Listener) {
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				return
			default:
			}
			g.logger.Printf("tcp accept: %v", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		go g.handleTCP(conn)
	}
}

// ServeRawTCP fronts a non-Java TCP port (Geyser/NetherNet signaling on 19132).
// It waits for the first bytes so an idle port scan does not wake the proxy,
// then wakes if needed and splices transparently.
func (g *Gate) ServeRawTCP(ctx context.Context, ln net.Listener, reason string) {
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				return
			default:
			}
			g.logger.Printf("raw tcp accept: %v", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		go g.handleRawTCP(conn, reason)
	}
}

func (g *Gate) handleRawTCP(conn net.Conn, reason string) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	initial := make([]byte, 4096)
	n, _ := conn.Read(initial)
	if n == 0 {
		return
	}
	initial = initial[:n]
	refreshCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	asleep := g.tracker.Refresh(refreshCtx)
	cancel()
	if asleep {
		waitCtx, waitCancel := context.WithTimeout(context.Background(), g.cfg.WakeTimeout+time.Second)
		ok := g.waker.EnsureAwake(waitCtx, reason)
		waitCancel()
		if !ok {
			g.logger.Printf("%s wake failed", reason)
			return
		}
	}
	d := net.Dialer{Timeout: g.cfg.DialTimeout}
	upstream, err := d.Dial("tcp", g.cfg.UpstreamBedrockTCP)
	if err != nil {
		g.logger.Printf("%s upstream dial failed: %v", reason, err)
		return
	}
	defer upstream.Close()
	if _, err := upstream.Write(initial); err != nil {
		return
	}
	_ = conn.SetDeadline(time.Time{})
	g.splice(conn, upstream)
}

func (g *Gate) handleTCP(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	rawHandshake, payload, err := readPacketRaw(conn, maxPacketSize)
	if err != nil {
		g.metrics.tcpOther.Add(1)
		return
	}
	// Legacy 1.6 ping (0xFE) is forwarded verbatim when awake; no wake for a ping.
	if len(payload) > 0 && payload[0] == 0xfe {
		g.metrics.tcpStatus.Add(1)
		if !g.tracker.Asleep() {
			g.forwardRaw(conn, rawHandshake)
		}
		return
	}
	hs, err := parseHandshake(payload)
	if err != nil {
		g.metrics.tcpOther.Add(1)
		return
	}
	switch hs.NextState {
	case 1:
		g.metrics.tcpStatus.Add(1)
		g.handleStatus(conn, hs)
	case 2, 3:
		// 2 = login, 3 = transfer (1.20.5+): both need a live proxy.
		g.metrics.tcpLogin.Add(1)
		g.handleLogin(conn, rawHandshake, hs)
	default:
		g.metrics.tcpOther.Add(1)
		if !g.tracker.Asleep() {
			g.forwardRaw(conn, rawHandshake)
		}
	}
}

func (g *Gate) handleStatus(conn net.Conn, hs Handshake) {
	// Consume the Status Request packet so the exchange is a complete ping.
	_, payload, err := readPacketRaw(conn, maxPacketSize)
	if err != nil || len(payload) == 0 || payload[0] != 0x00 {
		return
	}

	var status []byte
	if g.tracker.Asleep() {
		status = g.asleepStatus(hs.Protocol)
	} else {
		// Awake: let Velocity answer the client's exact handshake (it echoes the
		// client's protocol, renders the MOTD and applies maintenance itself).
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		live, err := fetchStatusRaw(ctx, g.cfg.UpstreamTCP, hs, 2500*time.Millisecond)
		cancel()
		if err == nil {
			g.metrics.statusFetch.Add(1)
			meta := StatusMeta{Host: hs.Host, Port: hs.Port, Protocol: hs.Protocol}
			if err := g.cache.Store(context.Background(), live, meta); err != nil {
				g.logger.Printf("status cache store: %v", err)
			}
			status = live
		} else {
			status = g.asleepStatus(hs.Protocol)
		}
	}

	if _, err := conn.Write(statusResponsePacket(status)); err != nil {
		return
	}
	// Optional ping packet (0x01 + 8-byte nonce): echo it as pong.
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, pingPayload, err := readPacketRaw(conn, 16)
	if err != nil || len(pingPayload) != 9 || pingPayload[0] != 0x01 {
		return
	}
	pong := append([]byte{0x01}, pingPayload[1:]...)
	_, _ = conn.Write(packet(pong))
}

func (g *Gate) handleLogin(conn net.Conn, rawHandshake []byte, hs Handshake) {
	if g.maint != nil {
		maintCtx, maintCancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
		st := g.maint.Refresh(maintCtx)
		maintCancel()
		if st.Enabled {
			// Deny before waking anything: maintenance works even with Velocity
			// asleep, and a denied join never loads the proxy/backends.
			_, _ = conn.Write(loginDisconnectPacket(legacyAmpersandComponent(st.Message)))
			return
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	asleep := g.tracker.Refresh(ctx)
	cancel()

	if asleep {
		g.metrics.heldLogins.Add(1)
		defer g.metrics.heldLogins.Add(-1)
		waitCtx, waitCancel := context.WithTimeout(context.Background(), g.cfg.WakeTimeout+time.Second)
		ok := g.waker.EnsureAwake(waitCtx, "java-login")
		waitCancel()
		if !ok {
			g.logger.Printf("login wake failed; sending disconnect")
			msg := kickComponent("El servidor está iniciando. Probá de nuevo en unos segundos.")
			_, _ = conn.Write(loginDisconnectPacket(msg))
			return
		}
	}

	upstream, err := g.dialUpstream()
	if err != nil {
		g.logger.Printf("login upstream dial failed: %v", err)
		msg := kickComponent("El servidor no está disponible en este momento. Probá de nuevo en unos minutos.")
		_, _ = conn.Write(loginDisconnectPacket(msg))
		return
	}
	defer upstream.Close()
	if _, err := upstream.Write(rawHandshake); err != nil {
		return
	}
	_ = conn.SetDeadline(time.Time{})
	g.splice(conn, upstream)
}

func (g *Gate) dialUpstream() (net.Conn, error) {
	d := net.Dialer{Timeout: g.cfg.DialTimeout}
	return d.Dial("tcp", g.cfg.UpstreamTCP)
}

func (g *Gate) forwardRaw(conn net.Conn, initial []byte) {
	upstream, err := g.dialUpstream()
	if err != nil {
		return
	}
	defer upstream.Close()
	if _, err := upstream.Write(initial); err != nil {
		return
	}
	_ = conn.SetDeadline(time.Time{})
	g.splice(conn, upstream)
}

func (g *Gate) splice(client, upstream net.Conn) {
	done := make(chan struct{}, 2)
	copyDir := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		done <- struct{}{}
	}
	go copyDir(upstream, client)
	go copyDir(client, upstream)
	<-done
	_ = client.Close()
	_ = upstream.Close()
	<-done
}

// --- RakNet / Bedrock UDP ---

var raknetMagic = []byte{
	0x00, 0xff, 0xff, 0x00, 0xfe, 0xfe, 0xfe, 0xfe,
	0xfd, 0xfd, 0xfd, 0xfd, 0x12, 0x34, 0x56, 0x78,
}

func buildUnconnectedPong(pingTime, guid, server []byte) []byte {
	if len(pingTime) != 8 {
		pingTime = make([]byte, 8)
	}
	if len(guid) != 8 {
		guid = make([]byte, 8)
	}
	if len(server) > 0xffff {
		server = server[:0xffff]
	}
	out := make([]byte, 0, 1+8+8+16+2+len(server))
	out = append(out, 0x1c)
	out = append(out, pingTime...)
	out = append(out, guid...)
	out = append(out, raknetMagic...)
	var l [2]byte
	binary.BigEndian.PutUint16(l[:], uint16(len(server)))
	out = append(out, l[:]...)
	out = append(out, server...)
	return out
}

func parseUnconnectedPong(p []byte) (guid, server []byte, ok bool) {
	if len(p) < 1+8+8+16+2 || p[0] != 0x1c {
		return nil, nil, false
	}
	if !bytes.Equal(p[17:33], raknetMagic) {
		return nil, nil, false
	}
	l := int(binary.BigEndian.Uint16(p[33:35]))
	if len(p) < 35+l {
		return nil, nil, false
	}
	return append([]byte(nil), p[9:17]...), append([]byte(nil), p[35:35+l]...), true
}

func patchBedrockOnline(server []byte, online int) []byte {
	parts := bytes.Split(server, []byte(";"))
	if len(parts) > 5 {
		parts[4] = []byte(fmt.Sprintf("%d", online))
		return bytes.Join(parts, []byte(";"))
	}
	return server
}

type udpSession struct {
	conn     net.Conn
	lastSeen time.Time
}

type udpServer struct {
	gate     *Gate
	conn     *net.UDPConn
	upstream string
	pong     *PongCache

	mu           sync.Mutex
	sessions     map[string]*udpSession
	pending      map[string][][]byte
	wakeInFlight bool
}

func newUDPServer(g *Gate, pong *PongCache) (*udpServer, error) {
	addr, err := net.ResolveUDPAddr("udp", g.cfg.ListenUDP)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP("udp", addr)
	if err != nil {
		return nil, err
	}
	// Do not resolve the upstream here: on a compose recreate gate can start
	// before Velocity's DNS entry exists, and a fatal startup would crash-loop.
	// Per-session Dial resolves lazily and also follows a recreated proxy IP.
	return &udpServer{
		gate: g, conn: conn, upstream: g.cfg.UpstreamUDP, pong: pong,
		sessions: map[string]*udpSession{}, pending: map[string][][]byte{},
	}, nil
}

func (u *udpServer) Serve(ctx context.Context) {
	go func() {
		<-ctx.Done()
		_ = u.conn.Close()
	}()
	go u.cleanup(ctx)
	buf := make([]byte, 65535)
	for {
		n, client, err := u.conn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-ctx.Done():
				return
			default:
			}
			continue
		}
		if n == 0 {
			continue
		}
		pkt := append([]byte(nil), buf[:n]...)
		u.gate.metrics.udpPackets.Add(1)
		if u.gate.tracker.Asleep() {
			if isRakNetPing(pkt) {
				if pong := u.pong.Pong(pkt, true); pong != nil {
					_, _ = u.conn.WriteToUDP(pong, client)
					u.gate.metrics.udpPings.Add(1)
				}
				continue
			}
			u.holdForWake(client, pkt)
			continue
		}
		u.forward(pkt, client)
	}
}

func (u *udpServer) holdForWake(client *net.UDPAddr, pkt []byte) {
	key := client.String()
	u.mu.Lock()
	list := append(u.pending[key], pkt)
	if len(list) > 8 {
		list = list[len(list)-8:]
	}
	u.pending[key] = list
	start := !u.wakeInFlight
	if start {
		u.wakeInFlight = true
	}
	u.mu.Unlock()
	if start {
		go u.wakeAndFlush()
	}
}

func (u *udpServer) wakeAndFlush() {
	for {
		ctx, cancel := context.WithTimeout(context.Background(), u.gate.cfg.WakeTimeout+time.Second)
		ok := u.gate.waker.EnsureAwake(ctx, "bedrock-connect")
		cancel()
		u.mu.Lock()
		if !ok {
			u.pending = map[string][][]byte{}
			u.wakeInFlight = false
			u.mu.Unlock()
			return
		}
		snapshot := u.pending
		u.pending = map[string][][]byte{}
		if len(snapshot) == 0 {
			// Clearing the flag under the same lock closes the race where a
			// packet arrives between the snapshot and this goroutine exiting.
			u.wakeInFlight = false
			u.mu.Unlock()
			return
		}
		u.mu.Unlock()
		for key, packets := range snapshot {
			addr, err := net.ResolveUDPAddr("udp", key)
			if err != nil {
				continue
			}
			for _, pkt := range packets {
				u.forward(pkt, addr)
			}
		}
	}
}

func (u *udpServer) forward(pkt []byte, client *net.UDPAddr) {
	key := client.String()
	u.mu.Lock()
	sess := u.sessions[key]
	if sess == nil {
		conn, err := net.Dial("udp", u.upstream)
		if err != nil {
			u.mu.Unlock()
			return
		}
		sess = &udpSession{conn: conn, lastSeen: time.Now()}
		u.sessions[key] = sess
		clientCopy := *client
		go u.readUpstream(sess, &clientCopy)
	}
	sess.lastSeen = time.Now()
	u.mu.Unlock()
	_, _ = sess.conn.Write(pkt)
}

func (u *udpServer) readUpstream(sess *udpSession, client *net.UDPAddr) {
	buf := make([]byte, 65535)
	for {
		n, err := sess.conn.Read(buf)
		if err != nil {
			return
		}
		pkt := append([]byte(nil), buf[:n]...)
		if guid, server, ok := parseUnconnectedPong(pkt); ok {
			u.pong.Update(guid, server)
		}
		if _, err := u.conn.WriteToUDP(pkt, client); err != nil {
			return
		}
	}
}

func (u *udpServer) cleanup(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			u.mu.Lock()
			for key, sess := range u.sessions {
				if time.Since(sess.lastSeen) > 90*time.Second {
					_ = sess.conn.Close()
					delete(u.sessions, key)
				}
			}
			u.mu.Unlock()
		}
	}
}
