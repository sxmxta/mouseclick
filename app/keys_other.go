//go:build !windows

package app

// 非 Windows 平台不注入键盘，也不录制键盘，保留接口便于跨平台编译
func keyDown(vk uint32) bool { return false }

func keyUp(vk uint32) bool { return false }

func parseKeyCombo(s string) (mods []uint32, vk uint32, ok bool) {
	return nil, 0, false
}

func normalizeKeyCombo(s string) string { return s }

func keyComboValid(s string) bool { return false }

func keyComboDisplay(mods []uint32, vk uint32) string { return "" }

func isModifierVK(vk uint32) bool { return false }

func modifierDisplayName(vk uint32) (string, bool) { return "", false }
