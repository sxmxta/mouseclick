//go:build windows

package app

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// ---------- Win32 声明 ----------

type winRect struct {
	left, top, right, bottom int32
}

type winPoint struct {
	x, y int32
}

type bitmapInfoHeader struct {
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

type bitmapInfo struct {
	header bitmapInfoHeader
	colors [3]uint32
}

const (
	processQueryLimitedInfo = 0x1000
	scrCopy                 = 0x00CC0020
	captureBlt              = 0x40000000
	dibRGBColors            = 0
	pwClientOnly            = 0x1
	pwRenderFullContent     = 0x2
)

var (
	procEnumWindows           = user32DLL.NewProc("EnumWindows")
	procGetWindowTextW        = user32DLL.NewProc("GetWindowTextW")
	procGetWindowTextLengthW  = user32DLL.NewProc("GetWindowTextLengthW")
	procIsWindowVisible       = user32DLL.NewProc("IsWindowVisible")
	procIsIconic              = user32DLL.NewProc("IsIconic")
	procSetForegroundWindow   = user32DLL.NewProc("SetForegroundWindow")
	procShowWindow            = user32DLL.NewProc("ShowWindow")
	procAttachThreadInput     = user32DLL.NewProc("AttachThreadInput")
	procGetCurrentThreadId    = kernel32Native.NewProc("GetCurrentThreadId")
	procGetWindowThreadProcID = user32DLL.NewProc("GetWindowThreadProcessId")
	procGetClassNameW         = user32DLL.NewProc("GetClassNameW")
	procGetClientRect         = user32DLL.NewProc("GetClientRect")
	procClientToScreen        = user32DLL.NewProc("ClientToScreen")
	procGetForegroundWindow   = user32DLL.NewProc("GetForegroundWindow")
	procGetDC                 = user32DLL.NewProc("GetDC")
	procReleaseDC             = user32DLL.NewProc("ReleaseDC")
	procPrintWindow           = user32DLL.NewProc("PrintWindow")

	gdi32DLL           = syscall.NewLazyDLL("gdi32.dll")
	procCreateCompatDC = gdi32DLL.NewProc("CreateCompatibleDC")
	procCreateCompatBm = gdi32DLL.NewProc("CreateCompatibleBitmap")
	procSelectObject   = gdi32DLL.NewProc("SelectObject")
	procBitBlt         = gdi32DLL.NewProc("BitBlt")
	procDeleteObject   = gdi32DLL.NewProc("DeleteObject")
	procDeleteDC       = gdi32DLL.NewProc("DeleteDC")
	procGetDIBits      = gdi32DLL.NewProc("GetDIBits")

	kernel32Native    = syscall.NewLazyDLL("kernel32.dll")
	procOpenProcess   = kernel32Native.NewProc("OpenProcess")
	procQueryFullPath = kernel32Native.NewProc("QueryFullProcessImageNameW")
	procCloseHandle   = kernel32Native.NewProc("CloseHandle")

	procSystemParams     = user32DLL.NewProc("SystemParametersInfoW")
	procGetSystemMetrics = user32DLL.NewProc("GetSystemMetrics")
)

// screenWorkHeight 屏幕可用工作区高度（去掉任务栏），用于小屏时限制脚本面板高度
func screenWorkHeight() int32 {
	var r winRect
	ok, _, _ := procSystemParams.Call(0x0030 /*SPI_GETWORKAREA*/, 0, uintptr(unsafe.Pointer(&r)), 0)
	if ok != 0 && r.bottom > r.top {
		return r.bottom - r.top
	}
	if h, _, _ := procGetSystemMetrics.Call(0 /*SM_CYSCREEN*/); h > 0 {
		return int32(h)
	}
	return 900
}

// screenWorkArea 主屏工作区（去掉任务栏），用于把辅助小窗放在可见范围
func screenWorkArea() (left, top, right, bottom int32) {
	var r winRect
	if ok, _, _ := procSystemParams.Call(0x0030 /*SPI_GETWORKAREA*/, 0, uintptr(unsafe.Pointer(&r)), 0); ok != 0 && r.right > r.left && r.bottom > r.top {
		return r.left, r.top, r.right, r.bottom
	}
	return 0, 0, 1280, 800
}

func winClientRect(hwnd uintptr) (winRect, bool) {
	var r winRect
	ok, _, _ := procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	return r, ok != 0
}

func winClientOrigin(hwnd uintptr) (int32, int32, bool) {
	pt := winPoint{}
	ok, _, _ := procClientToScreen.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
	return pt.x, pt.y, ok != 0
}

// clientSize 窗口客户区尺寸
func clientSize(hwnd uintptr) (w, h int32, ok bool) {
	r, ok := winClientRect(hwnd)
	if !ok || r.right <= 0 || r.bottom <= 0 {
		return 0, 0, false
	}
	return r.right - r.left, r.bottom - r.top, true
}

// clientToScreenPoint 客户区坐标 → 屏幕坐标
func clientToScreenPoint(hwnd uintptr, cx, cy int32) (sx, sy int32, ok bool) {
	pt := winPoint{x: cx, y: cy}
	okCall, _, _ := procClientToScreen.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
	return pt.x, pt.y, okCall != 0
}

// clientOrigin 客户区左上角的屏幕坐标
func clientOrigin(hwnd uintptr) (x, y int32, ok bool) {
	return winClientOrigin(hwnd)
}

// windowPid 窗口所属进程号
func windowPid(hwnd uintptr) uint32 {
	var pid uint32
	procGetWindowThreadProcID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	return pid
}

// foregroundIsWindow 目标窗口是否在前台；识别和自动点击前用它兜底，
// 避免游戏切走后把点击误发到别的窗口
// activateWindow 把目标窗口切到前台并给焦点。顺序：已在前台直接成功；
// 最小化先恢复；SetForegroundWindow 重试；仍不行则 AttachThreadInput 附加到
// 当前前台线程再切（绕过前台锁定限制）。成功与否以最终前台窗口为准。
func activateWindow(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	isFg := func() bool {
		fg, _, _ := procGetForegroundWindow.Call()
		return fg == hwnd
	}
	if isFg() {
		return true
	}
	if icon, _, _ := procIsIconic.Call(hwnd); icon != 0 {
		const swRestore = 9
		procShowWindow.Call(hwnd, swRestore)
	}
	for i := 0; i < 3; i++ {
		procSetForegroundWindow.Call(hwnd)
		time.Sleep(80 * time.Millisecond)
		if isFg() {
			slogf("已把目标窗口切到前台")
			return true
		}
	}
	// 前台锁定兜底：临时把本线程输入状态附加到当前前台线程
	if fg, _, _ := procGetForegroundWindow.Call(); fg != 0 {
		cur, _, _ := procGetCurrentThreadId.Call()
		fgTid, _, _ := procGetWindowThreadProcID.Call(fg, 0)
		if fgTid != 0 && fgTid != cur {
			if r, _, _ := procAttachThreadInput.Call(cur, fgTid, 1); r != 0 {
				procSetForegroundWindow.Call(hwnd)
			}
			procAttachThreadInput.Call(cur, fgTid, 0)
			if isFg() {
				slogf("已把目标窗口切到前台（附带线程输入）")
				return true
			}
		}
	}
	return false
}

func foregroundIsWindow(hwnd uintptr) bool {
	fg, _, _ := procGetForegroundWindow.Call()
	if fg == 0 || hwnd == 0 {
		return false
	}
	if fg == hwnd {
		return true
	}
	a, b := windowPid(fg), windowPid(hwnd)
	return a != 0 && a == b
}

// ---------- 按进程找游戏窗口 ----------

var (
	winEnumMu   sync.Mutex
	winEnumExe  string
	winEnumPid  uint32
	winEnumBest uintptr
	winEnumArea int64
)

// enumWindowsCallback 静态回调，避免每帧 EnumWindows 都创建新回调导致泄漏。
// 进程名实时查询不缓存：PID 会被系统复用，缓存会把已退出的游戏 PID 映射到新进程上。
var enumWindowsCallback = syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
	if vis, _, _ := procIsWindowVisible.Call(hwnd); vis == 0 {
		return 1
	}
	if icon, _, _ := procIsIconic.Call(hwnd); icon != 0 {
		return 1
	}
	if windowClassName(hwnd) == "ConsoleWindowClass" {
		return 1 // 控制台窗口也是进程的顶层窗口，不能当作游戏/主窗
	}
	var pid uint32
	procGetWindowThreadProcID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return 1
	}
	curExe := processExeName(pid)
	match := false
	pidExact := false
	if winEnumExe != "" {
		match = strings.EqualFold(curExe, winEnumExe)
		pidExact = pid == winEnumPid
	} else if winEnumPid != 0 {
		match = pid == winEnumPid
		pidExact = match
	}
	if !match {
		return 1
	}
	r, ok := winClientRect(hwnd)
	if !ok {
		return 1
	}
	area := int64(r.right-r.left) * int64(r.bottom-r.top)
	score := area
	if pidExact {
		score += 1 << 40 // 绑定时记录的 PID 还活着且 exe 一致时优先它
	}
	if score > winEnumArea {
		winEnumArea = score
		winEnumBest = hwnd
	}
	return 1
})

