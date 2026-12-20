//go:build windows

package app

import (
	"fmt"
	"image"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"
)

// ── 类 QQ 截图的置顶框选遮罩（独立 Win32 线程 + 分层窗口 + 自绘像素） ──
//
// 设计要点：
//   - 覆盖整个虚拟桌面（含多显示器、负坐标），线程启用 Per-Monitor V2 DPI 感知；
//   - 使用 UpdateLayeredWindow 的逐像素 alpha：选区外半透明暗色，选区内近乎透明；
//   - 选区内 alpha 仍大于 0，保证浏览器命中测试仍在遮罩窗口上，可拖动/缩放；
//   - 背景/边框/8 个手柄/坐标尺寸/提示全部自绘，不依赖 GDI 字体或外部图片。

const (
	ocrOvWmDestroy     = 0x0002
	ocrOvWmClose       = 0x0010
	ocrOvWmSetCursor   = 0x0020
	ocrOvWmKeyDown     = 0x0100
	ocrOvWmMouseMove   = 0x0200
	ocrOvWmLButtonDown = 0x0201
	ocrOvWmLButtonUp   = 0x0202
	ocrOvWmLButtonDbl  = 0x0203
	ocrOvWmRButtonDown = 0x0204
	ocrOvWmCaptureChg  = 0x0215

	ocrOvWsPopup   = 0x80000000
	ocrOvWsVisible = 0x10000000

	ocrOvWsExTopmost = 0x00000008
	ocrOvWsExToolWin = 0x00000080
	ocrOvWsExLayered = 0x00080000

	ocrOvCsVRedraw  = 0x00000001
	ocrOvCsHRedraw  = 0x00000002
	ocrOvCsDblClks  = 0x00000008
	ocrOvSwShow     = 5
	ocrOvUlwAlpha   = 0x00000002
	ocrOvAcSrcAlpha = 0x01

	ocrOvSmXVirtual  = 76
	ocrOvSmYVirtual  = 77
	ocrOvSmCVirtual  = 78
	ocrOvSmCVirtualH = 79

	ocrOvVkReturn = 0x0D
	ocrOvVkEscape = 0x1B

	ocrOvIdcArrow     = 32512
	ocrOvIdcCross     = 32515
	ocrOvIdcSizeAll   = 32646
	ocrOvIdcSizeNWSE  = 32642
	ocrOvIdcSizeNESW  = 32643
	ocrOvIdcSizeWE    = 32644
	ocrOvIdcSizeNS    = 32645
	ocrOvMinSelSize   = 4
	ocrOvHandleSize   = 9
	ocrOvHandleHalf   = 4
	ocrOvHandleHitTol = 7
	ocrOvLabelScale   = 2
)

var (
	ocrOvUser32   = syscall.NewLazyDLL("user32.dll")
	ocrOvGdi32    = syscall.NewLazyDLL("gdi32.dll")
	ocrOvKernel32 = syscall.NewLazyDLL("kernel32.dll")

	ocrOvProcRegisterClassExW      = ocrOvUser32.NewProc("RegisterClassExW")
	ocrOvProcCreateWindowExW       = ocrOvUser32.NewProc("CreateWindowExW")
	ocrOvProcDefWindowProcW        = ocrOvUser32.NewProc("DefWindowProcW")
	ocrOvProcShowWindow            = ocrOvUser32.NewProc("ShowWindow")
	ocrOvProcDestroyWindow         = ocrOvUser32.NewProc("DestroyWindow")
	ocrOvProcUpdateLayeredWindow   = ocrOvUser32.NewProc("UpdateLayeredWindow")
	ocrOvProcSetForegroundWindow   = ocrOvUser32.NewProc("SetForegroundWindow")
	ocrOvProcSetFocus              = ocrOvUser32.NewProc("SetFocus")
	ocrOvProcSetCapture            = ocrOvUser32.NewProc("SetCapture")
	ocrOvProcReleaseCapture        = ocrOvUser32.NewProc("ReleaseCapture")
	ocrOvProcLoadCursorW           = ocrOvUser32.NewProc("LoadCursorW")
	ocrOvProcSetCursor             = ocrOvUser32.NewProc("SetCursor")
	ocrOvProcGetSystemMetrics      = ocrOvUser32.NewProc("GetSystemMetrics")
	ocrOvProcGetCursorPos          = ocrOvUser32.NewProc("GetCursorPos")
	ocrOvProcGetDC                 = ocrOvUser32.NewProc("GetDC")
	ocrOvProcReleaseDC             = ocrOvUser32.NewProc("ReleaseDC")
	ocrOvProcPostQuitMessage       = ocrOvUser32.NewProc("PostQuitMessage")
	ocrOvProcGetMessageW           = ocrOvUser32.NewProc("GetMessageW")
	ocrOvProcTranslateMessage      = ocrOvUser32.NewProc("TranslateMessage")
	ocrOvProcDispatchMessageW      = ocrOvUser32.NewProc("DispatchMessageW")
	ocrOvProcSetThreadDpiCtx       = ocrOvUser32.NewProc("SetThreadDpiAwarenessContext")
	ocrOvProcSetProcessDPIAware    = ocrOvUser32.NewProc("SetProcessDPIAware")
	ocrOvProcCreateCompatibleDC    = ocrOvGdi32.NewProc("CreateCompatibleDC")
	ocrOvProcDeleteDC              = ocrOvGdi32.NewProc("DeleteDC")
	ocrOvProcCreateDIBSection      = ocrOvGdi32.NewProc("CreateDIBSection")
	ocrOvProcSelectObject          = ocrOvGdi32.NewProc("SelectObject")
	ocrOvProcDeleteObject          = ocrOvGdi32.NewProc("DeleteObject")
	ocrOvProcCreateFontW           = ocrOvGdi32.NewProc("CreateFontW")
	ocrOvProcSetTextColor          = ocrOvGdi32.NewProc("SetTextColor")
	ocrOvProcSetBkMode             = ocrOvGdi32.NewProc("SetBkMode")
	ocrOvProcTextOutW              = ocrOvGdi32.NewProc("TextOutW")
	ocrOvProcGetTextExtentPoint32W = ocrOvGdi32.NewProc("GetTextExtentPoint32W")
	ocrOvProcGetModuleHandleW      = ocrOvKernel32.NewProc("GetModuleHandleW")
	ocrOvOverlayWndProcCB          = syscall.NewCallback(ocrOverlayWindowProc)
	ocrOvOverlayClassOnce          sync.Once
	ocrOvOverlayClass              *uint16
	ocrOvOverlayCurrent            unsafe.Pointer // *ocrOverlayState，仅在遮罩线程读写
	ocrOvOverlayRunning            bool
	ocrOvOverlayRunningMu          sync.Mutex
)

