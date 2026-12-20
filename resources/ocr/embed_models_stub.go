//go:build !embedocr

package ocr

// 默认构建不内嵌模型与 ONNX Runtime：首次使用 OCR 时由 app 层下载或导入到
// %LOCALAPPDATA%\mouseclick\ocr / runtime。这里保留同名变量便于统一代码路径。
var (
	DetModel           []byte
	RecModel           []byte
	Dict               []byte
	ORTRuntime         []byte
	ORTProvidersShared []byte
)
