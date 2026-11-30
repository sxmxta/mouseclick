//go:build windows

package app

import (
	"syscall"
)

// 全局低级钩子的公共定义：鼠标录制和键盘热键都走这里，避免两个文件各写一份 proc。
const (
	whKeyboardLL = 13 // WH_KEYBOARD_LL
	whMouseLL    = 14 // WH_MOUSE_LL

	wmKeyDown    = 0x0100
	wmKeyUp      = 0x0101
	wmSysKeyDown = 0x0104
	wmSysKeyUp   = 0x0105

	llkhfInjected = 0x10 // 事件由 SendInput 注入，录制和热键都要忽略，避免自己触发自己
	llmhfInjected = 0x01

	wmHotkeyPosted = 0x0312 // 与 WM_HOTKEY 相同：钩子匹配到热键时直接投递这条消息
)

// 钩子与热键共用的虚拟键码
const (
	vkShift    = 0x10
	vkControl  = 0x11
	vkMenu     = 0x12
	vkLShift   = 0xA0
	vkRShift   = 0xA1
	vkLControl = 0xA2
	vkRControl = 0xA3
	vkLMenu    = 0xA4
	vkRMenu    = 0xA5
	vkLWin     = 0x5B
	vkRWin     = 0x5C
)

// kbdllHook 对应 Win32 KBDLLHOOKSTRUCT
type kbdllHook struct {
	vkCode    uint32
	scanCode  uint32
	flags     uint32
	time      uint32
	extraInfo uintptr
}

var (
	procSetWindowsHookExW   = user32DLL.NewProc("SetWindowsHookExW")
	procUnhookWindowsHookEx = user32DLL.NewProc("UnhookWindowsHookEx")
	procCallNextHookEx      = user32DLL.NewProc("CallNextHookEx")
	procPostMessageW        = user32DLL.NewProc("PostMessageW")
	procGetAsyncKeyState    = user32DLL.NewProc("GetAsyncKeyState")
	procGetWindowRect       = user32DLL.NewProc("GetWindowRect")
	procMapVirtualKeyW      = user32DLL.NewProc("MapVirtualKeyW")

	procGetModuleHandleW = syscall.NewLazyDLL("kernel32.dll").NewProc("GetModuleHandleW")
	procRtlMoveMemory    = syscall.NewLazyDLL("kernel32.dll").NewProc("RtlMoveMemory")

	// 低级钩子回调里不能直接用 uintptr 转指针，统一用 RtlMoveMemory 拷贝系统结构体
	copyHookStruct = func(dst, src uintptr, size uintptr) {
		procRtlMoveMemory.Call(dst, src, size)
	}
)

// installLowLevelHook 安装 WH_MOUSE_LL / WH_KEYBOARD_LL 全局钩子，返回 0 表示失败。
// 钩子挂在调用线程（界面线程）上，由 LCL 的主消息循环负责分发。
func installLowLevelHook(kind int, callback uintptr) uintptr {
	mod, _, _ := procGetModuleHandleW.Call(0)
	h, _, _ := procSetWindowsHookExW.Call(uintptr(kind), callback, mod, 0)
	return h
}

func removeLowLevelHook(h uintptr) {
	if h != 0 {
		procUnhookWindowsHookEx.Call(h)
	}
}