type ocrOvWndClassEx struct {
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

type ocrOvBitmapInfoHeader struct {
	size          uint32
	width         int32
	height        int32
	planes        uint16
	bitCount      uint16
	compression   uint32
	sizeImage     uint32
	xPelsPerMeter int32
	yPelsPerMeter int32
	clrUsed       uint32
	clrImportant  uint32
}

type ocrOvPoint struct {
	x, y int32
}

type ocrOvSize struct {
	cx, cy int32
}

type ocrOvBlendFunction struct {
	blendOp             uint8
	blendFlags          uint8
	sourceConstantAlpha uint8
	alphaFormat         uint8
}

type ocrOvMSG struct {
	hwnd     uintptr
	message  uint32
	wParam   uintptr
	lParam   uintptr
	time     uint32
	pt       ocrOvPoint
	lPrivate uint32
}

type ocrOvDragMode int

const (
	ocrOvDragNone ocrOvDragMode = iota
	ocrOvDragNew
	ocrOvDragMove
	ocrOvDragResize
)

type ocrOvState struct {
	hwnd  uintptr
	title string

	vx, vy, vw, vh int32
	bounds         image.Rectangle

	screenDC uintptr
	memDC    uintptr
	bmp      uintptr
	oldBmp   uintptr
	pix      []byte

	sel image.Rectangle // 屏幕坐标，半开区间

	font    uintptr // 中文提示用的 GDI 字体（微软雅黑/宋体）
	oldFont uintptr

	dragMode    ocrOvDragMode
	dragHandle  int
	anchorX     int32
	anchorY     int32
	startX      int32
	startY      int32
	startSel    image.Rectangle
	cursorX     int32
	cursorY     int32
	cursorInWin bool

	dirty     image.Rectangle
	confirmed bool
	finishing bool
	updateErr bool // UpdateLayeredWindow 失败只记一次日志
}

type ocrOvOutcome struct {
	region ocrRegion
	ok     bool
	err    error
}

func ocrOverlayEnableDPI() {
	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = -4
	if err := ocrOvProcSetThreadDpiCtx.Find(); err == nil {
		ocrOvProcSetThreadDpiCtx.Call(^uintptr(3))
		return
	}
	if err := ocrOvProcSetProcessDPIAware.Find(); err == nil {
		ocrOvProcSetProcessDPIAware.Call()
	}
}

func ocrOvSystemMetric(idx uintptr) int32 {
	r, _, _ := ocrOvProcGetSystemMetrics.Call(idx)
	return int32(r)
}

// pickRegionOverlay 弹出置顶框选遮罩并阻塞等待结果。
// initial 非空且完整位于虚拟屏幕内时作为初始选框（用于重新框选）。
// 返回 ok=true 表示确认并给出屏幕坐标区域；ok=false 表示取消（Esc/右键）。
func pickRegionOverlay(initial *ocrRegion) (ocrRegion, bool, error) {
	return pickRegionOverlayTitle(initial, "OCR 区域框选")
}

// pickRegionOverlayTitle 同 pickRegionOverlay，可指定遮罩窗口标题（坐标区/校验区等）。
func pickRegionOverlayTitle(initial *ocrRegion, title string) (ocrRegion, bool, error) {
	ocrOvOverlayRunningMu.Lock()
	if ocrOvOverlayRunning {
		ocrOvOverlayRunningMu.Unlock()
		return ocrRegion{}, false, fmt.Errorf("框选遮罩已在显示中")
	}
	ocrOvOverlayRunning = true
	ocrOvOverlayRunningMu.Unlock()
	ocrOverlayBeginInputBlock()
	defer func() {
		ocrOverlayEndInputBlock()
		ocrOvOverlayRunningMu.Lock()
		ocrOvOverlayRunning = false
		ocrOvOverlayRunningMu.Unlock()
	}()

	ch := make(chan ocrOvOutcome, 1)
	go ocrOverlayThread(initial, title, ch)
	res := <-ch
	return res.region, res.ok, res.err
}

// cancelPickRegionOverlay 让正在显示的框选遮罩按“取消”关闭（退出清理用）。
func cancelPickRegionOverlay() {
	p := atomic.LoadPointer(&ocrOvOverlayCurrent)
	if p == nil {
		return
	}
	st := (*ocrOvState)(p)
	if st.hwnd != 0 {
		_, _, _ = procPostMessageW.Call(st.hwnd, ocrOvWmClose, 0, 0)
	}
}

func ocrOverlayThread(initial *ocrRegion, title string, out chan<- ocrOvOutcome) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ocrOverlayEnableDPI()

	st, err := newOCROvState(initial, title)
	if err != nil {
		out <- ocrOvOutcome{err: err}
		return
	}
	hwnd, err := ocrOvCreateWindow(st)
	if err != nil {
		st.cleanup()
		out <- ocrOvOutcome{err: err}
		return
	}
	st.hwnd = hwnd
	atomic.StorePointer(&ocrOvOverlayCurrent, unsafe.Pointer(st))
	ocrOvRender(st)
	ocrOvProcShowWindow.Call(hwnd, ocrOvSwShow)
	ocrOvProcSetForegroundWindow.Call(hwnd)
	ocrOvProcSetFocus.Call(hwnd)

	var msg ocrOvMSG
	for {
		r, _, _ := ocrOvProcGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		ocrOvProcTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		ocrOvProcDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
	atomic.StorePointer(&ocrOvOverlayCurrent, nil)
	st.cleanup()

	if st.confirmed && st.selectionValid() {
		r := st.sel
		out <- ocrOvOutcome{
			ok: true,
			region: ocrRegion{
				X: int32(r.Min.X),
				Y: int32(r.Min.Y),
				W: int32(r.Dx()),
				H: int32(r.Dy()),
			},
		}
		return
	}
	out <- ocrOvOutcome{}
}

func newOCROvState(initial *ocrRegion, title string) (*ocrOvState, error) {
	vx := ocrOvSystemMetric(ocrOvSmXVirtual)
	vy := ocrOvSystemMetric(ocrOvSmYVirtual)
	vw := ocrOvSystemMetric(ocrOvSmCVirtual)
	vh := ocrOvSystemMetric(ocrOvSmCVirtualH)
	if vw <= 0 || vh <= 0 {
		vx, vy = 0, 0
		vw, vh = ocrOvSystemMetric(0), ocrOvSystemMetric(1)
	}
	if vw <= 0 || vh <= 0 {
		vw, vh = 1280, 800
	}
	st := &ocrOvState{
		title:  title,
		vx:     vx,
		vy:     vy,
		vw:     vw,
		vh:     vh,
		bounds: image.Rect(int(vx), int(vy), int(vx+vw), int(vy+vh)),
	}
	if initial != nil && initial.W >= ocrOvMinSelSize && initial.H >= ocrOvMinSelSize {
		r := image.Rect(int(initial.X), int(initial.Y), int(initial.X+initial.W), int(initial.Y+initial.H))
		if r.Min.X >= st.bounds.Min.X && r.Min.Y >= st.bounds.Min.Y &&
			r.Max.X <= st.bounds.Max.X && r.Max.Y <= st.bounds.Max.Y {
			st.sel = r
		}
	}

	var pt ocrOvPoint
	if ok, _, _ := ocrOvProcGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); ok != 0 {
		st.cursorX, st.cursorY = pt.x, pt.y
	} else {
		st.cursorX, st.cursorY = int32(st.bounds.Min.X)+int32(st.bounds.Dx()/2), int32(st.bounds.Min.Y)+int32(st.bounds.Dy()/2)
	}

	dc, _, _ := ocrOvProcGetDC.Call(0)
	if dc == 0 {
		return nil, fmt.Errorf("框选遮罩：取不到屏幕 DC")
	}
	memDC, _, _ := ocrOvProcCreateCompatibleDC.Call(dc)
	if memDC == 0 {
		ocrOvProcReleaseDC.Call(0, dc)
		return nil, fmt.Errorf("框选遮罩：创建内存 DC 失败")
	}
	bi := ocrOvBitmapInfoHeader{
		size:        40,
		width:       vw,
		height:      -vh, // 自上而下
		planes:      1,
		bitCount:    32,
		compression: 0,
	}
	var bits unsafe.Pointer
	bmp, _, _ := ocrOvProcCreateDIBSection.Call(memDC,
		uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	runtime.KeepAlive(&bi)
	if bmp == 0 || bits == nil {
		ocrOvProcDeleteDC.Call(memDC)
		ocrOvProcReleaseDC.Call(0, dc)
		return nil, fmt.Errorf("框选遮罩：创建位图失败")
	}
	old, _, _ := ocrOvProcSelectObject.Call(memDC, bmp)
	size := int(vw) * int(vh) * 4
	pix := unsafe.Slice((*byte)(bits), size)
	for i := 3; i < len(pix); i += 4 {
		pix[i] = 96 // 选区外半透明暗色
	}
	st.screenDC = dc
	st.memDC = memDC
	st.bmp = bmp
	st.oldBmp = old
	st.pix = pix
	// 中文提示字体：GDI 直接画到 32bpp DIB，画完再把文字像素的 alpha 置为不透明。
	st.font = ocrOvCreateUIFont(16)
	if st.font != 0 {
		prev, _, _ := ocrOvProcSelectObject.Call(memDC, st.font)
		if prev != 0 && prev != ^uintptr(0) {
			st.oldFont = prev
		} else {
			ocrOvProcDeleteObject.Call(st.font)
			st.font = 0
		}
	}
	return st, nil
}

func ocrOvCreateUIFont(height int32) uintptr {
	for _, face := range []string{"Microsoft YaHei", "SimSun"} {
		p, err := syscall.UTF16PtrFromString(face)
		if err != nil {
			continue
		}
		h, _, _ := ocrOvProcCreateFontW.Call(
			uintptr(height), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 4, 0,
			uintptr(unsafe.Pointer(p)),
		)
		runtime.KeepAlive(p)
		if h != 0 {
			return h
		}
	}
	return 0
}

func (st *ocrOvState) cleanup() {
	if st == nil {
		return
	}
	st.pix = nil
	if st.memDC != 0 {
		if st.font != 0 {
			if st.oldFont != 0 {
				ocrOvProcSelectObject.Call(st.memDC, st.oldFont)
			}
			ocrOvProcDeleteObject.Call(st.font)
			st.font, st.oldFont = 0, 0
		}
		if st.oldBmp != 0 {
			ocrOvProcSelectObject.Call(st.memDC, st.oldBmp)
		}
		if st.bmp != 0 {
			ocrOvProcDeleteObject.Call(st.bmp)
		}
		ocrOvProcDeleteDC.Call(st.memDC)
		st.memDC, st.bmp, st.oldBmp = 0, 0, 0
	}
	if st.screenDC != 0 {
		ocrOvProcReleaseDC.Call(0, st.screenDC)
		st.screenDC = 0
	}
}

func ocrOvRegisterClass() error {
	ocrOvOverlayClassOnce.Do(func() {
		p, err := syscall.UTF16PtrFromString("MouseclickOCRRegionOverlay")
		if err != nil {
			return
		}
		ocrOvOverlayClass = p
		hInst, _, _ := ocrOvProcGetModuleHandleW.Call(0)
		cursor, _, _ := ocrOvProcLoadCursorW.Call(0, ocrOvIdcCross)
		wc := ocrOvWndClassEx{
			cbSize:        uint32(unsafe.Sizeof(ocrOvWndClassEx{})),
			style:         ocrOvCsVRedraw | ocrOvCsHRedraw | ocrOvCsDblClks,
			lpfnWndProc:   ocrOvOverlayWndProcCB,
			hInstance:     hInst,
			hCursor:       cursor,
			lpszClassName: ocrOvOverlayClass,
		}
		r, _, _ := ocrOvProcRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		runtime.KeepAlive(&wc)
		if r == 0 {
			// 已注册过不算失败
			_ = r
		}
	})
	if ocrOvOverlayClass == nil {
		return fmt.Errorf("框选遮罩：窗口类初始化失败")
	}
	return nil
}

func ocrOvCreateWindow(st *ocrOvState) (uintptr, error) {
	if err := ocrOvRegisterClass(); err != nil {
		return 0, err
	}
	hInst, _, _ := ocrOvProcGetModuleHandleW.Call(0)
	windowTitle := strings.TrimSpace(st.title)
	if windowTitle == "" {
		windowTitle = "区域框选"
	}
	title, err := syscall.UTF16PtrFromString(windowTitle)
	if err != nil {
		return 0, err
	}
	ex := uintptr(ocrOvWsExTopmost | ocrOvWsExToolWin | ocrOvWsExLayered)
	hwnd, _, _ := ocrOvProcCreateWindowExW.Call(
		ex,
		uintptr(unsafe.Pointer(ocrOvOverlayClass)),
		uintptr(unsafe.Pointer(title)),
		uintptr(ocrOvWsPopup),
		uintptr(st.vx), uintptr(st.vy), uintptr(st.vw), uintptr(st.vh),
		0, 0, hInst, 0,
	)
	runtime.KeepAlive(title)
	runtime.KeepAlive(ocrOvOverlayClass)
	if hwnd == 0 {
		return 0, fmt.Errorf("框选遮罩：创建窗口失败")
	}
	return hwnd, nil
}

func ocrOverlayWindowProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	st := (*ocrOvState)(atomic.LoadPointer(&ocrOvOverlayCurrent))
	if st != nil {
		switch msg {
		case ocrOvWmSetCursor:
			var pt ocrOvPoint
			if ok, _, _ := ocrOvProcGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); ok != 0 {
				st.setCursorFor(pt.x, pt.y)
			}
			return 1
		case ocrOvWmMouseMove:
			sx, sy := st.clientToScreen(lParam)
			st.onMouseMove(sx, sy)
			return 0
		case ocrOvWmLButtonDown:
			if st.finishing {
				return 0
			}
			sx, sy := st.clientToScreen(lParam)
			ocrOvProcSetCapture.Call(hwnd)
			ocrOvProcSetFocus.Call(hwnd)
			st.onLeftDown(sx, sy)
			ocrOvRender(st)
			return 0
		case ocrOvWmLButtonDbl:
			if st.finishing {
				return 0
			}
			sx, sy := st.clientToScreen(lParam)
			if st.selectionValid() {
				st.finishConfirm(hwnd)
				return 0
			}
			ocrOvProcSetCapture.Call(hwnd)
			ocrOvProcSetFocus.Call(hwnd)
			st.onLeftDown(sx, sy)
			ocrOvRender(st)
			return 0
		case ocrOvWmLButtonUp:
			if st.finishing {
				return 0
			}
			sx, sy := st.clientToScreen(lParam)
			st.cursorX, st.cursorY = sx, sy
			if st.dragMode != ocrOvDragNone {
				st.endDrag(sx, sy)
				ocrOvProcReleaseCapture.Call()
				ocrOvRender(st)
			}
			return 0
		case ocrOvWmRButtonDown:
			st.finishCancel(hwnd)
			return 0
		case ocrOvWmKeyDown:
			switch uint32(wParam) {
			case ocrOvVkEscape:
				st.finishCancel(hwnd)
				return 0
			case ocrOvVkReturn:
				st.finishConfirm(hwnd)
				return 0
			}
			return 0
		case ocrOvWmClose:
			st.finishCancel(hwnd)
			return 0
		case ocrOvWmCaptureChg:
			if st.dragMode != ocrOvDragNone {
				st.endDrag(st.cursorX, st.cursorY)
				ocrOvRender(st)
			}
			return 0
		case ocrOvWmDestroy:
			atomic.StorePointer(&ocrOvOverlayCurrent, nil)
			ocrOvProcPostQuitMessage.Call(0)
			return 0
		}
	}
	r, _, _ := ocrOvProcDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return r
}

