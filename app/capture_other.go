//go:build !windows

package app

import (
	"fmt"
	"image"
)

// 非 Windows 平台不提供截图与窗口查找，保留接口便于跨平台编译

func findProcessWindow(exe string, pid uint32) (uintptr, error) {
	return 0, fmt.Errorf("识图寻路仅支持 Windows")
}

func captureClientRegion(hwnd uintptr, rx, ry, rw, rh int32) (*image.Gray, error) {
	return nil, fmt.Errorf("识图寻路仅支持 Windows")
}

func captureScreenRect(x, y, w, h int32) (*image.Gray, error) {
	return nil, fmt.Errorf("识图寻路仅支持 Windows")
}

func foregroundWindowInfo() (hwnd uintptr, pid uint32, exe, title string, err error) {
	return 0, 0, "", "", fmt.Errorf("识图寻路仅支持 Windows")
}

func clientSize(hwnd uintptr) (w, h int32, ok bool) {
	return 0, 0, false
}

func clientToScreenPoint(hwnd uintptr, cx, cy int32) (sx, sy int32, ok bool) {
	return 0, 0, false
}

func clientOrigin(hwnd uintptr) (x, y int32, ok bool) {
	return 0, 0, false
}

func foregroundIsWindow(hwnd uintptr) bool { return false }

func activateWindow(hwnd uintptr) bool { return false }

func screenWorkHeight() int32 { return 900 }

func screenWorkArea() (left, top, right, bottom int32) { return 0, 0, 1280, 800 }
