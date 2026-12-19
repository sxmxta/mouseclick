//go:build windows

package app

import (
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/energye/lcl/lcl"
)

// OCR 初始化提示窗口使用独立的原生 Win32 窗口线程：无论 OCR 从主界面线程还是脚本/后台
// 线程首次调用，提示窗口都能正常绘制进度并响应“取消”，不依赖 LCL 主消息循环重入。

const (
	ocrPromptWindowClass = "MouseclickOCRInitPrompt"
	ocrPromptWindowTitle = "OCR 模块初始化"
	ocrPromptMsgUpdate   = 0x8000 + 1 // WM_APP + 1
	ocrPromptBtnID       = 104

	ocrPromptWmClose   = 0x0010
	ocrPromptWmCommand = 0x0111
	ocrPromptWmSetFont = 0x0030

	ocrPromptPbmSetPos     = 0x0402
	ocrPromptPbmSetRange32 = 0x0406

	ocrPromptWsPopup     = 0x80000000
	ocrPromptWsCaption   = 0x00C00000
	ocrPromptWsSysMenu   = 0x00080000
	ocrPromptWsClipChild = 0x02000000
	ocrPromptWsChild     = 0x40000000
	ocrPromptWsVisible   = 0x10000000
	ocrPromptWsTabStop   = 0x00010000
	ocrPromptSsNoPrefix  = 0x00000080
	ocrPromptWsExTopmost = 0x00000008
	ocrPromptWsExToolWin = 0x00000080

	ocrPromptSwHide = 0
	ocrPromptSwShow = 5

	ocrPromptSwpNoSize  = 0x0001
	ocrPromptSwpNoMove  = 0x0002
	ocrPromptSwpShowWin = 0x0040

	ocrPromptColorBtnFace   = 16 // COLOR_BTNFACE + 1
	ocrPromptIdcArrow       = 32512
	ocrPromptDefaultGuiFont = 17
	ocrPromptIccProgress    = 0x00000020
)

type ocrPromptWndClassEx struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type ocrPromptInitCommonControlsEx struct {
	dwSize uint32
	dwICC  uint32
}

type ocrPromptPoint struct {
	x, y int32
}

type ocrPromptMSG struct {
	hwnd     uintptr
	message  uint32
	wParam   uintptr
	lParam   uintptr
	time     uint32
	pt       ocrPromptPoint
	lPrivate uint32
}

type ocrPromptSnapshot struct {
	running   bool
	succeeded bool
	failed    bool
	canceled  bool
	percent   int
	title     string
	detail    string
	errorMsg  string
}

var (
	ocrPromptWndProc = syscall.NewCallback(ocrPromptWindowProc)
	ocrPromptClass   = func() *uint16 {
		p, _ := syscall.UTF16PtrFromString(ocrPromptWindowClass)
		return p
	}()

	ocrPromptUser32   = syscall.NewLazyDLL("user32.dll")
	ocrPromptGdi32    = syscall.NewLazyDLL("gdi32.dll")
	ocrPromptKernel32 = syscall.NewLazyDLL("kernel32.dll")
	ocrPromptComctl32 = syscall.NewLazyDLL("comctl32.dll")

	ocrProcRegisterClassExW    = ocrPromptUser32.NewProc("RegisterClassExW")
	ocrProcCreateWindowExW     = ocrPromptUser32.NewProc("CreateWindowExW")
	ocrProcDefWindowProcW      = ocrPromptUser32.NewProc("DefWindowProcW")
	ocrProcShowWindow          = ocrPromptUser32.NewProc("ShowWindow")
	ocrProcSetWindowTextW      = ocrPromptUser32.NewProc("SetWindowTextW")
	ocrProcSendMessageW        = ocrPromptUser32.NewProc("SendMessageW")
	ocrProcPostMessageW        = ocrPromptUser32.NewProc("PostMessageW")
	ocrProcGetMessageW         = ocrPromptUser32.NewProc("GetMessageW")
	ocrProcTranslateMessage    = ocrPromptUser32.NewProc("TranslateMessage")
	ocrProcDispatchMessageW    = ocrPromptUser32.NewProc("DispatchMessageW")
	ocrProcEnableWindow        = ocrPromptUser32.NewProc("EnableWindow")
	ocrProcSetWindowPos        = ocrPromptUser32.NewProc("SetWindowPos")
	ocrProcSetForegroundWindow = ocrPromptUser32.NewProc("SetForegroundWindow")
	ocrProcLoadCursorW         = ocrPromptUser32.NewProc("LoadCursorW")
	ocrProcGetSystemMetrics    = ocrPromptUser32.NewProc("GetSystemMetrics")
	ocrProcGetStockObject      = ocrPromptGdi32.NewProc("GetStockObject")
	ocrProcGetModuleHandleW    = ocrPromptKernel32.NewProc("GetModuleHandleW")
	ocrProcInitCommonControls  = ocrPromptComctl32.NewProc("InitCommonControlsEx")

	ocrPromptCommonOnce sync.Once
	ocrPromptClassOnce  sync.Once

	ocrPromptMu                  sync.Mutex
	ocrPromptHWND                uintptr
	ocrPromptThreadStarting      bool
	ocrPromptState               ocrPromptSnapshot
	ocrPromptCancelRequestedFlag int32

	// 以下控件句柄和可见状态只由窗口线程读写。
	ocrPromptStageHwnd    uintptr
	ocrPromptDetailHwnd   uintptr
	ocrPromptProgressHwnd uintptr
	ocrPromptCloseHwnd    uintptr
	ocrPromptWinVisible   bool
)