func (st *ocrOvState) clientToScreen(lParam uintptr) (int32, int32) {
	cx := int32(int16(uint16(lParam & 0xFFFF)))
	cy := int32(int16(uint16((lParam >> 16) & 0xFFFF)))
	return st.vx + cx, st.vy + cy
}

func (st *ocrOvState) selectionValid() bool {
	return st.sel.Dx() >= ocrOvMinSelSize && st.sel.Dy() >= ocrOvMinSelSize
}

func (st *ocrOvState) finishConfirm(hwnd uintptr) {
	if st.finishing || !st.selectionValid() {
		return
	}
	st.finishing = true
	st.confirmed = true
	st.dragMode = ocrOvDragNone
	ocrOvProcReleaseCapture.Call()
	ocrOvProcDestroyWindow.Call(hwnd)
}

func (st *ocrOvState) finishCancel(hwnd uintptr) {
	if st.finishing {
		return
	}
	st.finishing = true
	st.confirmed = false
	st.dragMode = ocrOvDragNone
	ocrOvProcReleaseCapture.Call()
	ocrOvProcDestroyWindow.Call(hwnd)
}

func ocrOvClampI32(v, lo, hi int32) int32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (st *ocrOvState) onLeftDown(sx, sy int32) {
	st.cursorX, st.cursorY = sx, sy
	if int(sx) < st.bounds.Min.X || int(sx) >= st.bounds.Max.X || int(sy) < st.bounds.Min.Y || int(sy) >= st.bounds.Max.Y {
		return
	}
	if st.selectionValid() {
		if h := st.hitHandle(sx, sy); h >= 0 {
			st.dragMode = ocrOvDragResize
			st.dragHandle = h
			st.startSel = st.sel
			st.startX, st.startY = sx, sy
			return
		}
		if int(sx) >= st.sel.Min.X && int(sx) < st.sel.Max.X && int(sy) >= st.sel.Min.Y && int(sy) < st.sel.Max.Y {
			st.dragMode = ocrOvDragMove
			st.startSel = st.sel
			st.startX, st.startY = sx, sy
			return
		}
	}
	st.dragMode = ocrOvDragNew
	st.anchorX, st.anchorY = sx, sy
	st.startX, st.startY = sx, sy
	st.sel = image.Rect(int(sx), int(sy), int(sx)+1, int(sy)+1)
}

