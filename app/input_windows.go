//go:build windows

package app

import (
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/energye/lcl/pkgs/win"
)

// SendInput 鼠标事件标志（WinUser.h）
const (
	mouseEventMove       = 0x0001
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

	procWindowFromPoint = user32DLL.NewProc("WindowFromPoint")
	procScreenToClient  = user32DLL.NewProc("ScreenToClient")
	procGetCursorPos    = user32DLL.NewProc("GetCursorPos")

	procChildFromPoint   = user32DLL.NewProc("ChildWindowFromPointEx")
	procGetGUIThreadInfo = user32DLL.NewProc("GetGUIThreadInfo")
	procIsChild          = user32DLL.NewProc("IsChild")

	winmmDLL            = syscall.NewLazyDLL("winmm.dll")
	procTimeBeginPeriod = winmmDLL.NewProc("timeBeginPeriod")
	procTimeEndPeriod   = winmmDLL.NewProc("timeEndPeriod")

	timerMu     sync.Mutex
	timerRefCnt int
)

func sendMouse(flags uint32) bool {
	return sendMouseData(flags, 0)
}

// sendMouseData 注入一次鼠标事件；返回 false 表示系统拒收（如被 UIPI 拦截）
func sendMouseData(flags uint32, data uint32) bool {
	var in input
	in.typ = inputMouse
	in.mi.flags = flags
	in.mi.mouseData = data
	n, _, _ := procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	return n == 1
}

// moveMouseRelative 注入一次相对鼠标移动。它进入系统真实输入流（Raw Input /
// DirectInput 客户端才能感知“鼠标在动”），按住走位用它持续推动鼠标转向；
// SetCursorPos 只改坐标、不产生输入事件，这类客户端看不到。
func moveMouseRelative(dx, dy int32) bool {
	var in input
	in.typ = inputMouse
	in.mi.dx = dx
	in.mi.dy = dy
	in.mi.flags = mouseEventMove
	n, _, _ := procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	return n == 1
}

func mouseDown(b clickButton) bool {
	switch b {
	case btnMiddle:
		return sendMouse(mouseEventMiddleDown)
	case btnRight:
		return sendMouse(mouseEventRightDown)
	default:
		return sendMouse(mouseEventLeftDown)
	}
}

func mouseUp(b clickButton) bool {
	switch b {
	case btnMiddle:
		return sendMouse(mouseEventMiddleUp)
	case btnRight:
		return sendMouse(mouseEventRightUp)
	default:
		return sendMouse(mouseEventLeftUp)
	}
}

func setCursorPos(x, y int32) {
	win.SetCursorPos(x, y)
}

// mouseWheel 发送滚轮事件，delta 为 120 的整数倍（正数向上）
func mouseWheel(delta int32) bool {
	if delta == 0 {
		return true
	}
	return sendMouseData(mouseEventWheel, uint32(delta))
}

// ---------- 消息模式：把输入作为窗口消息发给目标窗口 ----------

const (
	wmMouseMove = 0x0200
	mkLButton   = 0x0001
	mkRButton   = 0x0002
	mkMButton   = 0x0010
	msgVKMenu   = 0x12 // Alt 组合键在消息模式下要用 WM_SYSKEYDOWN
)

var (
	msgAltHeld   atomic.Bool
	msgShiftHeld atomic.Bool
	msgCtrlHeld  atomic.Bool

	// 最近一次消息模式成功按下的目标窗口/客户区坐标：
	// 抬起时若坐标已越界/窗口消失导致解析失败，用它补发 UP，避免目标卡在按下态
	lastDownHwnd  atomic.Uintptr
	lastDownCX    atomic.Int32
	lastDownCY    atomic.Int32
	lastDownValid atomic.Bool
)

// keyMessageChar 消息模式把主键翻译成 WM_CHAR：模拟 TranslateMessage 的最小集合，
// 让编辑框这类靠字符消息输入的程序也能生效；Ctrl/Alt 组合不产生字符
func keyMessageChar(vk uint32, shift bool) (uint16, bool) {
	switch {
	case vk >= 0x41 && vk <= 0x5A: // A-Z
		c := uint16('a' + vk - 0x41)
		if shift {
			c -= 32
		}
		return c, true
	case vk >= 0x30 && vk <= 0x39: // 0-9
		if shift {
			const shifted = ")!@#$%^&*("
			return uint16(shifted[vk-0x30]), true
		}
		return uint16('0' + vk - 0x30), true
	case vk == 0x20: // 空格
		return ' ', true
	case vk == 0x08: // 退格
		return 0x08, true
	case vk == 0x0D: // 回车
		return 0x0D, true
	case vk == 0x09: // Tab
		return 0x09, true
	}
	return 0, false
}

