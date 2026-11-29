package action

import (
	"fmt"
	"strings"
)

// Key describes one key the agent may press: its X11 keysym name (xdotool,
// wtype on Linux) and its Windows virtual-key code.
type Key struct {
	X11      string
	VK       uint16
	Extended bool // needs KEYEVENTF_EXTENDEDKEY
	Modifier bool
}

// KeyTable is the allowlist of key names. A combination is modifiers plus at
// most one other key, written like "ctrl+shift+esc".
var KeyTable = func() map[string]Key {
	t := map[string]Key{
		"ctrl":  {X11: "ctrl", VK: 0x11, Modifier: true},
		"alt":   {X11: "alt", VK: 0x12, Modifier: true},
		"shift": {X11: "shift", VK: 0x10, Modifier: true},
		"super": {X11: "super", VK: 0x5B, Extended: true, Modifier: true},

		"tab":         {X11: "Tab", VK: 0x09},
		"enter":       {X11: "Return", VK: 0x0D},
		"esc":         {X11: "Escape", VK: 0x1B},
		"space":       {X11: "space", VK: 0x20},
		"backspace":   {X11: "BackSpace", VK: 0x08},
		"delete":      {X11: "Delete", VK: 0x2E, Extended: true},
		"insert":      {X11: "Insert", VK: 0x2D, Extended: true},
		"home":        {X11: "Home", VK: 0x24, Extended: true},
		"end":         {X11: "End", VK: 0x23, Extended: true},
		"pageup":      {X11: "Prior", VK: 0x21, Extended: true},
		"pagedown":    {X11: "Next", VK: 0x22, Extended: true},
		"up":          {X11: "Up", VK: 0x26, Extended: true},
		"down":        {X11: "Down", VK: 0x28, Extended: true},
		"left":        {X11: "Left", VK: 0x25, Extended: true},
		"right":       {X11: "Right", VK: 0x27, Extended: true},
		"printscreen": {X11: "Print", VK: 0x2C, Extended: true},

		"playpause":  {X11: "XF86AudioPlay", VK: 0xB3, Extended: true},
		"nexttrack":  {X11: "XF86AudioNext", VK: 0xB0, Extended: true},
		"prevtrack":  {X11: "XF86AudioPrev", VK: 0xB1, Extended: true},
		"stopmedia":  {X11: "XF86AudioStop", VK: 0xB2, Extended: true},
		"volumeup":   {X11: "XF86AudioRaiseVolume", VK: 0xAF, Extended: true},
		"volumedown": {X11: "XF86AudioLowerVolume", VK: 0xAE, Extended: true},
		"mute":       {X11: "XF86AudioMute", VK: 0xAD, Extended: true},
	}
	for c := 'a'; c <= 'z'; c++ {
		t[string(c)] = Key{X11: string(c), VK: uint16(c - 'a' + 'A')}
	}
	for c := '0'; c <= '9'; c++ {
		t[string(c)] = Key{X11: string(c), VK: uint16(c)}
	}
	for i := 1; i <= 24; i++ {
		t[fmt.Sprintf("f%d", i)] = Key{X11: fmt.Sprintf("F%d", i), VK: uint16(0x70 + i - 1)}
	}
	return t
}()

var keyAliases = map[string]string{
	"control": "ctrl", "win": "super", "windows": "super", "cmd": "super", "meta": "super",
	"return": "enter", "escape": "esc", "del": "delete", "ins": "insert",
	"pgup": "pageup", "pgdn": "pagedown", "prtsc": "printscreen", "print": "printscreen",
}

var modifierOrder = []string{"ctrl", "alt", "shift", "super"}

// NormalizeKeys parses a combination such as "Alt + Tab" and returns its
// canonical form "alt+tab": lower case, aliases resolved, modifiers first in
// a fixed order.
func NormalizeKeys(s string) (string, error) {
	if strings.TrimSpace(s) == "" {
		return "", fmt.Errorf("keys: name at least one key, e.g. alt+tab or f10")
	}
	mods := map[string]bool{}
	main := ""
	for _, part := range strings.Split(s, "+") {
		name := strings.ToLower(strings.TrimSpace(part))
		if alias, ok := keyAliases[name]; ok {
			name = alias
		}
		k, ok := KeyTable[name]
		if !ok {
			return "", fmt.Errorf("keys: unknown key %q", strings.TrimSpace(part))
		}
		if k.Modifier {
			if mods[name] {
				return "", fmt.Errorf("keys: %s appears twice", name)
			}
			mods[name] = true
			continue
		}
		if main != "" {
			return "", fmt.Errorf("keys: only one non-modifier key per combination (%s and %s)", main, name)
		}
		main = name
	}
	var out []string
	for _, m := range modifierOrder {
		if mods[m] {
			out = append(out, m)
		}
	}
	if main != "" {
		out = append(out, main)
	}
	return strings.Join(out, "+"), nil
}

// SplitKeys returns the keys of a normalized combination, modifiers first.
func SplitKeys(normalized string) []Key {
	var out []Key
	for _, name := range strings.Split(normalized, "+") {
		out = append(out, KeyTable[name])
	}
	return out
}