func (st *ocrOvState) onMouseMove(sx, sy int32) {
	st.cursorX, st.cursorY = sx, sy
	st.cursorInWin = int(sx) >= st.bounds.Min.X && int(sx) < st.bounds.Max.X && int(sy) >= st.bounds.Min.Y && int(sy) < st.bounds.Max.Y
	switch st.dragMode {
	case ocrOvDragNew:
		ax := ocrOvClampI32(st.anchorX, int32(st.bounds.Min.X), int32(st.bounds.Max.X-1))
		ay := ocrOvClampI32(st.anchorY, int32(st.bounds.Min.Y), int32(st.bounds.Max.Y-1))
		cx := ocrOvClampI32(sx, int32(st.bounds.Min.X), int32(st.bounds.Max.X-1))
		cy := ocrOvClampI32(sy, int32(st.bounds.Min.Y), int32(st.bounds.Max.Y-1))
		l, r := ax, cx
		if l > r {
			l, r = r, l
		}
		t, b := ay, cy
		if t > b {
			t, b = b, t
		}
		st.sel = image.Rect(int(l), int(t), int(r)+1, int(b)+1)
		ocrOvRender(st)
	case ocrOvDragMove:
		dx := sx - st.startX
		dy := sy - st.startY
		w, h := int32(st.startSel.Dx()), int32(st.startSel.Dy())
		nl := ocrOvClampI32(int32(st.startSel.Min.X)+dx, int32(st.bounds.Min.X), int32(st.bounds.Max.X)-w)
		nt := ocrOvClampI32(int32(st.startSel.Min.Y)+dy, int32(st.bounds.Min.Y), int32(st.bounds.Max.Y)-h)
		st.sel = image.Rect(int(nl), int(nt), int(nl+w), int(nt+h))
		ocrOvRender(st)
	case ocrOvDragResize:
		st.updateResize(sx, sy)
		ocrOvRender(st)
	default:
		if !st.selectionValid() && st.cursorInWin {
			ocrOvRender(st)
		}
	}
}