// ocrPromptAvailable 仅在 LCL 应用已经进入图形界面运行后启用提示窗口；
// 单元/集成测试直接调用 OCR 接口时不会弹出窗口。
func ocrPromptAvailable() bool {
	return lcl.Application != nil && lcl.Application.Initialed()
}

func ocrPromptEnsureWindow() uintptr {
	ocrPromptMu.Lock()
	if ocrPromptHWND != 0 {
		hwnd := ocrPromptHWND
		ocrPromptMu.Unlock()
		return hwnd
	}
	if ocrPromptThreadStarting {
		ocrPromptMu.Unlock()
		return 0
	}
	ocrPromptThreadStarting = true
	ocrPromptMu.Unlock()

	ready := make(chan uintptr, 1)
	go ocrPromptThreadMain(ready)
	hwnd := <-ready

	ocrPromptMu.Lock()
	ocrPromptThreadStarting = false
	ocrPromptHWND = hwnd
	ocrPromptMu.Unlock()
	return hwnd
}

func ocrPromptThreadMain(ready chan<- uintptr) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hwnd := ocrPromptCreateWindow()
	ready <- hwnd
	if hwnd == 0 {
		return
	}
	var msg ocrPromptMSG
	for {
		r, _, _ := ocrProcGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		ocrProcTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		ocrProcDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
	ocrPromptMu.Lock()
	if ocrPromptHWND == hwnd {
		ocrPromptHWND = 0
	}
	ocrPromptMu.Unlock()
	ocrPromptWinVisible = false
}

