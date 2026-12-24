package main

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// --- Velocity velocity.toml (the subset the gate needs while the proxy sleeps) ---

type MotdConfig struct {
	Motd           string
	ShowMaxPlayers int
}

// parseVelocityToml extracts the two values the gate needs for status pings.
// Velocity has no config API outside the JVM, and the file is small and flat;
// parsing line by line avoids a TOML dependency in the scratch image.
func parseVelocityToml(data []byte) (cfg MotdConfig, hasMotd, hasMax bool) {
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "[") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		switch key {
		case "motd":
			if strings.HasPrefix(value, "\"") {
				if unquoted, err := strconv.Unquote(value); err == nil {
					cfg.Motd = unquoted
					hasMotd = true
				}
			} else {
				cfg.Motd = strings.Trim(value, "'")
				hasMotd = true
			}
		case "show-max-players":
			if n, err := strconv.Atoi(value); err == nil && n > 0 {
				cfg.ShowMaxPlayers = n
				hasMax = true
			}
		}
	}
	return cfg, hasMotd, hasMax
}

// MotdSource reads velocity.toml, re-reading only when the file changes.
// Missing/unreadable config falls back to the configured fallback values.
type MotdSource struct {
	path         string
	fallbackMotd string
	fallbackMax  int

	mu       sync.Mutex
	loaded   bool
	modTime  time.Time
	size     int64
	current  MotdConfig
}

func NewMotdSource(path, fallbackMotd string, fallbackMax int) *MotdSource {
	return &MotdSource{path: path, fallbackMotd: fallbackMotd, fallbackMax: fallbackMax}
}

