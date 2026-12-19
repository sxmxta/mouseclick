//go:build windows

package app

import (
	"math/bits"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/energye/lcl/pkgs/win"
)

// 全局热键优先走低级键盘钩子（WH_KEYBOARD_LL）：
// RegisterHotKey 在独占全屏 / 使用 Raw Input 的游戏里经常收不到，而低级钩子
// 在系统把按键分发给游戏之前就能看到，所以游戏内也能启停录制、启停脚本。
// 只有钩子安装失败时才回退到 RegisterHotKey。

type hotkeyBinding struct {
	vk     uint32
	mod    uint32
	active bool
	down   bool // 该热键的按键当前是否处于按下状态，用来实现 MOD_NOREPEAT
}

var (
	hotkeyMu     sync.Mutex
	hotkeyHwnd   uintptr
	hotkeyHook   uintptr
	hotkeyStart  hotkeyBinding
	hotkeyRecord hotkeyBinding
	escDown      atomic.Bool // 物理 Esc 是否按下；用它急停，避免把回放注入的 Esc 当成急停

	hotkeyHookCallback = syscall.NewCallback(hotkeyHookProc)
)

// startHotkeyHook 在界面线程安装全局键盘钩子，返回是否成功
func startHotkeyHook(hwnd uintptr) bool {
	hotkeyMu.Lock()
	if hotkeyHook != 0 {
		hotkeyHwnd = hwnd
		hotkeyMu.Unlock()
		return true
	}
	hotkeyHwnd = hwnd
	hotkeyMu.Unlock()

	h := installLowLevelHook(whKeyboardLL, hotkeyHookCallback)
	if h == 0 {
		hotkeyMu.Lock()
		hotkeyHwnd = 0
		hotkeyMu.Unlock()
		recLog("hotkey hook install failed, fallback to RegisterHotKey")
		return false
	}
	hotkeyMu.Lock()
	hotkeyHook = h
	hotkeyMu.Unlock()
	recLog("hotkey hook installed h=%d", h)
	return true
}

func stopHotkeyHook() {
	hotkeyMu.Lock()
	h := hotkeyHook
	hotkeyHook = 0
	hotkeyHwnd = 0
	escDown.Store(false)
	hotkeyStart = hotkeyBinding{}
	hotkeyRecord = hotkeyBinding{}
	hotkeyMu.Unlock()
	removeLowLevelHook(h)
	if h != 0 {
		recLog("hotkey hook removed h=%d", h)
	}
}

// hotkeyHookInstalled 热键是否由钩子接管（否则用 RegisterHotKey 回退）
func hotkeyHookInstalled() bool {
	hotkeyMu.Lock()
	defer hotkeyMu.Unlock()
	return hotkeyHook != 0
}

// setHotkeyBinding 更新某个热键的绑定；钩子模式下不会失败
func setHotkeyBinding(id int32, vk, mod uint32) {
	hotkeyMu.Lock()
	defer hotkeyMu.Unlock()
	b := &hotkeyStart
	if id == recordHotkeyID {
		b = &hotkeyRecord
	}
	b.vk = vk
	b.mod = mod
	b.active = true
	b.down = false
}

func hotkeyHookProc(nCode, wParam, lParam uintptr) uintptr {
	swallow := false
	if int32(nCode) >= 0 && lParam != 0 {
		var ev kbdllHook
		copyHookStruct(uintptr(unsafe.Pointer(&ev)), lParam, unsafe.Sizeof(ev))
		// 注入出来的按键（例如脚本回放）不参与热键匹配，避免自己触发自己
		if ev.flags&llkhfInjected == 0 {
			swallow = handleHotkeyEvent(uint32(wParam), &ev)
		}
	}
	if swallow {
		return 1
	}
	res, _, _ := procCallNextHookEx.Call(0, nCode, wParam, lParam)
	return res
}

