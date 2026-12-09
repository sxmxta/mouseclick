//go:build windows

package app

import (
	"fmt"
	"os"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// 录制调试日志：只有设置了 MOUSECLICK_REC_DEBUG 环境变量才写文件
var recDebugOn = os.Getenv("MOUSECLICK_REC_DEBUG") != ""

func recLog(format string, args ...any) {
	if !recDebugOn {
		return
	}
	f, err := os.OpenFile(os.Getenv("MOUSECLICK_REC_DEBUG"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().Format("15:04:05.000"), fmt.Sprintf(format, args...))
}

// 低级鼠标 / 键盘钩子：录制时抓点击、拖拽、滚轮和按键，不注入任何输入
const (
	wmLButtonDn  = 0x0201
	wmLButtonUp  = 0x0202
	wmRButtonDn  = 0x0204
	wmRButtonUp  = 0x0205
	wmMButtonDn  = 0x0207
	wmMButtonUp  = 0x0208
	wmMouseWheel = 0x020A
)

type hookPoint struct {
	x, y int32
}

// isMouseRecordMessage 只放行录制需要的鼠标消息；移动等高频事件直接跳过，
// 避免每次移动都拷贝结构体、进一次锁。
func isMouseRecordMessage(msg uint32) bool {
	switch msg {
	case wmLButtonDn, wmLButtonUp, wmRButtonDn, wmRButtonUp, wmMButtonDn, wmMButtonUp, wmMouseWheel:
		return true
	}
	return false
}

// msllHook 对应 Win32 MSLLHOOKSTRUCT（分两次定义避免 32/64 位对齐问题）
type msllHook struct {
	pt        hookPoint
	mouseData uint32
	flags     uint32
	time      uint32
	extraInfo uintptr
}

var (
	recActiveMu sync.Mutex
	recActive   *recorder

	hookMu             sync.Mutex
	mouseHookHandle    uintptr
	keyboardHookHandle uintptr

	mouseHookCallback = syscall.NewCallback(func(nCode, wParam, lParam uintptr) uintptr {
		if int32(nCode) >= 0 && lParam != 0 {
			msg := uint32(wParam)
			isRec := isMouseRecordMessage(msg)
			isMove := msg == wmMouseMove
			// 移动消息只在拖拽采样期间处理：回调先做廉价判断，避免每次移动都拷贝结构体
			if (isRec || isMove) && (!isMove || recorderWantsDragSample()) {
				// 用 RtlMoveMemory 把系统结构体拷进 Go 变量，避免 uintptr 直接转指针
				var ev msllHook
				copyHookStruct(uintptr(unsafe.Pointer(&ev)), lParam, unsafe.Sizeof(ev))
				if ev.flags&llmhfInjected == 0 {
					if r := currentRecorder(); r != nil {
						if isMove {
							r.handleMove(ev.pt.x, ev.pt.y, ev.time)
						} else {
							r.handleHookMessage(msg, &ev)
						}
					} else if isRec {
						if p := currentRegionPicker(); p != nil {
							p.handleMouseHook(msg, &ev)
						}
					}
				}
			}
		}
		res, _, _ := procCallNextHookEx.Call(0, nCode, wParam, lParam)
		return res
	})

	keyboardHookCallback = syscall.NewCallback(func(nCode, wParam, lParam uintptr) uintptr {
		if int32(nCode) >= 0 {
			if r := currentRecorder(); r != nil && lParam != 0 {
				var ev kbdllHook
				copyHookStruct(uintptr(unsafe.Pointer(&ev)), lParam, unsafe.Sizeof(ev))
				if ev.flags&llkhfInjected == 0 {
					r.handleKeyboardMessage(uint32(wParam), &ev)
				}
			}
		}
		res, _, _ := procCallNextHookEx.Call(0, nCode, wParam, lParam)
		return res
	})
)

func currentRecorder() *recorder {
	recActiveMu.Lock()
	defer recActiveMu.Unlock()
	return recActive
}

// recorderWantsDragSample 钩子回调的廉价判断：正在拖拽采样才处理鼠标移动
func recorderWantsDragSample() bool {
	return currentRecorder().wantsDragSample()
}

func installRecorder(r *recorder) {
	recActiveMu.Lock()
	recActive = r
	recActiveMu.Unlock()
}

func uninstallRecorder() {
	recActiveMu.Lock()
	recActive = nil
	recActiveMu.Unlock()
}

// windowContains 判断屏幕坐标是否落在窗口矩形内（用于滤掉点「停止」那一下）
func windowContains(hwnd uintptr, x, y int32) bool {
	if hwnd == 0 {
		return false
	}
	var r struct {
		left, top, right, bottom int32
	}
	procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	return x >= r.left && x <= r.right && y >= r.top && y <= r.bottom
}

// handleHookMessage 把 Windows 鼠标消息翻译成录制事件
func (r *recorder) handleHookMessage(msg uint32, ev *msllHook) {
	if ev == nil {
		return
	}
	switch msg {
	case wmLButtonDn:
		r.onEvent(recEvDown, btnLeft, ev.pt.x, ev.pt.y, 0, ev.time)
	case wmLButtonUp:
		r.onEvent(recEvUp, btnLeft, ev.pt.x, ev.pt.y, 0, ev.time)
	case wmRButtonDn:
		r.onEvent(recEvDown, btnRight, ev.pt.x, ev.pt.y, 0, ev.time)
	case wmRButtonUp:
		r.onEvent(recEvUp, btnRight, ev.pt.x, ev.pt.y, 0, ev.time)
	case wmMButtonDn:
		r.onEvent(recEvDown, btnMiddle, ev.pt.x, ev.pt.y, 0, ev.time)
	case wmMButtonUp:
		r.onEvent(recEvUp, btnMiddle, ev.pt.x, ev.pt.y, 0, ev.time)
	case wmMouseWheel:
		delta := int(int16(uint16(ev.mouseData >> 16)))
		notches := delta / 120
		if notches == 0 {
			if delta > 0 {
				notches = 1
			} else {
				notches = -1
			}
		}
		r.onEvent(recEvWheel, btnLeft, ev.pt.x, ev.pt.y, notches, ev.time)
	}
}

// handleKeyboardMessage 把低级键盘消息翻译成录制事件；按键的按下 / 抬起在 recorder 里配对
func (r *recorder) handleKeyboardMessage(msg uint32, ev *kbdllHook) {
	if ev == nil {
		return
	}
	switch msg {
	case wmKeyDown, wmSysKeyDown:
		r.onKeyDown(ev.vkCode, ev.time)
	case wmKeyUp, wmSysKeyUp:
		r.onKeyUp(ev.vkCode, ev.time)
	}
}

// startMouseHook 在调用线程（界面线程）上装钩子：LCL 的主消息循环负责把
// 系统发来的钩子通知取出来，低级钩子就是这样触发的，不需要自己泵消息。
func startMouseHook() bool {
	hookMu.Lock()
	defer hookMu.Unlock()
	if mouseHookHandle != 0 {
		return true
	}
	h := installLowLevelHook(whMouseLL, mouseHookCallback)
	recLog("mouse hook install h=%d", h)
	if h == 0 {
		return false
	}
	mouseHookHandle = h
	return true
}

func stopMouseHook() {
	hookMu.Lock()
	h := mouseHookHandle
	mouseHookHandle = 0
	hookMu.Unlock()
	removeLowLevelHook(h)
	if h != 0 {
		recLog("mouse hook removed h=%d", h)
	}
}

// startKeyboardHook 与鼠标钩子同线程安装，用来录制键盘按键
func startKeyboardHook() bool {
	hookMu.Lock()
	defer hookMu.Unlock()
	if keyboardHookHandle != 0 {
		return true
	}
	h := installLowLevelHook(whKeyboardLL, keyboardHookCallback)
	recLog("keyboard hook install h=%d", h)
	if h == 0 {
		return false
	}
	keyboardHookHandle = h
	return true
}

func stopKeyboardHook() {
	hookMu.Lock()
	h := keyboardHookHandle
	keyboardHookHandle = 0
	hookMu.Unlock()
	removeLowLevelHook(h)
	if h != 0 {
		recLog("keyboard hook removed h=%d", h)
	}
}