// packPoint 把坐标压成消息的 lParam（MAKELPARAM，取低 16 位）
func packPoint(x, y int32) uintptr {
	return uintptr(uint32(uint16(x)) | uint32(uint16(y))<<16)
}

func postMouseMsg(hwnd uintptr, msg uint32, wparam uint32, x, y int32) bool {
	if hwnd == 0 {
		return false
	}
	r, _, _ := procPostMessageW.Call(hwnd, uintptr(msg), uintptr(wparam), packPoint(x, y))
	return r != 0
}

// pointInClient 屏幕坐标是否落在窗口客户区里
func pointInClient(hwnd uintptr, x, y int32) bool {
	ox, oy, ok := winClientOrigin(hwnd)
	if !ok {
		return false
	}
	cw, ch, ok := clientSize(hwnd)
	if !ok {
		return false
	}
	return x >= ox && x < ox+cw && y >= oy && y < oy+ch
}

// guiThreadInfo 对应 Win32 GUITHREADINFO，用来找目标线程的焦点窗口
type guiThreadInfo struct {
	cbSize        uint32
	flags         uint32
	hwndActive    uintptr
	hwndFocus     uintptr
	hwndCapture   uintptr
	hwndMenuOwner uintptr
	hwndMoveSize  uintptr
	hwndCaret     uintptr
	rcCaret       winRect
}

const (
	cwpSkipInvisible = 0x0001
	cwpSkipDisabled  = 0x0002
)

// callWindowFromPoint WindowFromPoint(POINT) 是 POINT 按值传参：
// amd64 下 8 字节结构放一个寄存器（x 低 32 位、y 高 32 位），386 下拆成两个 dword
func callWindowFromPoint(x, y int32) uintptr {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		p := uintptr(uint64(uint32(x)) | uint64(uint32(y))<<32)
		r, _, _ := procWindowFromPoint.Call(p)
		return r
	}
	r, _, _ := procWindowFromPoint.Call(uintptr(uint32(x)), uintptr(uint32(y)))
	return r
}

// callChildFromPoint ChildWindowFromPointEx(HWND, POINT, UINT)，POINT 同样按值传参
func callChildFromPoint(parent uintptr, x, y int32, flags uintptr) uintptr {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		p := uintptr(uint64(uint32(x)) | uint64(uint32(y))<<32)
		r, _, _ := procChildFromPoint.Call(parent, p, flags)
		return r
	}
	r, _, _ := procChildFromPoint.Call(parent, uintptr(uint32(x)), uintptr(uint32(y)), flags)
	return r
}

// deepestChildAt 从顶层窗口往下找屏幕坐标处最深的子窗口（画图的画布就是子窗口），
// 返回最终目标窗口和相对它客户区的坐标
func deepestChildAt(parent uintptr, screenX, screenY int32) (uintptr, int32, int32) {
	h := parent
	pt := winPoint{x: screenX, y: screenY}
	if r, _, _ := procScreenToClient.Call(h, uintptr(unsafe.Pointer(&pt))); r == 0 {
		return parent, 0, 0
	}
	for depth := 0; depth < 16; depth++ {
		child := callChildFromPoint(h, pt.x, pt.y, cwpSkipInvisible|cwpSkipDisabled)
		if child == 0 || child == h {
			break
		}
		cpt := winPoint{x: screenX, y: screenY}
		if r, _, _ := procScreenToClient.Call(child, uintptr(unsafe.Pointer(&cpt))); r == 0 {
			break
		}
		h = child
		pt = cpt
	}
	return h, pt.x, pt.y
}

// resolveMessageMouse 找到坐标对应的窗口并换算成客户区坐标。
// 已绑定目标时只发给绑定窗口：窗口不存在或坐标不在它客户区里直接失败，
// 绝不回退到坐标处窗口，避免把输入误发给前台/其它程序。
func resolveMessageMouse(x, y int32) (hwnd uintptr, cx, cy int32, ok bool) {
	if messageTargetBound() {
		exe, pid := messageTarget()
		h, err := findProcessWindow(exe, pid)
		if err != nil || !pointInClient(h, x, y) {
			return 0, 0, 0, false
		}
		th, tx, ty := deepestChildAt(h, x, y)
		if th == 0 {
			return 0, 0, 0, false
		}
		return th, tx, ty, true
	}
	h := callWindowFromPoint(x, y)
	if h == 0 {
		return 0, 0, 0, false
	}
	cp := winPoint{x: x, y: y}
	if r, _, _ := procScreenToClient.Call(h, uintptr(unsafe.Pointer(&cp))); r == 0 {
		return 0, 0, 0, false
	}
	return h, cp.x, cp.y, true
}