func ocrPromptCreateWindow() uintptr {
	ocrPromptCommonOnce.Do(func() {
		icc := ocrPromptInitCommonControlsEx{dwSize: uint32(unsafe.Sizeof(ocrPromptInitCommonControlsEx{})), dwICC: ocrPromptIccProgress}
		ocrProcInitCommonControls.Call(uintptr(unsafe.Pointer(&icc)))
		runtime.KeepAlive(&icc)
	})
	ocrPromptClassOnce.Do(func() {
		hInst, _, _ := ocrProcGetModuleHandleW.Call(0)
		cursor, _, _ := ocrProcLoadCursorW.Call(0, ocrPromptIdcArrow)
		wc := ocrPromptWndClassEx{
			cbSize:        uint32(unsafe.Sizeof(ocrPromptWndClassEx{})),
			lpfnWndProc:   ocrPromptWndProc,
			hInstance:     hInst,
			hCursor:       cursor,
			hbrBackground: ocrPromptColorBtnFace,
			lpszClassName: ocrPromptClass,
		}
		ocrProcRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		runtime.KeepAlive(&wc)
	})

	hInst, _, _ := ocrProcGetModuleHandleW.Call(0)
	titlePtr, err := syscall.UTF16PtrFromString(ocrPromptWindowTitle)
	if err != nil {
		return 0
	}
	const w, h = int32(480), int32(272)
	sw, _, _ := ocrProcGetSystemMetrics.Call(0)
	sh, _, _ := ocrProcGetSystemMetrics.Call(1)
	x := (int32(sw) - w) / 2
	y := (int32(sh) - h) / 2
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}

	style := uint32(ocrPromptWsPopup | ocrPromptWsCaption | ocrPromptWsSysMenu | ocrPromptWsClipChild)
	exStyle := uint32(ocrPromptWsExTopmost | ocrPromptWsExToolWin)
	hwnd, _, _ := ocrProcCreateWindowExW.Call(
		uintptr(exStyle),
		uintptr(unsafe.Pointer(ocrPromptClass)),
		uintptr(unsafe.Pointer(titlePtr)),
		uintptr(style),
		uintptr(x), uintptr(y), uintptr(w), uintptr(h),
		0, 0, hInst, 0,
	)
	runtime.KeepAlive(titlePtr)
	runtime.KeepAlive(ocrPromptClass)
	if hwnd == 0 {
		return 0
	}

	createChild := func(style uint32, class, text string, cx, cy, cw, ch int32, id uintptr) uintptr {
		clsPtr, _ := syscall.UTF16PtrFromString(class)
		textPtr, _ := syscall.UTF16PtrFromString(text)
		child, _, _ := ocrProcCreateWindowExW.Call(
			0,
			uintptr(unsafe.Pointer(clsPtr)),
			uintptr(unsafe.Pointer(textPtr)),
			uintptr(style),
			uintptr(cx), uintptr(cy), uintptr(cw), uintptr(ch),
			hwnd, id, hInst, 0,
		)
		runtime.KeepAlive(clsPtr)
		runtime.KeepAlive(textPtr)
		return child
	}

	font, _, _ := ocrProcGetStockObject.Call(ocrPromptDefaultGuiFont)
	stage := createChild(ocrPromptWsChild|ocrPromptWsVisible|ocrPromptSsNoPrefix, "STATIC",
		"正在初始化 OCR 模块…", 16, 14, 432, 28, 101)
	detail := createChild(ocrPromptWsChild|ocrPromptWsVisible|ocrPromptSsNoPrefix, "STATIC",
		"首次使用需要释放本地模型与运行库，请稍候…", 16, 44, 432, 90, 102)
	progress := createChild(ocrPromptWsChild|ocrPromptWsVisible, "msctls_progress32",
		"", 16, 146, 432, 20, 103)
	button := createChild(ocrPromptWsChild|ocrPromptWsVisible|ocrPromptWsTabStop, "BUTTON",
		"取消", 352, 184, 96, 28, ocrPromptBtnID)

	for _, ctrl := range []uintptr{stage, detail, progress, button} {
		if ctrl != 0 {
			ocrProcSendMessageW.Call(ctrl, ocrPromptWmSetFont, font, 1)
		}
	}
	if progress != 0 {
		ocrPromptSendMessage(progress, ocrPromptPbmSetRange32, 0, 100)
		ocrPromptSendMessage(progress, ocrPromptPbmSetPos, 2, 0)
	}
	ocrPromptStageHwnd = stage
	ocrPromptDetailHwnd = detail
	ocrPromptProgressHwnd = progress
	ocrPromptCloseHwnd = button
	return hwnd
}

func ocrPromptSendMessage(hwnd, msg, wParam, lParam uintptr) uintptr {
	if hwnd == 0 {
		return 0
	}
	r, _, _ := ocrProcSendMessageW.Call(hwnd, msg, wParam, lParam)
	return r
}

func ocrPromptSetText(hwnd uintptr, text string) {
	if hwnd == 0 {
		return
	}
	p, err := syscall.UTF16PtrFromString(text)
	if err != nil {
		return
	}
	ocrProcSetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(p)))
	runtime.KeepAlive(p)
}

func ocrPromptEnable(hwnd uintptr, enabled bool) {
	if hwnd == 0 {
		return
	}
	v := uintptr(0)
	if enabled {
		v = 1
	}
	ocrProcEnableWindow.Call(hwnd, v)
}

func ocrPromptShow(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	ocrProcSetWindowPos.Call(hwnd, ^uintptr(0) /*HWND_TOPMOST*/, 0, 0, 0, 0,
		uintptr(ocrPromptSwpNoSize|ocrPromptSwpNoMove|ocrPromptSwpShowWin))
	ocrProcShowWindow.Call(hwnd, ocrPromptSwShow)
	ocrProcSetForegroundWindow.Call(hwnd)
	ocrPromptWinVisible = true
}

func ocrPromptHide(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	ocrProcShowWindow.Call(hwnd, ocrPromptSwHide)
	ocrPromptWinVisible = false
}

