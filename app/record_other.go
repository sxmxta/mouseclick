//go:build !windows

package app

// 非 Windows 平台不支持鼠标 / 键盘录制，保留接口便于跨平台编译
func recLog(format string, args ...any) {}

func installRecorder(r *recorder) {}

func uninstallRecorder() {}

func startMouseHook() bool { return false }

func stopMouseHook() {}

func startKeyboardHook() bool { return false }

func stopKeyboardHook() {}

func windowContains(hwnd uintptr, x, y int32) bool { return false }
