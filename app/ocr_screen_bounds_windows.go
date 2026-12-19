//go:build windows

package app

// 虚拟桌面（所有显示器）的物理像素范围，用于启动前校验 OCR 区域仍在屏幕内。
const (
	smXVirtualScreen  = 76
	smYVirtualScreen  = 77
	smCVirtualScreen  = 78
	smCVirtualScreenH = 79
)

func virtualScreenBounds() ocrScreenBounds {
	metric := func(idx uintptr) int32 {
		v, _, _ := procGetSystemMetrics.Call(idx)
		return int32(v)
	}
	b := ocrScreenBounds{Left: metric(smXVirtualScreen), Top: metric(smYVirtualScreen)}
	b.Right = b.Left + metric(smCVirtualScreen)
	b.Bottom = b.Top + metric(smCVirtualScreenH)
	return b
}

// ocrPreflightTargetWindow 窗口消息模式下，OCR 条件依赖真实截图，
// 要求绑定的目标窗口仍然存在、可见并且在前台。
func ocrPreflightTargetWindow(exe string, pid uint32) string {
	hwnd, err := findProcessWindow(exe, pid)
	if err != nil {
		return "OCR 条件需要目标画面可见：" + err.Error()
	}
	if vis, _, _ := procIsWindowVisible.Call(hwnd); vis == 0 {
		return "OCR 条件需要目标窗口可见：当前绑定的窗口不可见，请恢复窗口后再开始"
	}
	if icon, _, _ := procIsIconic.Call(hwnd); icon != 0 {
		return "OCR 条件需要目标窗口可见：当前绑定的窗口已最小化，请恢复窗口后再开始"
	}
	if !foregroundIsWindow(hwnd) {
		return "窗口消息模式下 OCR 条件需要目标窗口在前台可见：请切到游戏后再按开始"
	}
	return ""
}