func (st *ocrOvState) updateResize(sx, sy int32) {
	start := st.startSel
	if start.Dx() < ocrOvMinSelSize {
		start.Max.X = start.Min.X + ocrOvMinSelSize
	}
	if start.Dy() < ocrOvMinSelSize {
		start.Max.Y = start.Min.Y + ocrOvMinSelSize
	}
	b := st.bounds
	l, t, r, bt := start.Min.X, start.Min.Y, start.Max.X, start.Max.Y
	h := st.dragHandle
	if h == 0 || h == 6 || h == 7 { // 左边
		nl := int(ocrOvClampI32(sx, int32(b.Min.X), int32(r-ocrOvMinSelSize)))
		l = nl
	}
	if h == 2 || h == 3 || h == 4 { // 右边
		nr := int(ocrOvClampI32(sx+1, int32(l+ocrOvMinSelSize), int32(b.Max.X)))
		r = nr
	}
	if h == 0 || h == 1 || h == 2 { // 上边
		nt := int(ocrOvClampI32(sy, int32(b.Min.Y), int32(bt-ocrOvMinSelSize)))
		t = nt
	}
	if h == 4 || h == 5 || h == 6 { // 下边
		nb := int(ocrOvClampI32(sy+1, int32(t+ocrOvMinSelSize), int32(b.Max.Y)))
		bt = nb
	}
	if r < l+ocrOvMinSelSize {
		r = l + ocrOvMinSelSize
	}
	if bt < t+ocrOvMinSelSize {
		bt = t + ocrOvMinSelSize
	}
	st.sel = image.Rect(l, t, r, bt)
}

func (st *ocrOvState) endDrag(sx, sy int32) {
	st.cursorX, st.cursorY = sx, sy
	if st.dragMode == ocrOvDragNew && !st.selectionValid() {
		st.sel = image.Rectangle{}
	}
	st.dragMode = ocrOvDragNone
	st.dragHandle = 0
}

func (st *ocrOvState) handleCenters() [8][2]int32 {
	r := st.sel
	if r.Empty() {
		return [8][2]int32{}
	}
	l := int32(r.Min.X)
	t := int32(r.Min.Y)
	rr := int32(r.Max.X - 1)
	bb := int32(r.Max.Y - 1)
	mx := (l + rr) / 2
	my := (t + bb) / 2
	return [8][2]int32{
		{l, t}, {mx, t}, {rr, t}, {rr, my},
		{rr, bb}, {mx, bb}, {l, bb}, {l, my},
	}
}

