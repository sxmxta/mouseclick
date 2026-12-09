//go:build windows

package app

import (
	"fmt"
	"strings"
)

// 按键名称与虚拟键码的对应表。名称是配置里保存的规范写法（如 Ctrl+C、F5、Num+）。
var keyVK = map[string]uint32{
	"Esc":         0x1B,
	"Backspace":   0x08,
	"Tab":         0x09,
	"Enter":       0x0D,
	"Space":       0x20,
	"Ctrl":        0xA2,
	"Shift":       0xA0,
	"Alt":         0xA4,
	"Win":         0x5B,
	"RCtrl":       0xA3,
	"RShift":      0xA1,
	"RAlt":        0xA5,
	"Apps":        0x5D,
	"CapsLock":    0x14,
	"NumLock":     0x90,
	"ScrollLock":  0x91,
	"Pause":       0x13,
	"Insert":      0x2D,
	"Delete":      0x2E,
	"Home":        0x24,
	"End":         0x23,
	"PageUp":      0x21,
	"PageDown":    0x22,
	"PrintScreen": 0x2C,
	"Up":          0x26,
	"Down":        0x28,
	"Left":        0x25,
	"Right":       0x27,
	"Num*":        0x6A,
	"Num+":        0x6B,
	"Num-":        0x6D,
	"Num.":        0x6E,
	"Num/":        0x6F,
	";":           0xBA,
	"=":           0xBB,
	",":           0xBC,
	"-":           0xBD,
	".":           0xBE,
	"/":           0xBF,
	"`":           0xC0,
	"[":           0xDB,
	"\\":          0xDC,
	"]":           0xDD,
	"'":           0xDE,
}

var (
	lowerKeyName      = map[string]uint32{}
	lowerKeyCanonical = map[string]string{}
	vkCanonicalName   = map[uint32]string{}
	keyAliases        = map[string]string{
		"escape":     "Esc",
		"return":     "Enter",
		"control":    "Ctrl",
		"ctl":        "Ctrl",
		"lctrl":      "Ctrl",
		"leftctrl":   "Ctrl",
		"rctrl":      "RCtrl",
		"rightctrl":  "RCtrl",
		"lshift":     "Shift",
		"leftshift":  "Shift",
		"rshift":     "RShift",
		"rightshift": "RShift",
		"lalt":       "Alt",
		"leftalt":    "Alt",
		"ralt":       "RAlt",
		"rightalt":   "RAlt",
		"super":      "Win",
		"cmd":        "Win",
		"lwin":       "Win",
		"pgup":       "PageUp",
		"pgdn":       "PageDown",
		"ins":        "Insert",
		"del":        "Delete",
		"prtsc":      "PrintScreen",
		"print":      "PrintScreen",
		"caps":       "CapsLock",
		"spacebar":   "Space",
		"apps":       "Apps",
		"menu":       "Apps",
		"numadd":     "Num+",
		"numplus":    "Num+",
		"numsub":     "Num-",
		"numminus":   "Num-",
		"numdot":     "Num.",
		"numperiod":  "Num.",
		"numdiv":     "Num/",
		"numslash":   "Num/",
		"nummul":     "Num*",
		"numstar":    "Num*",
	}
)

func init() {
	for c := 'A'; c <= 'Z'; c++ {
		keyVK[string(c)] = uint32(c)
	}
	for c := '0'; c <= '9'; c++ {
		keyVK[string(c)] = uint32(c)
	}
	for i := 1; i <= 24; i++ {
		keyVK[fmt.Sprintf("F%d", i)] = uint32(0x70 + i - 1)
	}
	for i := 0; i <= 9; i++ {
		keyVK[fmt.Sprintf("Num%d", i)] = uint32(0x60 + i)
	}
	for name, vk := range keyVK {
		lower := strings.ToLower(name)
		if _, exists := lowerKeyName[lower]; !exists {
			lowerKeyName[lower] = vk
			lowerKeyCanonical[lower] = name
		}
		if _, exists := vkCanonicalName[vk]; !exists {
			vkCanonicalName[vk] = name
		}
	}
}

// lookupKeyName 把用户输入或录到的按键解析成规范名称与虚拟键码
func lookupKeyName(s string) (uint32, string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, "", false
	}
	lower := strings.ToLower(s)
	if canonical, ok := lowerKeyCanonical[lower]; ok {
		return lowerKeyName[lower], canonical, true
	}
	if canonical, ok := keyAliases[lower]; ok {
		vk, exists := keyVK[canonical]
		return vk, canonical, exists
	}
	// 未知键允许用 VK 十六进制别名，例如 VK41，保证录到的冷门键也能回放
	upper := strings.ToUpper(s)
	if strings.HasPrefix(upper, "VK") {
		var code int64
		if _, err := fmt.Sscanf(strings.TrimPrefix(upper, "VK"), "%x", &code); err == nil && code > 0 && code <= 0xFF {
			return uint32(code), fmt.Sprintf("VK%02X", code), true
		}
	}
	return 0, "", false
}

func keyDisplayName(vk uint32) string {
	switch vk {
	case 0x10:
		return "Shift"
	case 0x11:
		return "Ctrl"
	case 0x12:
		return "Alt"
	case 0x5C:
		return "Win"
	}
	if name, ok := vkCanonicalName[vk]; ok {
		return name
	}
	return fmt.Sprintf("VK%02X", vk)
}

