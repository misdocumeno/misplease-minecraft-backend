package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeTempToml(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "velocity.toml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestParseVelocityToml(t *testing.T) {
	toml := `config-version = "4.0"
motd = "<blue>Hi</blue><newline><dark_purple><bold>MisPlease</bold></dark_purple>"
show-max-players = 42
[servers]
main = "main:25565"
`
	cfg, hasMotd, hasMax := parseVelocityToml([]byte(toml))
	if !hasMotd || !hasMax {
		t.Fatalf("missing fields: %+v %v %v", cfg, hasMotd, hasMax)
	}
	if cfg.Motd != `<blue>Hi</blue><newline><dark_purple><bold>MisPlease</bold></dark_purple>` {
		t.Fatalf("unexpected motd %q", cfg.Motd)
	}
	if cfg.ShowMaxPlayers != 42 {
		t.Fatalf("unexpected max %d", cfg.ShowMaxPlayers)
	}
}

func TestRenderMiniMessageSubset(t *testing.T) {
	comp := renderMiniMessage(`<blue>-</blue><dark_purple><bold>MisPlease</bold></dark_purple><newline><blue>1.21+</blue>`)
	var doc struct {
		Extra []map[string]any `json:"extra"`
	}
	if err := json.Unmarshal(comp, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Extra) != 4 {
		t.Fatalf("expected 4 segments, got %d: %s", len(doc.Extra), comp)
	}
	if doc.Extra[0]["text"] != "-" || doc.Extra[0]["color"] != "blue" {
		t.Fatalf("first segment %+v", doc.Extra[0])
	}
	if doc.Extra[1]["text"] != "MisPlease" || doc.Extra[1]["color"] != "dark_purple" || doc.Extra[1]["bold"] != true {
		t.Fatalf("brand segment %+v", doc.Extra[1])
	}
	if doc.Extra[2]["text"] != "\n" {
		t.Fatalf("newline segment %+v", doc.Extra[2])
	}
	if doc.Extra[3]["text"] != "1.21+" || doc.Extra[3]["color"] != "blue" {
		t.Fatalf("last segment %+v", doc.Extra[3])
	}
}

func TestMaintenanceMotdPreservesCentering(t *testing.T) {
	normal := `<blue>-</blue>          <dark_purple><bold>MisPlease</bold></dark_purple>          <blue>-</blue><newline><blue>line two</blue>`
	got := maintenanceMotd(normal)
	if !strings.Contains(got, `<dark_purple><bold>(en mantenimiento)</bold></dark_purple>`) {
		t.Fatalf("maintenance label missing: %q", got)
	}
	// Visible width of line one stays the same (spaces rebalanced around the longer label).
	line1, _, _ := strings.Cut(got, "<newline>")
	if len(stripMiniTags(line1)) != len(stripMiniTags(strings.Split(normal, "<newline>")[0])) {
		t.Fatalf("visible line width changed: %q", got)
	}
	if !strings.HasSuffix(got, "<blue>line two</blue>") {
		t.Fatalf("second line changed: %q", got)
	}
}