func (st *ocrOvState) hitHandle(sx, sy int32) int {
	if !st.selectionValid() {
		return -1
	}
	cs := st.handleCenters()
	for i, c := range cs {
		dx := sx - c[0]
		if dx < 0 {
			dx = -dx
		}
		dy := sy - c[1]
		if dy < 0 {
			dy = -dy
		}
		if dx <= ocrOvHandleHitTol && dy <= ocrOvHandleHitTol {
			return i
		}
	}
	return -1
}

func (st *ocrOvState) cursorIDAt(sx, sy int32) uintptr {
	if st.dragMode == ocrOvDragResize {
		return ocrOvResizeCursor(st.dragHandle)
	}
	if st.selectionValid() {
		if h := st.hitHandle(sx, sy); h >= 0 {
			return ocrOvResizeCursor(h)
		}
		if int(sx) >= st.sel.Min.X && int(sx) < st.sel.Max.X && int(sy) >= st.sel.Min.Y && int(sy) < st.sel.Max.Y {
			return ocrOvIdcSizeAll
		}
	}
	return ocrOvIdcCross
}

func ocrOvResizeCursor(h int) uintptr {
	switch h {
	case 0, 4:
		return ocrOvIdcSizeNWSE
	case 2, 6:
		return ocrOvIdcSizeNESW
	case 1, 5:
		return ocrOvIdcSizeNS
	case 3, 7:
		return ocrOvIdcSizeWE
	}
	return ocrOvIdcCross
}

func (st *ocrOvState) setCursorFor(sx, sy int32) {
	id := st.cursorIDAt(sx, sy)
	h, _, _ := ocrOvProcLoadCursorW.Call(0, id)
	ocrOvProcSetCursor.Call(h)
}

// ── 像素绘制 ──

func (st *ocrOvState) setPx(sx, sy int32, b, g, r, a uint8) {
	if sx < st.vx || sx >= st.vx+st.vw || sy < st.vy || sy >= st.vy+st.vh {
		return
	}
	idx := (int(sy-st.vy)*int(st.vw) + int(sx-st.vx)) * 4
	if idx < 0 || idx+3 >= len(st.pix) {
		return
	}
	st.pix[idx] = b
	st.pix[idx+1] = g
	st.pix[idx+2] = r
	st.pix[idx+3] = a
}

func (st *ocrOvState) fillScreenRect(r image.Rectangle, b, g, rr, a uint8) {
	r = r.Intersect(st.bounds)
	if r.Empty() {
		return
	}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		row := (y-st.bounds.Min.Y)*int(st.vw)*4 + (r.Min.X-st.bounds.Min.X)*4
		for x := r.Min.X; x < r.Max.X; x++ {
			st.pix[row] = b
			st.pix[row+1] = g
			st.pix[row+2] = rr
			st.pix[row+3] = a
			row += 4
		}
	}
}

func (st *ocrOvState) fillRectClipped(r image.Rectangle, b, g, rr, a uint8) {
	r = r.Intersect(st.bounds)
	if r.Empty() {
		return
	}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			st.setPx(int32(x), int32(y), b, g, rr, a)
		}
	}
}

func (st *ocrOvState) drawBorder(r image.Rectangle, thick int, b, g, rr uint8) {
	if r.Empty() {
		return
	}
	x1, y1, x2, y2 := r.Min.X, r.Min.Y, r.Max.X-1, r.Max.Y-1
	for k := 0; k < thick; k++ {
		st.fillRectClipped(image.Rect(x1+k, y1+k, x2-k+1, y1+k+1), b, g, rr, 255)
		st.fillRectClipped(image.Rect(x1+k, y2-k, x2-k+1, y2-k+1), b, g, rr, 255)
		st.fillRectClipped(image.Rect(x1+k, y1+k, x1+k+1, y2-k+1), b, g, rr, 255)
		st.fillRectClipped(image.Rect(x2-k, y1+k, x2-k+1, y2-k+1), b, g, rr, 255)
	}
}