// handleHotkeyEvent 匹配启停 / 录制热键，返回 true 表示吞掉该按键（不再传给游戏）
func handleHotkeyEvent(msg uint32, ev *kbdllHook) bool {
	// OCR 框选遮罩激活期间（以及刚结束的短暂宽限期）：
	// 只吞掉启停 / 录制热键，避免误触开始连点；
	// Esc / Enter 等其它按键必须放行给遮罩窗口自己处理（Esc 取消、Enter 确认）。
	if ocrOverlayInputBlocked() || ocrOverlayHotkeySuppressed() {
		if ev.vkCode == vkEscape {
			if msg == wmKeyUp || msg == wmSysKeyUp {
				escDown.Store(false)
			}
			return false
		}
		hotkeyMu.Lock()
		bound, _ := matchHotkey(ev.vkCode, currentModMask())
		hotkeyMu.Unlock()
		return bound != nil
	}

	// Esc 只跟踪状态、不吞掉，让连点 / 脚本的急停仍然由物理 Esc 触发
	if ev.vkCode == vkEscape {
		switch msg {
		case wmKeyDown, wmSysKeyDown:
			escDown.Store(true)
		case wmKeyUp, wmSysKeyUp:
			escDown.Store(false)
		}
		return false
	}

	hotkeyMu.Lock()
	defer hotkeyMu.Unlock()
	if hotkeyHwnd == 0 {
		return false
	}

	switch msg {
	case wmKeyDown, wmSysKeyDown:
		mods := currentModMask()
		b, id := matchHotkey(ev.vkCode, mods)
		if b == nil {
			return false
		}
		if b.down { // 按住不放：只触发一次
			return true
		}
		b.down = true
		procPostMessageW.Call(hotkeyHwnd, wmHotkeyPosted, uintptr(id), 0)
		return true

	case wmKeyUp, wmSysKeyUp:
		if hotkeyStart.active && hotkeyStart.down && hotkeyStart.vk == ev.vkCode {
			hotkeyStart.down = false
			return true
		}
		if hotkeyRecord.active && hotkeyRecord.down && hotkeyRecord.vk == ev.vkCode {
			hotkeyRecord.down = false
			return true
		}
	}
	return false
}

// matchHotkey 先找修饰键完全一致的绑定；没有完全一致时，允许玩家在游戏里
// 按着 Shift / Ctrl 等额外按键去按热键——只要绑定的修饰键都按着就算命中。
func matchHotkey(vk uint32, mods uint32) (*hotkeyBinding, int32) {
	entries := hotkeyEntries()

	for _, e := range entries {
		if e.b.active && e.b.vk == vk && e.b.mod == mods {
			return e.b, e.id // 完全一致优先
		}
	}

	var best *hotkeyEntry
	for i := range entries {
		e := &entries[i]
		if !e.b.active || e.b.vk != vk || e.b.mod&mods != e.b.mod {
			continue
		}
		if best == nil || bits.OnesCount32(e.b.mod) > bits.OnesCount32(best.b.mod) {
			best = e
		}
	}
	if best == nil {
		return nil, 0
	}
	return best.b, best.id
}

type hotkeyEntry struct {
	b  *hotkeyBinding
	id int32
}

func hotkeyEntries() [2]hotkeyEntry {
	return [2]hotkeyEntry{
		{&hotkeyStart, hotkeyID},
		{&hotkeyRecord, recordHotkeyID},
	}
}

// currentModMask 读取当前按下的修饰键。只认左右 Ctrl/Shift/Alt 和 Win 键。
func currentModMask() uint32 {
	var m uint32
	if asyncKeyDown(vkControl) || asyncKeyDown(vkLControl) || asyncKeyDown(vkRControl) {
		m |= modControl
	}
	if asyncKeyDown(vkShift) || asyncKeyDown(vkLShift) || asyncKeyDown(vkRShift) {
		m |= modShift
	}
	if asyncKeyDown(vkMenu) || asyncKeyDown(vkLMenu) || asyncKeyDown(vkRMenu) {
		m |= modAlt
	}
	if asyncKeyDown(vkLWin) || asyncKeyDown(vkRWin) {
		m |= modWin
	}
	return m
}

func asyncKeyDown(vk uint32) bool {
	r, _, _ := procGetAsyncKeyState.Call(uintptr(vk))
	return uint16(r)&0x8000 != 0
}

// hookEscPressed 热键钩子接管时，返回物理 Esc 状态；第二个返回值表示钩子是否可用。
// 这样脚本回放注入的 Esc 不会触发急停，物理 Esc 仍然能在游戏里急停。
func hookEscPressed() (bool, bool) {
	hotkeyMu.Lock()
	on := hotkeyHook != 0
	hotkeyMu.Unlock()
	if !on {
		return false, false
	}
	return escDown.Load(), true
}

// ---------- 回退：RegisterHotKey ----------

func registerHotKey(hwnd uintptr, id int32, vk, mod uint32) bool {
	return win.RegisterHotKey(hwnd, id, mod|modNoRepeat, vk)
}

func unregisterHotKey(hwnd uintptr, id int32) {
	win.UnregisterHotKey(hwnd, id)
}
