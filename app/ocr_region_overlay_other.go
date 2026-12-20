//go:build !windows

package app

import "fmt"

// pickRegionOverlay 在非 Windows 平台不可用；返回错误保证 Linux 下可编译。
func pickRegionOverlay(initial *ocrRegion) (ocrRegion, bool, error) {
	return pickRegionOverlayTitle(initial, "区域框选")
}

func pickRegionOverlayTitle(initial *ocrRegion, title string) (ocrRegion, bool, error) {
	return ocrRegion{}, false, fmt.Errorf("区域框选仅支持 Windows")
}

func cancelPickRegionOverlay() {}