func ocrPromptApplyOnUI(hwnd uintptr) {
	ocrPromptMu.Lock()
	st := ocrPromptState
	ocrPromptMu.Unlock()

	switch {
	case st.canceled || st.succeeded:
		if ocrPromptWinVisible {
			ocrPromptHide(hwnd)
		}
	case st.failed:
		if !ocrPromptWinVisible {
			ocrPromptShow(hwnd)
		}
		ocrPromptSetText(ocrPromptStageHwnd, "OCR 模块初始化失败")
		detail := st.errorMsg
		if detail == "" {
			detail = "初始化失败"
		}
		ocrPromptSetText(ocrPromptDetailHwnd, detail)
		ocrPromptSetText(ocrPromptCloseHwnd, "关闭")
		ocrPromptEnable(ocrPromptCloseHwnd, true)
	default:
		if !ocrPromptWinVisible {
			ocrPromptShow(hwnd)
		}
		title := st.title
		if title == "" {
			title = "正在初始化 OCR 模块…"
		}
		ocrPromptSetText(ocrPromptStageHwnd, title)
		ocrPromptSetText(ocrPromptDetailHwnd, st.detail)
		percent := st.percent
		if percent < 0 {
			percent = 0
		} else if percent > 100 {
			percent = 100
		}
		ocrPromptSendMessage(ocrPromptProgressHwnd, ocrPromptPbmSetPos, uintptr(percent), 0)
		if atomic.LoadInt32(&ocrPromptCancelRequestedFlag) != 0 {
			ocrPromptSetText(ocrPromptCloseHwnd, "正在取消…")
			ocrPromptEnable(ocrPromptCloseHwnd, false)
		} else {
			ocrPromptSetText(ocrPromptCloseHwnd, "取消")
			ocrPromptEnable(ocrPromptCloseHwnd, true)
		}
	}
}

func ocrPromptOnCancelOrClose(hwnd uintptr) {
	ocrPromptMu.Lock()
	st := ocrPromptState
	ocrPromptMu.Unlock()
	if st.running {
		atomic.StoreInt32(&ocrPromptCancelRequestedFlag, 1)
		ocrPromptSetText(ocrPromptCloseHwnd, "正在取消…")
		ocrPromptEnable(ocrPromptCloseHwnd, false)
		return
	}
	if ocrPromptWinVisible {
		ocrPromptHide(hwnd)
	}
}

func ocrPromptWindowProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	switch msg {
	case ocrPromptMsgUpdate:
		ocrPromptApplyOnUI(hwnd)
		return 0
	case ocrPromptWmCommand:
		if uint32(wParam&0xFFFF) == ocrPromptBtnID {
			ocrPromptOnCancelOrClose(hwnd)
			return 0
		}
	case ocrPromptWmClose:
		ocrPromptOnCancelOrClose(hwnd)
		return 0
	}
	r, _, _ := ocrProcDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return r
}

func ocrPromptPostUpdate(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	ocrProcPostMessageW.Call(hwnd, ocrPromptMsgUpdate, 0, 0)
}

func ocrPromptBegin() {
	hwnd := ocrPromptEnsureWindow()
	if hwnd == 0 {
		return
	}
	atomic.StoreInt32(&ocrPromptCancelRequestedFlag, 0)
	ocrPromptMu.Lock()
	ocrPromptState = ocrPromptSnapshot{
		running: true,
		percent: 2,
		title:   "正在初始化 OCR 模块…",
		detail:  "首次使用需要释放本地模型与运行库，请稍候…",
	}
	ocrPromptMu.Unlock()
	ocrPromptPostUpdate(hwnd)
}

func ocrPromptUpdate(percent int, title, detail string) {
	if percent < 0 {
		percent = 0
	} else if percent > 100 {
		percent = 100
	}
	ocrPromptMu.Lock()
	st := ocrPromptState
	st.running = true
	st.succeeded = false
	st.failed = false
	st.canceled = false
	st.errorMsg = ""
	st.percent = percent
	st.title = title
	st.detail = detail
	ocrPromptState = st
	hwnd := ocrPromptHWND
	ocrPromptMu.Unlock()
	ocrPromptPostUpdate(hwnd)
}

func ocrPromptSuccess() {
	ocrPromptMu.Lock()
	st := ocrPromptState
	st.running = false
	st.succeeded = true
	st.failed = false
	st.canceled = false
	st.percent = 100
	ocrPromptState = st
	hwnd := ocrPromptHWND
	ocrPromptMu.Unlock()
	ocrPromptPostUpdate(hwnd)
}

func ocrPromptCancel() {
	ocrPromptMu.Lock()
	st := ocrPromptState
	st.running = false
	st.succeeded = false
	st.failed = false
	st.canceled = true
	ocrPromptState = st
	hwnd := ocrPromptHWND
	ocrPromptMu.Unlock()
	ocrPromptPostUpdate(hwnd)
}

func ocrPromptFail(err error) {
	msg := "初始化失败"
	if err != nil {
		msg = err.Error()
	}
	ocrPromptMu.Lock()
	st := ocrPromptState
	st.running = false
	st.succeeded = false
	st.failed = true
	st.canceled = false
	st.errorMsg = msg
	ocrPromptState = st
	hwnd := ocrPromptHWND
	ocrPromptMu.Unlock()
	ocrPromptPostUpdate(hwnd)
}

func ocrPromptCancelRequested() bool {
	return atomic.LoadInt32(&ocrPromptCancelRequestedFlag) != 0
}