// 5×7 像素字体（高位在左）。
var ocrOvGlyphs = map[rune][7]uint8{
	'0': {0x0E, 0x11, 0x13, 0x15, 0x19, 0x11, 0x0E},
	'1': {0x04, 0x0C, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'2': {0x0E, 0x11, 0x01, 0x02, 0x04, 0x08, 0x1F},
	'3': {0x1E, 0x01, 0x01, 0x0E, 0x01, 0x01, 0x1E},
	'4': {0x02, 0x06, 0x0A, 0x12, 0x1F, 0x02, 0x02},
	'5': {0x1F, 0x10, 0x1E, 0x01, 0x01, 0x11, 0x0E},
	'6': {0x06, 0x08, 0x10, 0x1E, 0x11, 0x11, 0x0E},
	'7': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x08, 0x08},
	'8': {0x0E, 0x11, 0x11, 0x0E, 0x11, 0x11, 0x0E},
	'9': {0x0E, 0x11, 0x11, 0x0F, 0x01, 0x02, 0x0C},
	'A': {0x0E, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'B': {0x1E, 0x11, 0x11, 0x1E, 0x11, 0x11, 0x1E},
	'C': {0x0E, 0x11, 0x10, 0x10, 0x10, 0x11, 0x0E},
	'D': {0x1C, 0x12, 0x11, 0x11, 0x11, 0x12, 0x1C},
	'E': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x1F},
	'F': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x10},
	'G': {0x0E, 0x11, 0x10, 0x17, 0x11, 0x11, 0x0F},
	'H': {0x11, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'I': {0x0E, 0x04, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'J': {0x07, 0x02, 0x02, 0x02, 0x02, 0x12, 0x0C},
	'K': {0x11, 0x12, 0x14, 0x18, 0x14, 0x12, 0x11},
	'L': {0x10, 0x10, 0x10, 0x10, 0x10, 0x10, 0x1F},
	'M': {0x11, 0x1B, 0x15, 0x15, 0x11, 0x11, 0x11},
	'N': {0x11, 0x19, 0x15, 0x13, 0x11, 0x11, 0x11},
	'O': {0x0E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'P': {0x1E, 0x11, 0x11, 0x1E, 0x10, 0x10, 0x10},
	'Q': {0x0E, 0x11, 0x11, 0x11, 0x15, 0x12, 0x0D},
	'R': {0x1E, 0x11, 0x11, 0x1E, 0x14, 0x12, 0x11},
	'S': {0x0F, 0x10, 0x10, 0x0E, 0x01, 0x01, 0x1E},
	'T': {0x1F, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04},
	'U': {0x11, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'V': {0x11, 0x11, 0x11, 0x11, 0x11, 0x0A, 0x04},
	'W': {0x11, 0x11, 0x11, 0x15, 0x15, 0x15, 0x0A},
	'X': {0x11, 0x11, 0x0A, 0x04, 0x0A, 0x11, 0x11},
	'Y': {0x11, 0x11, 0x0A, 0x04, 0x04, 0x04, 0x04},
	'Z': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x10, 0x1F},
	':': {0x00, 0x04, 0x04, 0x00, 0x04, 0x04, 0x00},
	'-': {0x00, 0x00, 0x00, 0x1F, 0x00, 0x00, 0x00},
	'=': {0x00, 0x00, 0x1F, 0x00, 0x1F, 0x00, 0x00},
	'.': {0x00, 0x00, 0x00, 0x00, 0x00, 0x06, 0x06},
	' ': {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
}

func ocrOvNormalizeText(s string) []rune {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if r >= 'a' && r <= 'z' {
			r -= 'a' - 'A'
		}
		if _, ok := ocrOvGlyphs[r]; !ok {
			r = ' '
		}
		out = append(out, r)
	}
	return out
}

func ocrOvTextWidth(runes []rune, scale int) int {
	if len(runes) == 0 {
		return 0
	}
	return len(runes)*5*scale + (len(runes)-1)*scale
}

func (st *ocrOvState) drawText(runes []rune, x, y int, scale int, b, g, rr uint8) {
	curX := x
	for _, ch := range runes {
		glyph := ocrOvGlyphs[ch]
		for row := 0; row < 7; row++ {
			mask := glyph[row]
			for col := 0; col < 5; col++ {
				if mask&(1<<uint(4-col)) == 0 {
					continue
				}
				for sy := 0; sy < scale; sy++ {
					for sx := 0; sx < scale; sx++ {
						st.setPx(int32(curX+col*scale+sx), int32(y+row*scale+sy), b, g, rr, 255)
					}
				}
			}
		}
		curX += 6 * scale
	}
}

func ocrOvUnion(a, b image.Rectangle) image.Rectangle {
	if a.Empty() {
		return b
	}
	if b.Empty() {
		return a
	}
	return image.Rect(
		ocrMinInt(a.Min.X, b.Min.X),
		ocrMinInt(a.Min.Y, b.Min.Y),
		ocrMaxInt(a.Max.X, b.Max.X),
		ocrMaxInt(a.Max.Y, b.Max.Y),
	)
}

// drawHintBox 画坐标/尺寸信息框 + 键盘提示，返回它实际覆盖的屏幕矩形（用于下一帧擦除）。
func (st *ocrOvState) drawHintBox(lines []string) image.Rectangle {
	if st.font != 0 {
		return st.drawHintBoxGDI(lines)
	}
	scale := ocrOvLabelScale
	runesLines := make([][]rune, len(lines))
	maxW := 0
	for i, s := range lines {
		rs := ocrOvNormalizeText(s)
		runesLines[i] = rs
		if w := ocrOvTextWidth(rs, scale); w > maxW {
			maxW = w
		}
	}
	pad := 8
	lineH := 7 * scale
	lineGap := 5
	boxW := maxW + pad*2
	boxH := len(lines)*lineH + (len(lines)-1)*lineGap + pad*2
	r := st.hintBoxRect(boxW, boxH)
	// 深色底 + 蓝边
	st.fillRectClipped(r, 30, 28, 24, 248)
	st.drawBorder(r, 1, 255, 200, 60)
	for i, rs := range runesLines {
		ty := r.Min.Y + pad + i*(lineH+lineGap)
		st.drawText(rs, r.Min.X+pad, ty, scale, 255, 255, 255)
	}
	return r
}

func (st *ocrOvState) hintBoxRect(boxW, boxH int) image.Rectangle {
	var x, y int
	if st.selectionValid() {
		x = st.sel.Min.X
		y = st.sel.Min.Y - boxH - 8
		if y < st.bounds.Min.Y+4 {
			y = st.sel.Max.Y + 8
		}
		if y+boxH > st.bounds.Max.Y-4 {
			y = st.sel.Min.Y + 8
		}
	} else {
		x = int(st.cursorX) + 18
		y = int(st.cursorY) + 18
	}
	minX := st.bounds.Min.X + 4
	maxX := st.bounds.Max.X - boxW - 4
	if maxX < minX {
		maxX = minX
	}
	if x < minX {
		x = minX
	} else if x > maxX {
		x = maxX
	}
	minY := st.bounds.Min.Y + 4
	maxY := st.bounds.Max.Y - boxH - 4
	if maxY < minY {
		maxY = minY
	}
	if y < minY {
		y = minY
	} else if y > maxY {
		y = maxY
	}
	return image.Rect(x, y, x+boxW, y+boxH)
}

// drawHintBoxGDI 用系统中文画提示（回车/Esc/右键），避免自绘字体不支持汉字。
func (st *ocrOvState) drawHintBoxGDI(lines []string) image.Rectangle {
	if len(lines) == 0 {
		return image.Rectangle{}
	}
	ocrOvProcSetBkMode.Call(st.memDC, 1)             // TRANSPARENT
	ocrOvProcSetTextColor.Call(st.memDC, 0x00FFFFFF) // 白色

	utf16Lines := make([][]uint16, len(lines))
	maxW, lineH := 0, 0
	for i, s := range lines {
		u16 := syscall.StringToUTF16(s)
		utf16Lines[i] = u16
		var sz ocrOvSize
		if len(u16) > 1 {
			ocrOvProcGetTextExtentPoint32W.Call(
				st.memDC,
				uintptr(unsafe.Pointer(&u16[0])),
				uintptr(len(u16)-1),
				uintptr(unsafe.Pointer(&sz)),
			)
			runtime.KeepAlive(u16)
		}
		if int(sz.cx) > maxW {
			maxW = int(sz.cx)
		}
		if int(sz.cy) > lineH {
			lineH = int(sz.cy)
		}
	}
	if lineH <= 0 {
		lineH = 16
	}
	lineH += 4
	pad := 8
	lineGap := 3
	boxW := maxW + pad*2
	boxH := len(lines)*lineH + (len(lines)-1)*lineGap + pad*2
	r := st.hintBoxRect(boxW, boxH)
	st.fillRectClipped(r, 30, 28, 24, 248)
	for i := range utf16Lines {
		ty := r.Min.Y + pad + i*(lineH+lineGap)
		if len(utf16Lines[i]) <= 1 {
			continue
		}
		ocrOvProcTextOutW.Call(
			st.memDC,
			uintptr(r.Min.X+pad),
			uintptr(ty),
			uintptr(unsafe.Pointer(&utf16Lines[i][0])),
			uintptr(len(utf16Lines[i])-1),
		)
		runtime.KeepAlive(utf16Lines[i])
	}
	// GDI 不维护 alpha：把文字像素设为不透明，背景保持半透明。
	for yy := r.Min.Y + 1; yy < r.Max.Y-1; yy++ {
		base := (yy - st.bounds.Min.Y) * int(st.vw) * 4
		for xx := r.Min.X + 1; xx < r.Max.X-1; xx++ {
			idx := base + (xx-st.bounds.Min.X)*4
			if idx < 0 || idx+3 >= len(st.pix) {
				continue
			}
			if st.pix[idx] > 50 || st.pix[idx+1] > 50 || st.pix[idx+2] > 50 {
				st.pix[idx+3] = 255
			}
		}
	}
	st.drawBorder(r, 1, 255, 200, 60)
	return r
}

func ocrOvRender(st *ocrOvState) {
	if st == nil || st.memDC == 0 || len(st.pix) == 0 {
		return
	}
	// 1. 把上一帧画过的区域恢复成半透明暗色底
	if st.dirty.Dx() > 0 && st.dirty.Dy() > 0 {
		st.fillScreenRect(st.dirty, 0, 0, 0, 96)
	}
	newDirty := image.Rectangle{}
	addDirty := func(r image.Rectangle) { newDirty = ocrOvUnion(newDirty, r) }

	// 2. 输出坐标/尺寸文本
	var lines []string
	if st.selectionValid() {
		lines = append(lines, fmt.Sprintf("X:%d Y:%d W:%d H:%d", st.sel.Min.X, st.sel.Min.Y, st.sel.Dx(), st.sel.Dy()))
	} else {
		lines = append(lines, fmt.Sprintf("X:%d Y:%d W:0 H:0", st.cursorX, st.cursorY))
	}
	if st.font != 0 {
		lines = append(lines, "回车/双击确认  Esc/右键取消")
	} else {
		lines = append(lines, "ENTER=OK  ESC=CANCEL  RMB=CANCEL")
	}

	// 3. 选区内部近乎透明（alpha=6，保证鼠标命中仍在遮罩上）
	if st.selectionValid() {
		st.fillScreenRect(st.sel, 0, 0, 0, 6)
		addDirty(st.sel)
		// 亮蓝色 2px 边框
		st.drawBorder(st.sel, 2, 255, 210, 70)
		// 8 个手柄：白底蓝边方块
		for _, c := range st.handleCenters() {
			hr := image.Rect(
				int(c[0])-ocrOvHandleHalf, int(c[1])-ocrOvHandleHalf,
				int(c[0])+ocrOvHandleHalf+1, int(c[1])+ocrOvHandleHalf+1,
			)
			st.fillRectClipped(hr, 255, 255, 255, 255)
			st.drawBorder(hr, 1, 255, 190, 50)
			addDirty(image.Rect(hr.Min.X-1, hr.Min.Y-1, hr.Max.X+1, hr.Max.Y+1))
		}
	}

	// 4. 信息框（盖在选区和边框上方，方便看清坐标）
	labelRect := st.drawHintBox(lines)
	addDirty(labelRect)

	st.dirty = newDirty
	ocrOvUpdateLayered(st)
}

func ocrOvUpdateLayered(st *ocrOvState) {
	if st == nil || st.hwnd == 0 || st.memDC == 0 {
		return
	}
	dst := ocrOvPoint{x: st.vx, y: st.vy}
	size := ocrOvSize{cx: st.vw, cy: st.vh}
	src := ocrOvPoint{0, 0}
	blend := ocrOvBlendFunction{
		blendOp:             0,
		blendFlags:          0,
		sourceConstantAlpha: 255,
		alphaFormat:         ocrOvAcSrcAlpha,
	}
	r, _, err := ocrOvProcUpdateLayeredWindow.Call(
		st.hwnd, st.screenDC,
		uintptr(unsafe.Pointer(&dst)),
		uintptr(unsafe.Pointer(&size)),
		st.memDC,
		uintptr(unsafe.Pointer(&src)),
		0,
		uintptr(unsafe.Pointer(&blend)),
		ocrOvUlwAlpha,
	)
	if r == 0 && !st.updateErr {
		st.updateErr = true
		slogf("OCR 框选遮罩：UpdateLayeredWindow 失败（err=%d）", err)
	}
	runtime.KeepAlive(&dst)
	runtime.KeepAlive(&size)
	runtime.KeepAlive(&src)
	runtime.KeepAlive(&blend)
}