// isModifierVK 左右 Ctrl/Shift/Alt 和 Win 都算修饰键
func isModifierVK(vk uint32) bool {
	switch vk {
	case 0x10, 0x11, 0x12, 0xA0, 0xA1, 0xA2, 0xA3, 0xA4, 0xA5, 0x5B, 0x5C:
		return true
	}
	return false
}

func modifierDisplayName(vk uint32) (string, bool) {
	switch vk {
	case 0x10, 0xA0, 0xA1:
		return "Shift", true
	case 0x11, 0xA2, 0xA3:
		return "Ctrl", true
	case 0x12, 0xA4, 0xA5:
		return "Alt", true
	case 0x5B, 0x5C:
		return "Win", true
	}
	return "", false
}

// parseModifierToken 允许在组合键里写左右两侧的修饰键；回放统一用左侧
func parseModifierToken(tok string) (uint32, string, bool) {
	switch strings.ToLower(strings.TrimSpace(tok)) {
	case "ctrl", "control", "ctl", "lctrl", "leftctrl":
		return vkLControl, "Ctrl", true
	case "rctrl", "rightctrl":
		return vkRControl, "Ctrl", true
	case "shift", "lshift", "leftshift":
		return vkLShift, "Shift", true
	case "rshift", "rightshift":
		return vkRShift, "Shift", true
	case "alt", "lalt", "leftalt":
		return vkLMenu, "Alt", true
	case "ralt", "rightalt":
		return vkRMenu, "Alt", true
	case "win", "super", "cmd", "lwin":
		return vkLWin, "Win", true
	}
	return 0, "", false
}

var modifierOrder = []string{"Ctrl", "Shift", "Alt", "Win"}

func sortModifierNames(names []string) []string {
	seen := map[string]bool{}
	for _, n := range names {
		seen[n] = true
	}
	out := make([]string, 0, len(seen))
	for _, n := range modifierOrder {
		if seen[n] {
			out = append(out, n)
			delete(seen, n)
		}
	}
	for n := range seen {
		out = append(out, n)
	}
	return out
}

// parseKeyComboFull 解析 Ctrl+Shift+A 这类写法。从右往左找 '+'，
// 这样 Num+ / Num- 这类名字里带符号的键不会被错误切开。
func parseKeyComboFull(s string) (mods []uint32, modNames []string, vk uint32, ok bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil, 0, false
	}
	positions := make([]int, 0, strings.Count(s, "+")+1)
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '+' {
			positions = append(positions, i)
		}
	}
	positions = append(positions, -1)

	for _, pos := range positions {
		keyPart := s[pos+1:]
		code, _, found := lookupKeyName(keyPart)
		if !found {
			continue
		}
		prefix := ""
		if pos >= 0 {
			prefix = s[:pos]
		}
		m, n, good := parseModifierPrefix(prefix)
		if !good {
			continue
		}
		return m, n, code, true
	}
	return nil, nil, 0, false
}

func parseModifierPrefix(prefix string) ([]uint32, []string, bool) {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		return nil, nil, true
	}
	var mods []uint32
	var names []string
	for _, tok := range strings.Split(prefix, "+") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			return nil, nil, false
		}
		vk, name, ok := parseModifierToken(tok)
		if !ok {
			return nil, nil, false
		}
		mods = append(mods, vk)
		names = append(names, name)
	}
	return mods, sortModifierNames(names), true
}

// parseKeyCombo 供回放使用：mods 是修饰键的虚拟键码，vk 是主键
func parseKeyCombo(s string) (mods []uint32, vk uint32, ok bool) {
	mods, _, vk, ok = parseKeyComboFull(s)
	return mods, vk, ok
}

func canonicalKeyCombo(s string) (string, bool) {
	_, names, vk, ok := parseKeyComboFull(s)
	if !ok {
		return "", false
	}
	key := keyDisplayName(vk)
	if name, isMod := modifierDisplayName(vk); isMod {
		key = name
	}
	if len(names) == 0 {
		return key, true
	}
	return strings.Join(names, "+") + "+" + key, true
}

func normalizeKeyCombo(s string) string {
	if c, ok := canonicalKeyCombo(s); ok {
		return c
	}
	return strings.TrimSpace(s)
}

func keyComboValid(s string) bool {
	_, _, _, ok := parseKeyComboFull(s)
	return ok
}

// keyComboDisplay 录制时把「当前按住的修饰键 + 主键」拼成步骤里的按键名
func keyComboDisplay(mods []uint32, vk uint32) string {
	var names []string
	for _, m := range mods {
		if n, ok := modifierDisplayName(m); ok {
			names = append(names, n)
		}
	}
	names = sortModifierNames(names)
	key := keyDisplayName(vk)
	if len(names) == 0 {
		return key
	}
	return strings.Join(names, "+") + "+" + key
}

func isExtendedVK(vk uint32) bool {
	switch vk {
	case 0x21, 0x22, 0x23, 0x24, 0x25, 0x26, 0x27, 0x28, // PageUp/Down, Home/End, 方向键
		0x2C, 0x2D, 0x2E, // PrintScreen, Insert, Delete
		0x5B, 0x5C, 0x5D, // Win, Apps
		0x6F,       // 小键盘 /
		0x90,       // NumLock
		0xA3, 0xA5: // 右 Ctrl / 右 Alt
		return true
	}
	return false
}

func keyDown(vk uint32) bool {
	return sendKeyEvent(vk, false)
}

func keyUp(vk uint32) bool {
	return sendKeyEvent(vk, true)
}