// processExeName 查进程的 exe 文件名（小写）；查不到（如提权进程）返回空
func processExeName(pid uint32) string {
	if pid == 0 {
		return ""
	}
	h, _, _ := procOpenProcess.Call(processQueryLimitedInfo, 0, uintptr(pid))
	if h == 0 {
		return ""
	}
	defer procCloseHandle.Call(h)
	buf := make([]uint16, 260)
	size := uint32(len(buf))
	ok, _, _ := procQueryFullPath.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if ok == 0 || size == 0 || size > uint32(len(buf)) {
		return ""
	}
	return strings.ToLower(filepath.Base(syscall.UTF16ToString(buf[:size])))
}

// findProcessWindow 找目标进程当前可见、未最小化的顶层窗口，多个时取客户区最大的
func findProcessWindow(exe string, pid uint32) (uintptr, error) {
	exe = strings.ToLower(strings.TrimSpace(exe))
	if exe == "" && pid == 0 {
		return 0, fmt.Errorf("还没绑定游戏窗口")
	}
	winEnumMu.Lock()
	defer winEnumMu.Unlock()
	winEnumExe, winEnumPid = exe, pid
	winEnumBest, winEnumArea = 0, 0
	procEnumWindows.Call(uintptr(enumWindowsCallback), 0)
	if winEnumBest == 0 {
		if exe != "" {
			return 0, fmt.Errorf("找不到进程 %s 的窗口（游戏没开或已最小化）", exe)
		}
		return 0, fmt.Errorf("找不到绑定的游戏窗口（进程可能已退出）")
	}
	return winEnumBest, nil
}

