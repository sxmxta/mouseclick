// Package ocr embeds the local OCR resources (PP-OCRv6 models, dictionary and
// ONNX Runtime DLLs) under resources/ocr so mouseclick.exe is self-contained.
//
// 资源来源与版权：
//   - det.onnx / rec.onnx / ppocrv6_dict.txt：PaddlePaddle/PaddleOCR（Apache-2.0）
//   - runtime/onnxruntime*.dll：ONNX Runtime 1.22.0（MIT）
//   - runtime/msvcp140*.dll、vcruntime140*.dll：Microsoft Visual C++ 2015-2022 运行时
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

//go:embed runtime/msvcp140.dll
var MSVCP140 []byte

//go:embed runtime/msvcp140_1.dll
var MSVCP1401 []byte

//go:embed runtime/vcruntime140.dll
var VCRUNTIME140 []byte

//go:embed runtime/vcruntime140_1.dll
var VCRUNTIME1401 []byte
