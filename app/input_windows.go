//go:build windows

package app

import (
	"sync"
	"syscall"
	"unsafe"

	"github.com/energye/lcl/pkgs/win"
)

// SendInput 鼠标事件标志（WinUser.h）
const (
	mouseEventLeftDown   = 0x0002
	mouseEventLeftUp     = 0x0004
	mouseEventRightDown  = 0x0008
	mouseEventRightUp    = 0x0010
	mouseEventMiddleDown = 0x0020
	mouseEventMiddleUp   = 0x0040
	mouseEventWheel      = 0x0800
	inputMouse           = 0
	inputKeyboard        = 1
	keyEventExtended     = 0x0001
	keyEventKeyUp        = 0x0002
	vkEscape             = 0x1B
)

// mouseInput 对应 Win32 MOUSEINPUT，amd64 下大小为 32 字节
type mouseInput struct {
	dx        int32
	dy        int32
	mouseData uint32
	flags     uint32
	time      uint32
	extraInfo uintptr
}

// input 对应 Win32 INPUT。
// 不手工加对齐填充：Go 会按 mouseInput 的 uintptr 对齐自动补齐，
// 这样 386 下是 28 字节、amd64 下是 40 字节，避免 32 位构建结构体偏大。
type input struct {
	typ uint32
	mi  mouseInput
}

// keybdInput 对应 Win32 KEYBDINPUT（amd64 24 字节 / 386 16 字节）
type keybdInput struct {
	wVk       uint16
	wScan     uint16
	dwFlags   uint32
	time      uint32
	extraInfo uintptr
}

// inputKey 对应 type=INPUT_KEYBOARD 的 Win32 INPUT。
// 用 mouseInput 的大小补齐联合体，保证 cbSize 与鼠标事件完全一致（amd64 40 / 386 28）。
type inputKey struct {
	typ uint32
	ki  keybdInput
	_   [unsafe.Sizeof(mouseInput{}) - unsafe.Sizeof(keybdInput{})]byte
}

// 编译期校验：键盘 INPUT 必须与鼠标 INPUT 等长，否则 SendInput 会整批失败
var (
	_ [unsafe.Sizeof(inputKey{}) - unsafe.Sizeof(input{})]byte
	_ [unsafe.Sizeof(input{}) - unsafe.Sizeof(inputKey{})]byte
)

var (
	user32DLL     = syscall.NewLazyDLL("user32.dll")
	procSendInput = user32DLL.NewProc("SendInput")
	procKeyState  = user32DLL.NewProc("GetAsyncKeyState")

	winmmDLL            = syscall.NewLazyDLL("winmm.dll")
	procTimeBeginPeriod = winmmDLL.NewProc("timeBeginPeriod")
	procTimeEndPeriod   = winmmDLL.NewProc("timeEndPeriod")

	timerMu     sync.Mutex
	timerRefCnt int
)

func sendMouse(flags uint32) {
	sendMouseData(flags, 0)
}

func sendMouseData(flags uint32, data uint32) {
	var in input
	in.typ = inputMouse
	in.mi.flags = flags
	in.mi.mouseData = data
	// 失败（例如被 UIPI 拦截）时静默忽略：连点器不适合弹窗打断
	_, _, _ = procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
}

func mouseDown(b clickButton) {
	switch b {
	case btnMiddle:
		sendMouse(mouseEventMiddleDown)
	case btnRight:
		sendMouse(mouseEventRightDown)
	default:
		sendMouse(mouseEventLeftDown)
	}
}

func mouseUp(b clickButton) {
	switch b {
	case btnMiddle:
		sendMouse(mouseEventMiddleUp)
	case btnRight:
		sendMouse(mouseEventRightUp)
	default:
		sendMouse(mouseEventLeftUp)
	}
}

func setCursorPos(x, y int32) {
	win.SetCursorPos(x, y)
}

// mouseWheel 发送滚轮事件，delta 为 120 的整数倍（正数向上）
func mouseWheel(delta int32) {
	if delta == 0 {
		return
	}
	sendMouseData(mouseEventWheel, uint32(delta))
}

// sendKeyEvent 注入一次键盘按下 / 抬起。同时填 VK 和扫描码，兼容只认扫描码的游戏。
func sendKeyEvent(vk uint32, up bool) {
	if vk == 0 {
		return
	}
	var in inputKey
	in.typ = inputKeyboard
	in.ki.wVk = uint16(vk)
	if sc, _, _ := procMapVirtualKeyW.Call(uintptr(vk), 0); sc != 0 {
		in.ki.wScan = uint16(sc)
	}
	var flags uint32
	if up {
		flags |= keyEventKeyUp
	}
	if isExtendedVK(vk) {
		flags |= keyEventExtended
	}
	in.ki.dwFlags = flags
	// 失败（例如被 UIPI 拦截）时静默忽略
	_, _, _ = procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
}

// escapePressed 查询 Esc 是否按下。热键钩子可用时只看物理 Esc，
// 避免脚本回放里注入的 Esc 把脚本自己急停；否则退回 GetAsyncKeyState 轮询。
func escapePressed() bool {
	if down, ok := hookEscPressed(); ok {
		return down
	}
	r, _, _ := procKeyState.Call(uintptr(vkEscape))
	return uint16(r)&0x8000 != 0
}

// enableHighResTimer 把系统定时器精度提到 1ms，让连点间隔更准
func enableHighResTimer() {
	timerMu.Lock()
	defer timerMu.Unlock()
	if timerRefCnt == 0 {
		if err := procTimeBeginPeriod.Find(); err == nil {
			_, _, _ = procTimeBeginPeriod.Call(1)
		}
	}
	timerRefCnt++
}

func disableHighResTimer() {
	timerMu.Lock()
	defer timerMu.Unlock()
	if timerRefCnt > 0 {
		timerRefCnt--
		if timerRefCnt == 0 {
			if err := procTimeEndPeriod.Find(); err == nil {
				_, _, _ = procTimeEndPeriod.Call(1)
			}
		}
	}
}