// foregroundWindowInfo 取当前前台窗口的句柄、进程和 exe 名，用于绑定游戏
func foregroundWindowInfo() (hwnd uintptr, pid uint32, exe, title string, err error) {
	hwnd, _, _ = procGetForegroundWindow.Call()
	if hwnd == 0 {
		return 0, 0, "", "", fmt.Errorf("没有前台窗口")
	}
	procGetWindowThreadProcID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return 0, 0, "", "", fmt.Errorf("取不到前台窗口进程")
	}
	if pid == uint32(os.Getpid()) {
		return 0, 0, "", "", fmt.Errorf("前台是本工具自己，请先切到游戏窗口")
	}
	title = windowText(hwnd)
	exe = processExeName(pid)
	if exe == "" && title == "" {
		return 0, 0, "", "", fmt.Errorf("读不到前台窗口信息（可能权限不足）")
	}
	return hwnd, pid, exe, title, nil
}

func windowText(hwnd uintptr) string {
	n, _, _ := procGetWindowTextLengthW.Call(hwnd)
	if n == 0 {
		return ""
	}
	buf := make([]uint16, n+2)
	procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return syscall.UTF16ToString(buf)
}

// windowClassName 窗口类名（控制台等系统窗口靠它过滤）
func windowClassName(hwnd uintptr) string {
	buf := make([]uint16, 128)
	n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}

// ---------- 抓取窗口客户区指定矩形 ----------

// captureClientRegion 用 BitBlt 从屏幕抓游戏客户区的一块；
// 全黑/全白（DirectX 表面读不到）时退回 PrintWindow 再试一次。
func captureClientRegion(hwnd uintptr, rx, ry, rw, rh int32) (*image.Gray, error) {
	if hwnd == 0 {
		return nil, fmt.Errorf("窗口句柄为空")
	}
	cr, ok := winClientRect(hwnd)
	if !ok {
		return nil, fmt.Errorf("取不到窗口客户区")
	}
	cw, ch := cr.right-cr.left, cr.bottom-cr.top
	if cw <= 0 || ch <= 0 {
		return nil, fmt.Errorf("窗口客户区为空")
	}
	if rx < 0 {
		rw += rx
		rx = 0
	}
	if ry < 0 {
		rh += ry
		ry = 0
	}
	if rx+rw > cw {
		rw = cw - rx
	}
	if ry+rh > ch {
		rh = ch - ry
	}
	if rw < 2 || rh < 2 {
		return nil, fmt.Errorf("坐标区超出游戏窗口")
	}
	ox, oy, ok := winClientOrigin(hwnd)
	if !ok {
		return nil, fmt.Errorf("取不到窗口位置")
	}

	img, err := captureScreenRect(ox+rx, oy+ry, rw, rh)
	if err == nil && notBlank(img) {
		return img, nil
	}

	if pi, perr := capturePrintWindowRect(hwnd, rx, ry, rw, rh); perr == nil && notBlank(pi) {
		return pi, nil
	}
	if err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("截图是纯色：游戏是独占全屏或窗口被遮挡，请改成窗口化并保持在前台")
}