func mouseDownMsg(btn clickButton) (msg uint32, mk uint32) {
	switch btn {
	case btnMiddle:
		return wmMButtonDn, mkMButton
	case btnRight:
		return wmRButtonDn, mkRButton
	default:
		return wmLButtonDn, mkLButton
	}
}

func mouseUpMsg(btn clickButton) uint32 {
	switch btn {
	case btnMiddle:
		return wmMButtonUp
	case btnRight:
		return wmRButtonUp
	default:
		return wmLButtonUp
	}
}

// cursorPos 当前真实光标位置
func cursorPos() (x, y int32) {
	pt := winPoint{}
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	return pt.x, pt.y
}

// pointerMoveTo 光标 / 指针移到屏幕坐标（消息模式不移动真实光标，只发悬停消息）
func pointerMoveTo(x, y int32) bool {
	if inputRouteCurrent() == routeMessage {
		h, cx, cy, ok := resolveMessageMouse(x, y)
		if ok {
			return postMouseMsg(h, wmMouseMove, 0, cx, cy)
		}
		return false
	}
	setCursorPos(x, y)
	return true
}

// pointerDragMoveTo 按住某个键拖拽时的移动
func pointerDragMoveTo(btn clickButton, x, y int32) bool {
	if inputRouteCurrent() == routeMessage {
		// 拖拽期间固定发给 DOWN 的窗口（等同真实鼠标的 capture）：路径经过其它
		// 子控件时轨迹也不会断线，UP 时不会被画成一条回拉的弦
		if lastDownValid.Load() {
			h := lastDownHwnd.Load()
			pt := winPoint{x: x, y: y}
			if r, _, _ := procScreenToClient.Call(h, uintptr(unsafe.Pointer(&pt))); r == 0 {
				return false
			}
			_, mk := mouseDownMsg(btn)
			return postMouseMsg(h, wmMouseMove, mk, pt.x, pt.y)
		}
		h, cx, cy, ok := resolveMessageMouse(x, y)
		if ok {
			_, mk := mouseDownMsg(btn)
			return postMouseMsg(h, wmMouseMove, mk, cx, cy)
		}
		return false
	}
	setCursorPos(x, y)
	return true
}

func pointerDownAt(btn clickButton, x, y int32) bool {
	if inputRouteCurrent() == routeMessage {
		lastDownValid.Store(false)
		h, cx, cy, ok := resolveMessageMouse(x, y)
		if !ok {
			return false
		}
		slogf("消息点击：目标窗口类=%s，客户区(%d,%d)", windowClassName(h), cx, cy)
		postMouseMsg(h, wmMouseMove, 0, cx, cy)
		msg, mk := mouseDownMsg(btn)
		if !postMouseMsg(h, msg, mk, cx, cy) {
			return false
		}
		lastDownHwnd.Store(h)
		lastDownCX.Store(cx)
		lastDownCY.Store(cy)
		lastDownValid.Store(true)
		return true
	}
	setCursorPos(x, y)
	return mouseDown(btn)
}

func pointerUpAt(btn clickButton, x, y int32) bool {
	if inputRouteCurrent() == routeMessage {
		// 抬起优先回给 DOWN 时的窗口：拖拽跨子控件/终点越界时也只认按下窗口，
		// 保证 capture 能正确释放；但 lParam 必须是抬起点相对该窗口的客户区
		// 坐标——发按下时的旧坐标，应用会把最后一段笔画拉回起点（L 闭合成三角）
		if lastDownValid.Load() {
			h := lastDownHwnd.Load()
			cx, cy := lastDownCX.Load(), lastDownCY.Load()
			pt := winPoint{x: x, y: y}
			if r, _, _ := procScreenToClient.Call(h, uintptr(unsafe.Pointer(&pt))); r != 0 {
				cx, cy = pt.x, pt.y
			}
			if postMouseMsg(h, mouseUpMsg(btn), 0, cx, cy) {
				lastDownValid.Store(false)
				return true
			}
			// 补发也失败：保留标记，下一次 UP/后续步骤仍可再试
			slogf("消息抬起：向按下窗口补发 UP 失败 hwnd=%d", h)
			return false
		}
		h, cx, cy, ok := resolveMessageMouse(x, y)
		if !ok {
			return false
		}
		return postMouseMsg(h, mouseUpMsg(btn), 0, cx, cy)
	}
	return mouseUp(btn)
}

