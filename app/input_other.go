//go:build !windows

package app

// 非 Windows 平台不支持鼠标注入，保留接口便于跨平台编译
func mouseDown(b clickButton) bool { return false }

func mouseUp(b clickButton) bool { return false }

func setCursorPos(x, y int32) {}

func moveMouseRelative(dx, dy int32) bool { return false }

func mouseWheel(delta int32) bool { return false }

func escapePressed() bool { return false }

func enableHighResTimer() {}

func disableHighResTimer() {}

// 消息模式原语：非 Windows 平台不注入任何输入
func cursorPos() (x, y int32) { return 0, 0 }

func pointerMoveTo(x, y int32) bool { return false }

func pointerDragMoveTo(btn clickButton, x, y int32) bool { return false }

func pointerDownAt(btn clickButton, x, y int32) bool { return false }

func pointerUpAt(btn clickButton, x, y int32) bool { return false }

func pointerWheelAt(x, y int32, delta int32) bool { return false }
