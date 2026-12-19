//go:build windows

package app

import (
	"strings"
	"syscall"
)

// checkOCRDirectMLRuntime 检查指定 onnxruntime.dll 是否导出 DirectML 执行提供器。
// 注意：如果进程里已经加载了同名的 CPU 版 onnxruntime.dll，Windows 可能返回已加载模块，
// 此时调用方应避免在切换路径前使用这个检查（下载逻辑已按 ocrRuntimeLoadedPath 处理）。
func checkOCRDirectMLRuntime(path string) bool {
	path = strings.TrimSpace(path)
	if path == "" {
		return false
	}
	h, err := ocrLoadLibrary(path)
	if err != nil {
		return false
	}
	defer ocrFreeLibrary(h)
	addr, err := syscall.GetProcAddress(syscall.Handle(h), "OrtSessionOptionsAppendExecutionProvider_DML")
	return err == nil && addr != 0
}