// pointerWheelAt 在指定位置滚轮（消息模式：WM_MOUSEWHEEL 的 lParam 是屏幕坐标）
func pointerWheelAt(x, y int32, delta int32) bool {
	if inputRouteCurrent() == routeMessage {
		h, _, _, ok := resolveMessageMouse(x, y)
		if !ok {
			return false
		}
		wparam := uint32(uint16(delta)) << 16
		r, _, _ := procPostMessageW.Call(h, uintptr(wmMouseWheel), uintptr(wparam), packPoint(x, y))
		return r != 0
	}
	setCursorPos(x, y)
	return mouseWheel(delta)
}

// messageKeyTarget 键盘消息的投递窗口：绑定窗口所在线程的焦点子窗（如编辑框），
// 拿不到焦点信息时退回绑定窗口本身。已绑定时窗口找不到直接失败（不回退前台）。
func messageKeyTarget() (uintptr, bool) {
	if messageTargetBound() {
		exe, pid := messageTarget()
		bound, err := findProcessWindow(exe, pid)
		if err != nil {
			return 0, false
		}
		if tid, _, _ := procGetWindowThreadProcID.Call(bound, 0); tid != 0 {
			var gti guiThreadInfo
			gti.cbSize = uint32(unsafe.Sizeof(gti))
			if r, _, _ := procGetGUIThreadInfo.Call(tid, uintptr(unsafe.Pointer(&gti))); r != 0 && gti.hwndFocus != 0 {
				if gti.hwndFocus == bound {
					return bound, true
				}
				if c, _, _ := procIsChild.Call(bound, gti.hwndFocus); c != 0 {
					return gti.hwndFocus, true
				}
			}
		}
		return bound, true
	}
	fg, _, _ := procGetForegroundWindow.Call()
	return fg, fg != 0
}

// postKeyMessage 把按键作为窗口消息发出去；按下主键时附带 WM_CHAR，
// 兼容靠字符消息输入的编辑框（游戏若自行处理 WM_KEYDOWN 不受影响）
func postKeyMessage(vk uint32, up bool) bool {
	if vk == msgVKMenu {
		msgAltHeld.Store(!up)
	}
	if vk == 0x10 || vk == 0xA0 || vk == 0xA1 {
		msgShiftHeld.Store(!up)
	}
	if vk == 0x11 || vk == 0xA2 || vk == 0xA3 {
		msgCtrlHeld.Store(!up)
	}
	h, ok := messageKeyTarget()
	if !ok || h == 0 {
		return false
	}
	if !up && !isModifierVK(vk) {
		slogf("按键消息：目标窗口类=%s vk=%d", windowClassName(h), vk)
	}
	sc, _, _ := procMapVirtualKeyW.Call(uintptr(vk), 0)
	lp := uintptr(1) | (sc << 16)
	if isExtendedVK(vk) {
		lp |= 1 << 24
	}
	msg := uintptr(wmKeyDown)
	if msgAltHeld.Load() && vk != msgVKMenu {
		msg = uintptr(wmSysKeyDown)
	}
	if up {
		lp |= 0xC0000000
		msg = uintptr(wmKeyUp)
		if msgAltHeld.Load() && vk != msgVKMenu {
			msg = uintptr(wmSysKeyUp)
		}
	}
	r, _, _ := procPostMessageW.Call(h, msg, uintptr(vk), lp)
	if r == 0 {
		return false
	}
	if !up && !msgCtrlHeld.Load() && !msgAltHeld.Load() {
		// WM_CHAR 只补给真正的编辑框（记事本/输入框类）；发给游戏窗口时
		// 会和 WM_KEYDOWN 构成一次按键两条消息，导致游戏里动作触发两次
		cls := windowClassName(h)
		isEdit := cls == "Edit" || strings.HasPrefix(cls, "RichEdit") || strings.HasPrefix(cls, "RICHEDIT")
		if isEdit {
			if ch, ok := keyMessageChar(vk, msgShiftHeld.Load()); ok {
				procPostMessageW.Call(h, 0x0102 /*WM_CHAR*/, uintptr(ch), 1)
			}
		}
	}
	return true
}

// sendKeyEvent 注入一次键盘按下 / 抬起。真实模式走 SendInput，
// 消息模式把 WM_KEYDOWN/UP 发给绑定窗口（或前台窗口）。
func sendKeyEvent(vk uint32, up bool) bool {
	if vk == 0 {
		return false
	}
	if inputRouteCurrent() == routeMessage {
		return postKeyMessage(vk, up)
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
	n, _, _ := procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	return n == 1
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