func captureScreenRect(x, y, w, h int32) (*image.Gray, error) {
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return nil, fmt.Errorf("取不到屏幕 DC")
	}
	defer procReleaseDC.Call(0, screenDC)

	memDC, _, _ := procCreateCompatDC.Call(screenDC)
	if memDC == 0 {
		return nil, fmt.Errorf("创建截图 DC 失败")
	}
	defer procDeleteDC.Call(memDC)
	bmp, _, _ := procCreateCompatBm.Call(screenDC, uintptr(w), uintptr(h))
	if bmp == 0 {
		return nil, fmt.Errorf("创建截图位图失败")
	}
	defer procDeleteObject.Call(bmp)
	old, _, _ := procSelectObject.Call(memDC, bmp)
	defer procSelectObject.Call(memDC, old)
	ok, _, _ := procBitBlt.Call(memDC, 0, 0, uintptr(w), uintptr(h), screenDC, uintptr(x), uintptr(y), scrCopy|captureBlt)
	if ok == 0 {
		return nil, fmt.Errorf("BitBlt 截图失败")
	}
	return dibToGray(memDC, bmp, w, h)
}

func capturePrintWindowRect(hwnd uintptr, rx, ry, rw, rh int32) (*image.Gray, error) {
	cr, ok := winClientRect(hwnd)
	if !ok {
		return nil, fmt.Errorf("取不到窗口客户区")
	}
	cw, ch := cr.right, cr.bottom
	if cw < 2 || ch < 2 {
		return nil, fmt.Errorf("窗口客户区为空")
	}
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return nil, fmt.Errorf("取不到屏幕 DC")
	}
	defer procReleaseDC.Call(0, screenDC)
	memDC, _, _ := procCreateCompatDC.Call(screenDC)
	if memDC == 0 {
		return nil, fmt.Errorf("创建截图 DC 失败")
	}
	defer procDeleteDC.Call(memDC)
	bmp, _, _ := procCreateCompatBm.Call(screenDC, uintptr(cw), uintptr(ch))
	if bmp == 0 {
		return nil, fmt.Errorf("创建截图位图失败")
	}
	defer procDeleteObject.Call(bmp)
	old, _, _ := procSelectObject.Call(memDC, bmp)
	defer procSelectObject.Call(memDC, old)
	pwOK, _, _ := procPrintWindow.Call(hwnd, memDC, pwClientOnly|pwRenderFullContent)
	if pwOK == 0 {
		pwOK, _, _ = procPrintWindow.Call(hwnd, memDC, pwClientOnly)
	}
	if pwOK == 0 {
		return nil, fmt.Errorf("PrintWindow 失败")
	}
	full, err := dibToGray(memDC, bmp, cw, ch)
	if err != nil {
		return nil, err
	}
	if rx+rw > cw || ry+rh > ch {
		return nil, fmt.Errorf("坐标区超出窗口")
	}
	out := image.NewGray(image.Rect(0, 0, int(rw), int(rh)))
	for yy := int32(0); yy < rh; yy++ {
		src := full.Pix[(int(ry+yy))*full.Stride+int(rx):]
		dst := out.Pix[int(yy)*out.Stride:]
		copy(dst[:rw], src[:rw])
	}
	return out, nil
}

func dibToGray(dc, bmp uintptr, w, h int32) (*image.Gray, error) {
	buf := make([]byte, int(w)*int(h)*4)
	bi := bitmapInfo{}
	bi.header.size = uint32(unsafe.Sizeof(bi.header))
	bi.header.width = w
	bi.header.height = -h // 负高度：自上而下
	bi.header.planes = 1
	bi.header.bitCount = 32
	bi.header.compression = 0
	ok, _, _ := procGetDIBits.Call(dc, bmp, 0, uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&bi)), dibRGBColors)
	if ok == 0 {
		return nil, fmt.Errorf("读取截图像素失败")
	}
	img := image.NewGray(image.Rect(0, 0, int(w), int(h)))
	for y := 0; y < int(h); y++ {
		row := buf[y*int(w)*4:]
		dst := img.Pix[y*img.Stride:]
		for x := 0; x < int(w); x++ {
			b, g, r := row[x*4], row[x*4+1], row[x*4+2]
			dst[x] = uint8((int(r)*299 + int(g)*587 + int(b)*114) / 1000)
		}
	}
	return img, nil
}

// notBlank 纯色图判定：灰度全距很小就认为没抓到画面
func notBlank(img *image.Gray) bool {
	if img == nil || len(img.Pix) == 0 {
		return false
	}
	lo, hi := uint8(255), uint8(0)
	for _, v := range img.Pix {
		if v < lo {
			lo = v
		}
		if v > hi {
			hi = v
		}
	}
	return int(hi)-int(lo) >= 6
}
