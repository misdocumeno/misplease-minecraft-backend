package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"log"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestHandshakeRoundTrip(t *testing.T) {
	h := Handshake{Protocol: 767, Host: "misplease.com", Port: 25565, NextState: 2}
	wire := encodeHandshake(h)
	raw, payload, err := readPacketRaw(bytes.NewReader(wire), maxPacketSize)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, wire) {
		t.Fatal("raw packet bytes changed")
	}
	got, err := parseHandshake(payload)
	if err != nil {
		t.Fatal(err)
	}
	if got != h {
		t.Fatalf("got %+v want %+v", got, h)
	}
}

func TestPatchStatusKeepsBranding(t *testing.T) {
	raw := []byte(`{"version":{"name":"1.21+","protocol":767},"players":{"max":20,"online":3,"sample":[{"name":"A","id":"1"}]},"description":{"text":"MisPlease"},"favicon":"data:image/png;base64,AA"}`)
	out, err := patchStatus(raw, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Players struct {
			Online int               `json:"online"`
			Max    int               `json:"max"`
			Sample []json.RawMessage `json:"sample"`
		} `json:"players"`
		Description map[string]any `json:"description"`
		Favicon     string         `json:"favicon"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Players.Online != 0 || doc.Players.Max != 20 || len(doc.Players.Sample) != 0 {
		t.Fatalf("players not patched: %+v", doc.Players)
	}
	if doc.Description["text"] != "MisPlease" || doc.Favicon == "" {
		t.Fatalf("branding lost: %+v", doc)
	}
}

func TestRakNetPong(t *testing.T) {
	server := []byte("MCPE;MisPlease;800;1.21.90;3;20;12345;sub;")
	guid := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	cache := NewPongCache(nil, "")
	cache.Update(guid, server)

	ping := make([]byte, 33)
	ping[0] = 0x01
	copy(ping[1:9], []byte{0, 0, 0, 0, 0, 0, 0, 42})
	copy(ping[9:25], raknetMagic)
	copy(ping[25:33], []byte{9, 8, 7, 6, 5, 4, 3, 2})

	pong := cache.Pong(ping, true)
	if pong == nil {
		t.Fatal("nil pong")
	}
	if !bytes.Equal(pong[1:9], ping[1:9]) {
		t.Fatal("ping time not echoed")
	}
	gotGUID, gotServer, ok := parseUnconnectedPong(pong)
	if !ok {
		t.Fatal("pong did not parse")
	}
	if !bytes.Equal(gotGUID, guid) {
		t.Fatal("server guid mismatch")
	}
	if string(gotServer) != "MCPE;MisPlease;800;1.21.90;0;20;12345;sub;" {
		t.Fatalf("unexpected patched server string %q", gotServer)
	}
}

type fakeHibernate struct {
	mu       sync.Mutex
	asleep   bool
	wakeFunc func()
	wakes    int
}

func (f *fakeHibernate) IsAsleep(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.asleep, nil
}

func (f *fakeHibernate) RequestWake(context.Context) error {
	f.mu.Lock()
	f.wakes++
	fn := f.wakeFunc
	f.mu.Unlock()
	if fn != nil {
		go fn()
	}
	return nil
}

func (f *fakeHibernate) wakeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.wakes
}

func (f *fakeHibernate) setAsleep(v bool) {
	f.mu.Lock()
	f.asleep = v
	f.mu.Unlock()
}

func testConfig(tcpUpstream string) Config {
	return Config{
		UpstreamTCP:     tcpUpstream,
		UpstreamUDP:     "127.0.0.1:9",
		WakeTimeout:     300 * time.Millisecond,
		DialTimeout:     500 * time.Millisecond,
		ProbeInterval:   20 * time.Millisecond,
		StatusMaxAge:    time.Hour,
		StatusHost:      "localhost",
		StatusPort:      25565,
		StatusProtocol:  0,
		FallbackMOTD:    "MisPlease",
		FallbackVersion: "1.21+",
		FallbackMax:     20,
	}
}

func newTestGate(t *testing.T, cfg Config, hib HibernateAPI, cache *StatusCache) (*Gate, *StateTracker) {
	t.Helper()
	metrics := &Metrics{}
	tracker := NewStateTracker(hib)
	tracker.Refresh(context.Background())
	logger := log.New(io.Discard, "", 0)
	waker := NewWaker(cfg, hib, metrics, logger)
	gate := NewGate(cfg, logger, metrics, hib, tracker, cache, waker, nil)
	return gate, tracker
}

func TestStatusAsleepDoesNotWake(t *testing.T) {
	hib := &fakeHibernate{asleep: true}
	cfg := testConfig("127.0.0.1:1")
	tomlPath := writeTempToml(t, `motd = "Real MOTD"`+"\n"+`show-max-players = 20`+"\n")
	cfg.VelocityToml = tomlPath
	fallback := fallbackStatus("MisPlease", "1.21+", 20)
	cache := NewStatusCache(nil, "", time.Hour, fallback)
	// The cached blob is stale for protocol/MOTD (from another client): only its
	// stable extras (version name) may leak into the response.
	_ = cache.Store(context.Background(), []byte(`{"version":{"name":"Velocity 1.7.2-26.3","protocol":777},"players":{"max":20,"online":5,"sample":[{"name":"X"}]},"description":{"text":"Old cached"}}`), StatusMeta{Host: "localhost", Port: 25565, Protocol: 777})
	gate, tracker := newTestGate(t, cfg, hib, cache)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go gate.ServeTCP(ctx, ln)

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	hs := Handshake{Protocol: 767, Host: "localhost", Port: 25565, NextState: 1}
	if _, err := conn.Write(append(encodeHandshake(hs), statusRequestPacket()...)); err != nil {
		t.Fatal(err)
	}
	_, payload, err := readPacketRaw(conn, maxPacketSize)
	if err != nil {
		t.Fatal(err)
	}
	r := bytes.NewReader(payload)
	id, _, _ := readVarInt(r)
	if id != 0 {
		t.Fatalf("unexpected status id %#x", id)
	}
	text, err := readString(r)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "Real MOTD") || !strings.Contains(text, `"online":0`) || !strings.Contains(text, `"sample":[]`) {
		t.Fatalf("unexpected status %s", text)
	}
	if !strings.Contains(text, `"protocol":767`) || !strings.Contains(text, "Velocity 1.7.2-26.3") {
		t.Fatalf("status did not echo client protocol / keep version name: %s", text)
	}
	if strings.Contains(text, "Old cached") {
		t.Fatalf("stale cached MOTD was served: %s", text)
	}
	// The ping nonce is echoed as pong.
	var nonce [8]byte
	binary.BigEndian.PutUint64(nonce[:], 123456789)
	if _, err := conn.Write(packet(append([]byte{0x01}, nonce[:]...))); err != nil {
		t.Fatal(err)
	}
	_, pong, err := readPacketRaw(conn, maxPacketSize)
	if err != nil {
		t.Fatal(err)
	}
	if len(pong) != 9 || pong[0] != 0x01 || !bytes.Equal(pong[1:], nonce[:]) {
		t.Fatalf("unexpected pong %v", pong)
	}
	if hib.wakeCount() != 0 {
		t.Fatalf("status ping requested %d wakes", hib.wakeCount())
	}
	if !tracker.Asleep() {
		t.Fatal("tracker should still report asleep")
	}
}

func TestLoginWakeHoldsAndForwards(t *testing.T) {
	var awake atomic.Bool
	upstreamLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstreamLn.Close()
	received := make(chan []byte, 1)
	go func() {
		for {
			conn, err := upstreamLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				raw1, p1, err := readPacketRaw(c, maxPacketSize)
				if err != nil {
					return
				}
				hs, err := parseHandshake(p1)
				if err != nil {
					return
				}
				if hs.NextState == 1 {
					if !awake.Load() {
						return
					}
					status := []byte(`{"version":{"name":"1.21+"},"players":{"max":20,"online":0},"description":{"text":"Live"}}`)
					_, _ = c.Write(statusResponsePacket(status))
					return
				}
				raw2, _, err := readPacketRaw(c, maxPacketSize)
				if err != nil {
					return
				}
				received <- append(raw1, raw2...)
				_, _ = c.Write([]byte("AUTH-OK"))
			}(conn)
		}
	}()

	hib := &fakeHibernate{asleep: true}
	hib.wakeFunc = func() {
		time.Sleep(60 * time.Millisecond)
		awake.Store(true)
		hib.setAsleep(false)
	}
	cfg := testConfig(upstreamLn.Addr().String())
	fallback := fallbackStatus("MisPlease", "1.21+", 20)
	cache := NewStatusCache(nil, "", time.Hour, fallback)
	gate, _ := newTestGate(t, cfg, hib, cache)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go gate.ServeTCP(ctx, ln)

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	hs := Handshake{Protocol: 767, Host: "localhost", Port: 25565, NextState: 2}
	loginStart := packet([]byte{0x00, 0x03, 'A', 'B', 'C'})
	wire := append(encodeHandshake(hs), loginStart...)
	if _, err := conn.Write(wire); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	got := make([]byte, len("AUTH-OK"))
	if _, err := ioReadFull(conn, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != "AUTH-OK" {
		t.Fatalf("got %q", got)
	}
	select {
	case upstreamGot := <-received:
		if !bytes.Equal(upstreamGot, wire) {
			t.Fatalf("upstream got %v want %v", upstreamGot, wire)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("upstream did not receive login packets")
	}
	if hib.wakeCount() != 1 {
		t.Fatalf("wake count %d", hib.wakeCount())
	}
}

func TestLoginWakeTimeoutSendsDisconnect(t *testing.T) {
	upstreamLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstreamLn.Close()
	go func() {
		for {
			conn, err := upstreamLn.Accept()
			if err != nil {
				return
			}
			// Pretend to be frozen: accept, never answer.
			go func(c net.Conn) { time.Sleep(2 * time.Second); c.Close() }(conn)
		}
	}()
	hib := &fakeHibernate{asleep: true}
	cfg := testConfig(upstreamLn.Addr().String())
	cfg.WakeTimeout = 120 * time.Millisecond
	cache := NewStatusCache(nil, "", time.Hour, fallbackStatus("MisPlease", "1.21+", 20))
	gate, _ := newTestGate(t, cfg, hib, cache)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go gate.ServeTCP(ctx, ln)
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	hs := Handshake{Protocol: 767, Host: "localhost", Port: 25565, NextState: 2}
	if _, err := conn.Write(append(encodeHandshake(hs), packet([]byte{0x00, 0x01, 'A'})...)); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, payload, err := readPacketRaw(conn, maxPacketSize)
	if err != nil {
		t.Fatal(err)
	}
	r := bytes.NewReader(payload)
	id, _, _ := readVarInt(r)
	if id != 0 {
		t.Fatalf("expected login disconnect, id=%#x", id)
	}
	msg, err := readString(r)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "iniciando") {
		t.Fatalf("unexpected kick: %s", msg)
	}
	if hib.wakeCount() != 1 {
		t.Fatalf("wake count %d", hib.wakeCount())
	}
}

func ioReadFull(c net.Conn, buf []byte) (int, error) {
	read := 0
	for read < len(buf) {
		n, err := c.Read(buf[read:])
		read += n
		if err != nil {
			return read, err
		}
	}
	return read, nil
}

func TestConcurrentLoginsCoalesceWake(t *testing.T) {
	var awake atomic.Bool
	upstreamLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstreamLn.Close()
	go func() {
		for {
			conn, err := upstreamLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, p, err := readPacketRaw(c, maxPacketSize)
				if err != nil {
					return
				}
				hs, err := parseHandshake(p)
				if err != nil {
					return
				}
				if hs.NextState == 1 {
					if !awake.Load() {
						return
					}
					status := []byte(`{"version":{"name":"1.21+"},"players":{"max":20,"online":0},"description":{"text":"Live"}}`)
					_, _ = c.Write(statusResponsePacket(status))
					return
				}
				if _, _, err := readPacketRaw(c, maxPacketSize); err != nil {
					return
				}
				_, _ = c.Write([]byte("OK"))
			}(conn)
		}
	}()

	hib := &fakeHibernate{asleep: true}
	cfg := testConfig(upstreamLn.Addr().String())
	cfg.WakeTimeout = time.Second
	cache := NewStatusCache(nil, "", time.Hour, fallbackStatus("MisPlease", "1.21+", 20))
	gate, tracker := newTestGate(t, cfg, hib, cache)
	hib.wakeFunc = func() {
		time.Sleep(60 * time.Millisecond)
		awake.Store(true)
		hib.setAsleep(false)
		tracker.Refresh(context.Background())
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go gate.ServeTCP(ctx, ln)

	dialLogin := func(conn net.Conn) {
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		hs := Handshake{Protocol: 767, Host: "localhost", Port: 25565, NextState: 2}
		if _, err := conn.Write(append(encodeHandshake(hs), packet([]byte{0x00, 0x01, 'A'})...)); err != nil {
			t.Errorf("write: %v", err)
			return
		}
		buf := make([]byte, 2)
		if _, err := ioReadFull(conn, buf); err != nil {
			t.Errorf("read: %v", err)
			return
		}
		if string(buf) != "OK" {
			t.Errorf("got %q", buf)
		}
	}

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		conn, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			dialLogin(conn)
		}()
	}
	wg.Wait()
	if got := hib.wakeCount(); got != 1 {
		t.Fatalf("two concurrent logins requested %d wakes, want 1", got)
	}
}

func TestUDPConnectWakesHoldsAndForwards(t *testing.T) {
	// TCP upstream answers status only once the fake wake completed.
	var awake atomic.Bool
	statusLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer statusLn.Close()
	go func() {
		for {
			conn, err := statusLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, p, err := readPacketRaw(c, maxPacketSize)
				if err != nil {
					return
				}
				if hs, err := parseHandshake(p); err != nil || hs.NextState != 1 || !awake.Load() {
					return
				}
				status := []byte(`{"version":{"name":"1.21+"},"players":{"max":20,"online":0},"description":{"text":"Live"}}`)
				_, _ = c.Write(statusResponsePacket(status))
			}(conn)
		}
	}()

	// UDP upstream echoes every packet, so the test can tell when it was flushed.
	echo, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		buf := make([]byte, 2048)
		for {
			n, addr, err := echo.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = echo.WriteToUDP(buf[:n], addr)
		}
	}()

	hib := &fakeHibernate{asleep: true}
	cfg := testConfig(statusLn.Addr().String())
	cfg.WakeTimeout = time.Second
	cfg.ListenUDP = "127.0.0.1:0"
	cfg.UpstreamUDP = echo.LocalAddr().String()
	cache := NewStatusCache(nil, "", time.Hour, fallbackStatus("MisPlease", "1.21+", 20))
	gate, tracker := newTestGate(t, cfg, hib, cache)
	hib.wakeFunc = func() {
		time.Sleep(60 * time.Millisecond)
		awake.Store(true)
		hib.setAsleep(false)
		tracker.Refresh(context.Background())
	}

	udp, err := newUDPServer(gate, NewPongCache(nil, ""))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go udp.Serve(ctx)

	client, err := net.DialUDP("udp", nil, udp.conn.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	connect := []byte{0x05, 0x01, 0x02, 0x03, 0x04}
	if _, err := client.Write(connect); err != nil {
		t.Fatal(err)
	}
	_ = client.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 2048)
	n, err := client.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buf[:n], connect) {
		t.Fatalf("echoed %v want %v", buf[:n], connect)
	}
	if got := hib.wakeCount(); got != 1 {
		t.Fatalf("wake count %d, want 1", got)
	}
}

func TestRawTCPWakesAndForwards(t *testing.T) {
	var awake atomic.Bool
	statusLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer statusLn.Close()
	go func() {
		for {
			conn, err := statusLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, p, err := readPacketRaw(c, maxPacketSize)
				if err != nil {
					return
				}
				if hs, err := parseHandshake(p); err != nil || hs.NextState != 1 || !awake.Load() {
					return
				}
				status := []byte(`{"version":{"name":"1.21+"},"players":{"max":20,"online":0},"description":{"text":"Live"}}`)
				_, _ = c.Write(statusResponsePacket(status))
			}(conn)
		}
	}()

	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		for {
			conn, err := echo.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}(conn)
		}
	}()

	hib := &fakeHibernate{asleep: true}
	cfg := testConfig(statusLn.Addr().String())
	cfg.WakeTimeout = time.Second
	cfg.UpstreamBedrockTCP = echo.Addr().String()
	cache := NewStatusCache(nil, "", time.Hour, fallbackStatus("MisPlease", "1.21+", 20))
	gate, tracker := newTestGate(t, cfg, hib, cache)
	hib.wakeFunc = func() {
		time.Sleep(60 * time.Millisecond)
		awake.Store(true)
		hib.setAsleep(false)
		tracker.Refresh(context.Background())
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go gate.ServeRawTCP(ctx, ln, "bedrock-signaling")

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write([]byte("GET /signal HTTP/1.1\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 24)
	if _, err := ioReadFull(conn, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "GET /signal HTTP/1.1\r\n\r\n" {
		t.Fatalf("got %q", buf)
	}
	if got := hib.wakeCount(); got != 1 {
		t.Fatalf("wake count %d, want 1", got)
	}
}

func TestRakNetPingValidation(t *testing.T) {
	p := make([]byte, 33)
	p[0] = 0x01
	copy(p[9:25], raknetMagic)
	if !isRakNetPing(p) {
		t.Fatal("valid ping rejected")
	}
	p[20] ^= 0xff
	if isRakNetPing(p) {
		t.Fatal("corrupt magic accepted")
	}
	if isRakNetPing([]byte{0x01, 0x00, 0x00}) {
		t.Fatal("short packet accepted")
	}
}

func TestUDPServerStartsWithoutUpstreamDNS(t *testing.T) {
	hib := &fakeHibernate{asleep: true}
	cfg := testConfig("127.0.0.1:1")
	cfg.ListenUDP = "127.0.0.1:0"
	cfg.UpstreamUDP = "velocity.invalid:19132"
	cache := NewStatusCache(nil, "", time.Hour, fallbackStatus("MisPlease", "1.21+", 20))
	gate, _ := newTestGate(t, cfg, hib, cache)
	udp, err := newUDPServer(gate, NewPongCache(nil, ""))
	if err != nil {
		t.Fatalf("newUDPServer should not resolve upstream at start: %v", err)
	}
	defer udp.conn.Close()
}

func TestUDPPingWhileAsleepDoesNotWake(t *testing.T) {
	hib := &fakeHibernate{asleep: true}
	cfg := testConfig("127.0.0.1:1")
	cfg.ListenUDP = "127.0.0.1:0"
	cache := NewStatusCache(nil, "", time.Hour, fallbackStatus("MisPlease", "1.21+", 20))
	gate, _ := newTestGate(t, cfg, hib, cache)
	pongCache := NewPongCache(nil, "")
	pongCache.Update([]byte{1, 1, 1, 1, 1, 1, 1, 1}, []byte("MCPE;MisPlease;800;1.21.90;4;20;1;"))
	udp, err := newUDPServer(gate, pongCache)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go udp.Serve(ctx)

	client, err := net.DialUDP("udp", nil, udp.conn.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ping := make([]byte, 33)
	ping[0] = 0x01
	copy(ping[9:25], raknetMagic)
	if _, err := client.Write(ping); err != nil {
		t.Fatal(err)
	}
	_ = client.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 2048)
	n, err := client.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	_, server, ok := parseUnconnectedPong(buf[:n])
	if !ok || string(server) != "MCPE;MisPlease;800;1.21.90;0;20;1;" {
		t.Fatalf("unexpected pong server %q ok=%v", server, ok)
	}
	if hib.wakeCount() != 0 {
		t.Fatalf("ping woke the proxy: %d", hib.wakeCount())
	}
}