func stripMiniTags(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '<' {
			if end := strings.IndexByte(s[i:], '>'); end > 0 {
				i += end
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func TestParseMaintenance(t *testing.T) {
	cases := []struct {
		raw     string
		present bool
		enabled bool
		msg     string
	}{
		{"", false, false, defaultMaintenanceMessage},
		{"1", true, true, defaultMaintenanceMessage},
		{"false", true, false, defaultMaintenanceMessage},
		{`{"enabled":true,"message":"&cMantenimiento!"}`, true, true, "&cMantenimiento!"},
		{`{"enabled":false}`, true, false, defaultMaintenanceMessage},
		{`{"enabled":true,"message":"linea\nsiguiente"}`, true, true, "linea\nsiguiente"},
		{`garbage`, true, false, defaultMaintenanceMessage},
	}
	for _, tc := range cases {
		st := parseMaintenance(tc.raw, tc.present)
		if st.Enabled != tc.enabled || st.Message != tc.msg {
			t.Fatalf("parseMaintenance(%q,%v) = %+v", tc.raw, tc.present, st)
		}
	}
}

func TestAsleepStatusProtocolAndMaintenance(t *testing.T) {
	cfg := testConfig("127.0.0.1:1")
	cfg.VelocityToml = writeTempToml(t, `motd = "          <dark_purple><bold>MisPlease</bold></dark_purple>          "`+"\n"+`show-max-players = 30`)
	motd := MotdConfig{Motd: `<blue>Hi</blue>`, ShowMaxPlayers: 25}
	status := buildAsleepStatus(cfg, 767, []byte(`{"version":{"name":"Velocity 1.7.2-26.3"},"favicon":"data:image/png;base64,AA"}`), motd, MaintenanceState{})
	var doc struct {
		Version struct {
			Name     string `json:"name"`
			Protocol int32  `json:"protocol"`
		} `json:"version"`
		Players struct {
			Max    int `json:"max"`
			Online int `json:"online"`
		} `json:"players"`
		Description map[string]json.RawMessage `json:"description"`
		Favicon     string                     `json:"favicon"`
	}
	if err := json.Unmarshal(status, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Version.Protocol != 767 || doc.Version.Name != "Velocity 1.7.2-26.3" {
		t.Fatalf("version %+v", doc.Version)
	}
	if doc.Players.Max != 25 || doc.Players.Online != 0 {
		t.Fatalf("players %+v", doc.Players)
	}
	if doc.Favicon == "" || !strings.Contains(string(doc.Description["extra"]), "Hi") {
		t.Fatalf("extras/motd lost: %s", status)
	}

	// Unknown/newer client protocols fall back to the max like Velocity does.
	unknown := buildAsleepStatus(cfg, 9999, nil, motd, MaintenanceState{})
	if !strings.Contains(string(unknown), `"protocol":777`) {
		t.Fatalf("unknown protocol not capped: %s", unknown)
	}

	// Maintenance swaps the MOTD while asleep.
	withMaint := buildAsleepStatus(cfg, 767, nil, MotdConfig{Motd: `<dark_purple><bold>MisPlease</bold></dark_purple>`}, MaintenanceState{Enabled: true})
	if !strings.Contains(string(withMaint), "(en mantenimiento)") {
		t.Fatalf("maintenance MOTD missing: %s", withMaint)
	}
}

type fakeRedisGetter struct {
	values map[string]string
}

func (f *fakeRedisGetter) GetString(_ context.Context, key string) (string, bool, error) {
	v, ok := f.values[key]
	return v, ok, nil
}

func TestLoginDeniedDuringMaintenanceWithoutWaking(t *testing.T) {
	hib := &fakeHibernate{asleep: true}
	cfg := testConfig("127.0.0.1:1")
	cache := NewStatusCache(nil, "", time.Hour, fallbackStatus("MisPlease", "1.21+", 20))
	metrics := &Metrics{}
	tracker := NewStateTracker(hib)
	tracker.Refresh(context.Background())
	logger := log.New(io.Discard, "", 0)
	waker := NewWaker(cfg, hib, metrics, logger)
	getter := &fakeRedisGetter{values: map[string]string{
		"misplease:maintenance": `{"enabled":true,"message":"&cEn mantenimiento!"}`,
	}}
	maint := NewMaintenanceWatcher(getter, "misplease:maintenance")
	gate := NewGate(cfg, logger, metrics, hib, tracker, cache, waker, maint)
	// Warm the watcher like the Run loop does; handleLogin also refreshes sync.
	maint.Refresh(context.Background())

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
	if !strings.Contains(msg, "mantenimiento") {
		t.Fatalf("unexpected kick: %s", msg)
	}
	if hib.wakeCount() != 0 {
		t.Fatalf("maintenance login woke the proxy %d times", hib.wakeCount())
	}
}
