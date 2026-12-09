//go:build !windows

package app

// 非 Windows 平台没有原生确认框，直接放行
func confirmAction(title, text string) bool { return true }
