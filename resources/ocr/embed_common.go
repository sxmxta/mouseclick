// Package ocr 提供可选的內嵌 OCR 资源（PP-OCRv6 模型、字典、ONNX Runtime DLL）。
//
// 默认构建只内嵌 VC++ 运行库（体积小、避免新机器缺运行库）；模型、字典和
// ONNX Runtime 由首次使用时的下载/导入流程安装到 %LOCALAPPDATA%\mouseclick\ocr。
// 需要单文件自包含分发时使用 `go build -tags embedocr`，会额外内嵌模型与运行时。
package ocr

import _ "embed"

// VC++ 2015-2022 运行时 DLL：默认构建也内嵌，保证下载/导入的运行库能直接加载。
//
//go:embed runtime/msvcp140.dll
var MSVCP140 []byte

//go:embed runtime/msvcp140_1.dll
var MSVCP1401 []byte

//go:embed runtime/vcruntime140.dll
var VCRUNTIME140 []byte

//go:embed runtime/vcruntime140_1.dll
var VCRUNTIME1401 []byte