func (m *MotdSource) Current() MotdConfig {
	if m == nil {
		return MotdConfig{Motd: "MisPlease", ShowMaxPlayers: 20}
	}
	fallback := MotdConfig{Motd: m.fallbackMotd, ShowMaxPlayers: m.fallbackMax}
	if m.path == "" {
		return fallback
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	info, err := os.Stat(m.path)
	if err != nil {
		if m.loaded {
			return m.current
		}
		return fallback
	}
	if m.loaded && info.ModTime().Equal(m.modTime) && info.Size() == m.size {
		return m.current
	}
	data, err := os.ReadFile(m.path)
	if err != nil {
		if m.loaded {
			return m.current
		}
		return fallback
	}
	cfg, hasMotd, hasMax := parseVelocityToml(data)
	if !hasMotd {
		cfg.Motd = m.fallbackMotd
	}
	if !hasMax {
		cfg.ShowMaxPlayers = m.fallbackMax
	}
	m.current = cfg
	m.loaded = true
	m.modTime = info.ModTime()
	m.size = info.Size()
	return cfg
}

// --- MiniMessage subset renderer (named/hex colours, bold/italic/underline/strike/obfuscated, newline) ---

type mmStyle struct {
	Color         string
	Bold          bool
	Italic        bool
	Underlined    bool
	Strikethrough bool
	Obfuscated    bool
}

type mmSegment struct {
	Text  string
	Style mmStyle
}

var mmColors = map[string]string{
	"black":        "black",
	"dark_blue":    "dark_blue",
	"dark_green":   "dark_green",
	"dark_aqua":    "dark_aqua",
	"dark_red":     "dark_red",
	"dark_purple":  "dark_purple",
	"gold":         "gold",
	"gray":         "gray",
	"grey":         "gray",
	"dark_gray":    "dark_gray",
	"dark_grey":    "dark_gray",
	"blue":         "blue",
	"green":        "green",
	"aqua":         "aqua",
	"red":          "red",
	"light_purple": "light_purple",
	"purple":       "light_purple",
	"yellow":       "yellow",
	"white":        "white",
}

func isHexColor(s string) bool {
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	for _, c := range s[1:] {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func parseMiniMessage(src string) []mmSegment {
	var out []mmSegment
	var buf strings.Builder
	style := mmStyle{}
	var stack []mmStyle

	flush := func() {
		if buf.Len() > 0 {
			out = append(out, mmSegment{Text: buf.String(), Style: style})
			buf.Reset()
		}
	}

	for i := 0; i < len(src); {
		if src[i] == '<' {
			if end := strings.IndexByte(src[i:], '>'); end > 0 {
				rawTag := src[i+1 : i+end]
				tag := strings.ToLower(strings.TrimSpace(rawTag))
				if tag == "newline" || tag == "br" {
					buf.WriteByte('\n')
					i += end + 1
					continue
				}
				closing := strings.HasPrefix(tag, "/")
				name := strings.TrimPrefix(tag, "/")
				name = strings.TrimPrefix(name, "color:")
				changed := true
				if closing {
					flush()
					if len(stack) > 0 {
						style = stack[len(stack)-1]
						stack = stack[:len(stack)-1]
					}
				} else if color, ok := mmColors[name]; ok {
					flush()
					stack = append(stack, style)
					style.Color = color
				} else if isHexColor(name) {
					flush()
					stack = append(stack, style)
					style.Color = name
				} else {
					switch name {
					case "bold", "b":
						flush()
						stack = append(stack, style)
						style.Bold = true
					case "italic", "i", "em":
						flush()
						stack = append(stack, style)
						style.Italic = true
					case "underlined", "u":
						flush()
						stack = append(stack, style)
						style.Underlined = true
					case "strikethrough", "st":
						flush()
						stack = append(stack, style)
						style.Strikethrough = true
					case "obfuscated", "obf":
						flush()
						stack = append(stack, style)
						style.Obfuscated = true
					case "reset":
						flush()
						stack = append(stack, style)
						style = mmStyle{}
					default:
						changed = false
					}
				}
				if changed {
					i += end + 1
					continue
				}
			}
		}
		buf.WriteByte(src[i])
		i++
	}
	flush()
	return out
}

func segmentsToComponent(segs []mmSegment) json.RawMessage {
	extra := make([]map[string]any, 0, len(segs))
	for _, seg := range segs {
		if seg.Text == "" {
			continue
		}
		obj := map[string]any{"text": seg.Text}
		if seg.Style.Color != "" {
			obj["color"] = seg.Style.Color
		}
		if seg.Style.Bold {
			obj["bold"] = true
		}
		if seg.Style.Italic {
			obj["italic"] = true
		}
		if seg.Style.Underlined {
			obj["underlined"] = true
		}
		if seg.Style.Strikethrough {
			obj["strikethrough"] = true
		}
		if seg.Style.Obfuscated {
			obj["obfuscated"] = true
		}
		extra = append(extra, obj)
	}
	doc := map[string]any{"text": "", "extra": extra}
	b, _ := json.Marshal(doc)
	return b
}

func renderMiniMessage(src string) json.RawMessage {
	return segmentsToComponent(parseMiniMessage(src))
}

// --- Maintenance MOTD rewrite (same algorithm as velocity-maintenance plugin) ---

func isMiniTagToken(s string) (int, bool) {
	if !strings.HasPrefix(s, "<") {
		return 0, false
	}
	end := strings.IndexByte(s, '>')
	if end <= 1 {
		return 0, false
	}
	body := s[1:end]
	if strings.HasPrefix(body, "/") {
		body = body[1:]
	}
	body = strings.TrimPrefix(body, "color:")
	if body == "newline" || body == "br" || body == "reset" {
		return end + 1, true
	}
	if _, ok := mmColors[body]; ok {
		return end + 1, true
	}
	if isHexColor(body) {
		return end + 1, true
	}
	switch body {
	case "bold", "b", "italic", "i", "em", "underlined", "u", "strikethrough", "st", "obfuscated", "obf":
		return end + 1, true
	}
	return 0, false
}

func scanTagsLeft(s string, pos int) (int, bool) {
	for pos > 0 && s[pos-1] == '>' {
		open := strings.LastIndexByte(s[:pos-1], '<')
		if open < 0 {
			break
		}
		if _, ok := isMiniTagToken(s[open:pos]); !ok {
			break
		}
		pos = open
	}
	return pos, pos < len(s)
}

func scanTagsRight(s string, pos int) int {
	for pos < len(s) && s[pos] == '<' {
		if n, ok := isMiniTagToken(s[pos:]); ok {
			pos += n
			continue
		}
		break
	}
	return pos
}

// maintenanceMotd swaps the centred brand name on the first MOTD line for
// "(en mantenimiento)", preserving the line's visible width/padding.
func maintenanceMotd(normal string) string {
	const oldLabel = "MisPlease"
	const newLabel = "(en mantenimiento)"
	const styleOpen = "<dark_purple><bold>"
	const styleClose = "</bold></dark_purple>"

	idx := strings.Index(normal, oldLabel)
	if idx < 0 {
		// Fallback for a MOTD that no longer contains the brand name: prepend the flag.
		return styleOpen + newLabel + styleClose + " " + normal
	}
	tagStart, _ := scanTagsLeft(normal, idx)
	tagEnd := scanTagsRight(normal, idx+len(oldLabel))

	spaceStart := tagStart
	for spaceStart > 0 && normal[spaceStart-1] == ' ' {
		spaceStart--
	}
	spaceEnd := tagEnd
	for spaceEnd < len(normal) && normal[spaceEnd] == ' ' {
		spaceEnd++
	}
	leftPad := tagStart - spaceStart
	rightPad := spaceEnd - tagEnd
	width := leftPad + len(oldLabel) + rightPad
	remaining := width - len(newLabel)
	if remaining < 0 {
		remaining = 0
	}
	newLeft := remaining / 2
	newRight := remaining - newLeft
	return normal[:spaceStart] + strings.Repeat(" ", newLeft) +
		normal[tagStart:idx] + newLabel + normal[idx+len(oldLabel):tagEnd] +
		strings.Repeat(" ", newRight) + normal[spaceEnd:]
}

// --- Legacy '&' formatting for the maintenance kick message ---

var legacyColors = map[byte]string{
	'0': "black", '1': "dark_blue", '2': "dark_green", '3': "dark_aqua",
	'4': "dark_red", '5': "dark_purple", '6': "gold", '7': "gray",
	'8': "dark_gray", '9': "blue", 'a': "green", 'b': "aqua",
	'c': "red", 'd': "light_purple", 'e': "yellow", 'f': "white",
}

func legacyAmpersandComponent(msg string) json.RawMessage {
	var segs []mmSegment
	var buf strings.Builder
	style := mmStyle{}
	flush := func() {
		if buf.Len() > 0 {
			segs = append(segs, mmSegment{Text: buf.String(), Style: style})
			buf.Reset()
		}
	}
	for i := 0; i < len(msg); i++ {
		c := msg[i]
		if (c == '&' || c == '§') && i+1 < len(msg) {
			code := msg[i+1]
			lower := code
			if lower >= 'A' && lower <= 'Z' {
				lower += 'a' - 'A'
			}
			if color, ok := legacyColors[lower]; ok {
				flush()
				style = mmStyle{Color: color}
				i++
				continue
			}
			switch lower {
			case 'l':
				flush()
				style.Bold = true
				i++
				continue
			case 'o':
				flush()
				style.Italic = true
				i++
				continue
			case 'n':
				flush()
				style.Underlined = true
				i++
				continue
			case 'm':
				flush()
				style.Strikethrough = true
				i++
				continue
			case 'k':
				flush()
				style.Obfuscated = true
				i++
				continue
			case 'r':
				flush()
				style = mmStyle{}
				i++
				continue
			}
		}
		buf.WriteByte(c)
	}
	flush()
	return segmentsToComponent(segs)
}
