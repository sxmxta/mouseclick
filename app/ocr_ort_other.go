//go:build !windows

package app

import "fmt"

// 非 Windows 平台没有 onnxruntime.dll 动态加载能力，保留类型与函数桩以维持跨平台编译。

type ortRuntime struct{}
type ortSession struct{}

func getORTRuntime(preferredPath, modelDir string) (*ortRuntime, error) {
	return nil, fmt.Errorf("本地 OCR 仅支持 Windows（需要 onnxruntime.dll）")
}

func ocrRuntimeLoadedPath() string {
	return ""
}

func newORTSession(rt *ortRuntime, modelPath, inputName, outputName string, threads int, useDML bool) (*ortSession, string, string, error) {
	return nil, "", "", fmt.Errorf("本地 OCR 仅支持 Windows（需要 onnxruntime.dll）")
}

func (s *ortSession) Close() error { return nil }

func runORTFloat32(s *ortSession, shape []int64, data []float32) ([]int64, []float32, error) {
	return nil, nil, fmt.Errorf("本地 OCR 仅支持 Windows（需要 onnxruntime.dll）")
}
