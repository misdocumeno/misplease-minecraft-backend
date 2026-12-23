package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
)

const maxPacketSize = 2 << 20

type Handshake struct {
	Protocol  int32
	Host      string
	Port      uint16
	NextState int32
}

func readVarInt(r io.Reader) (int32, []byte, error) {
	var value uint32
	var raw []byte
	for i := 0; i < 5; i++ {
		var b [1]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return 0, raw, err
		}
		raw = append(raw, b[0])
		value |= uint32(b[0]&0x7f) << (7 * i)
		if b[0]&0x80 == 0 {
			return int32(value), raw, nil
		}
	}
	return 0, raw, errors.New("varint too long")
}

func encodeVarInt(v int32) []byte {
	n := uint32(v)
	var out []byte
	for {
		b := byte(n & 0x7f)
		n >>= 7
		if n != 0 {
			b |= 0x80
		}
		out = append(out, b)
		if n == 0 {
			return out
		}
	}
}

func readString(r *bytes.Reader) (string, error) {
	length, _, err := readVarInt(r)
	if err != nil {
		return "", err
	}
	if length < 0 || int(length) > maxPacketSize || int(length) > r.Len() {
		return "", errors.New("invalid string length")
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", err
	}
	return string(buf), nil
}

func encodeString(s string) []byte {
	return append(encodeVarInt(int32(len(s))), []byte(s)...)
}

func packet(payload []byte) []byte {
	return append(encodeVarInt(int32(len(payload))), payload...)
}

// readPacketRaw reads one length-prefixed packet and returns both the exact
// wire bytes (so a login handshake can be replayed untouched) and its payload.
func readPacketRaw(r io.Reader, max int) (raw, payload []byte, err error) {
	length, prefix, err := readVarInt(r)
	if err != nil {
		return nil, nil, err
	}
	if length <= 0 || int(length) > max {
		return nil, nil, fmt.Errorf("invalid packet length %d", length)
	}
	payload = make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, nil, err
	}
	raw = make([]byte, 0, len(prefix)+len(payload))
	raw = append(raw, prefix...)
	raw = append(raw, payload...)
	return raw, payload, nil
}

func parseHandshake(payload []byte) (Handshake, error) {
	r := bytes.NewReader(payload)
	id, _, err := readVarInt(r)
	if err != nil {
		return Handshake{}, err
	}
	if id != 0x00 {
		return Handshake{}, fmt.Errorf("unexpected handshake packet id %#x", id)
	}
	protocol, _, err := readVarInt(r)
	if err != nil {
		return Handshake{}, err
	}
	host, err := readString(r)
	if err != nil {
		return Handshake{}, err
	}
	if r.Len() < 2 {
		return Handshake{}, errors.New("truncated handshake port")
	}
	var port uint16
	if err := binary.Read(r, binary.BigEndian, &port); err != nil {
		return Handshake{}, err
	}
	nextState, _, err := readVarInt(r)
	if err != nil {
		return Handshake{}, err
	}
	return Handshake{Protocol: protocol, Host: host, Port: port, NextState: nextState}, nil
}

func encodeHandshake(h Handshake) []byte {
	payload := []byte{0x00}
	payload = append(payload, encodeVarInt(h.Protocol)...)
	payload = append(payload, encodeString(h.Host)...)
	payload = append(payload, byte(h.Port>>8), byte(h.Port))
	payload = append(payload, encodeVarInt(h.NextState)...)
	return packet(payload)
}

func statusResponsePacket(statusJSON []byte) []byte {
	payload := append([]byte{0x00}, encodeString(string(statusJSON))...)
	return packet(payload)
}

func statusRequestPacket() []byte {
	return packet([]byte{0x00})
}

func loginDisconnectPacket(messageJSON []byte) []byte {
	payload := append([]byte{0x00}, encodeString(string(messageJSON))...)
	return packet(payload)
}

func kickComponent(text string) []byte {
	doc := map[string]any{
		"text":  "MisPlease » ",
		"color": "dark_purple",
		"bold":  true,
		"extra": []map[string]any{{
			"text":  text,
			"color": "gray",
			"bold":  false,
		}},
	}
	b, _ := json.Marshal(doc)
	return b
}

// patchStatus rewrites only the player count/sample in a cached server-list
// response, keeping the proxy-rendered MOTD, favicon, version and modinfo.
func patchStatus(raw []byte, online int, clearSample bool) ([]byte, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, err
	}
	if playersRaw, ok := top["players"]; ok {
		var players map[string]json.RawMessage
		if err := json.Unmarshal(playersRaw, &players); err == nil && players != nil {
			players["online"] = json.RawMessage(strconv.Itoa(online))
			if clearSample {
				players["sample"] = json.RawMessage("[]")
			}
			encoded, err := json.Marshal(players)
			if err != nil {
				return nil, err
			}
			top["players"] = encoded
		}
	}
	return json.Marshal(top)
}

func fallbackStatus(motd, versionName string, maxPlayers int) []byte {
	doc := map[string]any{
		"version":     map[string]any{"name": versionName, "protocol": 0},
		"players":     map[string]any{"max": maxPlayers, "online": 0},
		"description": map[string]any{"text": motd, "color": "dark_purple"},
	}
	b, _ := json.Marshal(doc)
	return b
}
