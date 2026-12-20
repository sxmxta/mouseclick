//go:build embedocr

// 自包含构建（-tags embedocr）：额外内嵌 PP-OCRv6 small 检测/识别模型、字典
// 和 CPU 版 ONNX Runtime。默认构建不包含这些资源，首次使用时下载或导入。
package ocr

import _ "embed"

//go:embed det.onnx
var DetModel []byte

//go:embed rec.onnx
var RecModel []byte

//go:embed ppocrv6_dict.txt
var Dict []byte

//go:embed runtime/onnxruntime.dll
var ORTRuntime []byte

//go:embed runtime/onnxruntime_providers_shared.dll
var ORTProvidersShared []byte
