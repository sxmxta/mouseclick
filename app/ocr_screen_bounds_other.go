//go:build !windows

package app

// 非 Windows 平台没有屏幕截图与框选遮罩；返回空范围让启动预检直接拦截。
func virtualScreenBounds() ocrScreenBounds { return ocrScreenBounds{} }

func ocrPreflightTargetWindow(exe string, pid uint32) string {
	return "OCR 停止条件仅支持 Windows"
}
