package app

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	ocrres "mouseclick/resources/ocr"
)

// errOCRComponentsMissing 表示默认构建没有内嵌模型/运行库，需要下载或手动导入。
var errOCRComponentsMissing = errors.New("OCR 组件未安装")

// ocrEmbeddedModelsAvailable 当前构建是否内嵌了检测/识别模型。
func ocrEmbeddedModelsAvailable() bool {
	return len(ocrEmbeddedDetBytes) > 0 && len(ocrEmbeddedRecBytes) > 0
}

// ocrEmbeddedRuntimeAvailable 当前构建是否内嵌了 ONNX Runtime。
func ocrEmbeddedRuntimeAvailable() bool {
	return len(ocrEmbeddedORTBytes) > 0
}

// PP-OCRv6 内嵌资源本体位于 resources/ocr，由 resources/ocr 包通过 go:embed 编入：
//   - det.onnx：PP-OCRv6_small_det_onnx_infer/inference.onnx（约 10 MB）
//   - rec.onnx：PP-OCRv6_small_rec_onnx_infer/inference.onnx（约 21 MB）
//   - ppocrv6_dict.txt：18708 字字典，small/medium 共用
//   - runtime/：ONNX Runtime 1.22.0（MIT）及其依赖的 VC++ 2015-2022 运行时 DLL
//
// 模型与字典来源：PaddlePaddle/PaddleOCR（Apache-2.0）。
// 字典类别布局：class 0 = CTC blank，class 1..18708 = 字典字符，class 18709 = 空格。
// tiny 模型使用另一份 6904 字字典，如需 tiny/medium 或更新模型，可在模型目录放置
// 外部 det.onnx / rec.onnx / ppocrv6_dict.txt 覆盖内嵌版本。
var (
	ocrEmbeddedDetBytes           = ocrres.DetModel
	ocrEmbeddedRecBytes           = ocrres.RecModel
	ocrEmbeddedDictBytes          = ocrres.Dict
	ocrEmbeddedORTBytes           = ocrres.ORTRuntime
	ocrEmbeddedORTProvidersBytes  = ocrres.ORTProvidersShared
	ocrEmbeddedMSVCP140Bytes      = ocrres.MSVCP140
	ocrEmbeddedMSVCP1401Bytes     = ocrres.MSVCP1401
	ocrEmbeddedVCRUNTIME140Bytes  = ocrres.VCRUNTIME140
	ocrEmbeddedVCRUNTIME1401Bytes = ocrres.VCRUNTIME1401
)

func ocrLoadEmbeddedDict() (*ocrDict, error) {
	return ocrLoadDictBytes(ocrEmbeddedDictBytes)
}

// ocrEmbeddedRuntimeFile 描述一个随 exe 内嵌、首次使用时释放的运行时 DLL。
type ocrEmbeddedRuntimeFile struct {
	Name  string
	Label string
	Data  []byte
}

var ocrEmbeddedRuntimeFiles = []ocrEmbeddedRuntimeFile{
	{Name: "msvcp140.dll", Label: "VC++ 运行时 msvcp140.dll", Data: ocrEmbeddedMSVCP140Bytes},
	{Name: "msvcp140_1.dll", Label: "VC++ 运行时 msvcp140_1.dll", Data: ocrEmbeddedMSVCP1401Bytes},
	{Name: "vcruntime140.dll", Label: "VC++ 运行时 vcruntime140.dll", Data: ocrEmbeddedVCRUNTIME140Bytes},
	{Name: "vcruntime140_1.dll", Label: "VC++ 运行时 vcruntime140_1.dll", Data: ocrEmbeddedVCRUNTIME1401Bytes},
	{Name: "onnxruntime_providers_shared.dll", Label: "ONNX Runtime providers_shared", Data: ocrEmbeddedORTProvidersBytes},
	{Name: "onnxruntime.dll", Label: "ONNX Runtime onnxruntime.dll", Data: ocrEmbeddedORTBytes},
}

var (
	ocrExtractModelMu   sync.Mutex
	ocrExtractRuntimeMu sync.Mutex

	// ocrLinkedAPI 在 init 时引用通用 OCR 入口，避免界面尚未接入时导出的 OCR 接口
	// 以及内嵌模型 / 运行时数据被 Go 链接器裁剪，保证当前 exe 就包含完整 OCR 模块。
	ocrLinkedAPI interface{}
)

func init() {
	ocrLinkedAPI = []interface{}{
		NewOCREngine,
		OCRDefaultDir,
		OCRDefaultRuntimeDir,
		DefaultOCREngine,
		CloseDefaultOCREngine,
		OCRRecognizeImage,
		OCRRecognizeLine,
		OCRRecognizeFile,
		(*OCREngine).Recognize,
		(*OCREngine).RecognizeLine,
		(*OCREngine).Close,
	}
}

// ocrEnsureModelFile 确认模型文件可用：
//   - 目标路径已有非空文件（外部模型或之前释放的缓存）时直接使用，不覆盖用户自定义模型；
//   - 显式配置的模型路径缺失时返回错误，不偷偷替换成内嵌模型；
//   - 默认模型路径缺失时，把内嵌模型原子释放到目标路径后使用。
func ocrEnsureModelFile(path string, explicit bool, embedded []byte, label string) error {
	if st, err := os.Stat(path); err == nil {
		if st.IsDir() {
			return fmt.Errorf("OCR %s路径是目录而不是文件：%s", label, path)
		}
		if st.Size() > 0 {
			return nil
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("OCR %s文件不可访问：%s（%v）", label, path, err)
	}

	if explicit {
		return fmt.Errorf("OCR %s文件不存在或不可读：%s。请检查路径，或留空对应 OCRConfig 字段使用默认 OCR 目录（也可运行 scripts/fetch-ocr.ps1 -WithModels 下载外部模型）", label, path)
	}
	if len(embedded) == 0 {
		return fmt.Errorf("%w：缺少%s（%s）。请联网下载 OCR 组件，或在 OCR 引擎设置里手动导入", errOCRComponentsMissing, label, path)
	}
	return ocrExtractEmbeddedFile(path, embedded, label)
}

// ocrExtractEmbeddedRuntime 把内嵌的 ONNX Runtime 及依赖 DLL 释放到默认运行时目录，
// 返回 onnxruntime.dll 的完整路径。已有且大小一致的文件直接复用。
func ocrExtractEmbeddedRuntime() (string, error) {
	if len(ocrEmbeddedORTBytes) == 0 {
		return "", fmt.Errorf("%w：当前构建没有内嵌 ONNX Runtime", errOCRComponentsMissing)
	}
	ocrExtractRuntimeMu.Lock()
	defer ocrExtractRuntimeMu.Unlock()

	dir := OCRDefaultRuntimeDir()
	for _, f := range ocrEmbeddedRuntimeFiles {
		if len(f.Data) == 0 {
			continue
		}
		path := filepath.Join(dir, f.Name)
		if err := ocrExtractEmbeddedFileMode(path, f.Data, f.Label, true); err != nil {
			return "", err
		}
	}
	path := filepath.Join(dir, ocrRuntimeDLLFileName)
	if st, err := os.Stat(path); err != nil || st.IsDir() || st.Size() == 0 {
		return "", fmt.Errorf("释放内嵌 ONNX Runtime 后校验失败：%s", path)
	}
	return path, nil
}

// ocrInstallEmbeddedSupportDLLs 把内嵌的 VC++ 运行库补到指定运行库目录。
// 默认构建不内嵌 ONNX Runtime，但仍内嵌这几个小 DLL，供下载/导入的运行时使用。
func ocrInstallEmbeddedSupportDLLs(dir string) error {
	support := map[string]ocrEmbeddedRuntimeFile{
		"msvcp140.dll":       {Name: "msvcp140.dll", Label: "VC++ 运行时 msvcp140.dll", Data: ocrEmbeddedMSVCP140Bytes},
		"msvcp140_1.dll":     {Name: "msvcp140_1.dll", Label: "VC++ 运行时 msvcp140_1.dll", Data: ocrEmbeddedMSVCP1401Bytes},
		"vcruntime140.dll":   {Name: "vcruntime140.dll", Label: "VC++ 运行时 vcruntime140.dll", Data: ocrEmbeddedVCRUNTIME140Bytes},
		"vcruntime140_1.dll": {Name: "vcruntime140_1.dll", Label: "VC++ 运行时 vcruntime140_1.dll", Data: ocrEmbeddedVCRUNTIME1401Bytes},
	}
	for name, f := range support {
		if len(f.Data) == 0 {
			continue
		}
		if err := ocrExtractEmbeddedFileMode(filepath.Join(dir, name), f.Data, f.Label, true); err != nil {
			return err
		}
	}
	return nil
}

// ocrExtractEmbeddedFile 将内嵌字节写入目标路径。先写同目录临时文件再原子重命名，
// 避免并发或中途失败留下半个文件；若目标已被其他进程写好则直接复用。
func ocrExtractEmbeddedFile(path string, data []byte, label string) error {
	return ocrWriteEmbeddedFile(path, data, label, false, false)
}

// ocrExtractEmbeddedFileMode 在 replaceMismatch 为 true 时用于应用自管的运行时缓存目录：
// 已有文件大小或内容与内嵌数据不一致（如残缺文件、损坏文件或旧版本文件）时会替换为新文件。
func ocrExtractEmbeddedFileMode(path string, data []byte, label string, replaceMismatch bool) error {
	return ocrWriteEmbeddedFile(path, data, label, replaceMismatch, false)
}

// ocrReplaceEmbeddedFile 强制用内嵌字节覆盖目标文件，用于修复损坏的默认模型缓存。
func ocrReplaceEmbeddedFile(path string, data []byte, label string) error {
	return ocrWriteEmbeddedFile(path, data, label, true, true)
}

// ocrRepairDefaultModelFile 在默认模型加载失败后，用内嵌模型替换内容不一致的默认缓存文件。
// 显式指定的模型路径永不覆盖；文件已与内嵌模型完全一致时不做任何修改。
func ocrRepairDefaultModelFile(path string, explicit bool, embedded []byte, label string) (bool, error) {
	if explicit || len(embedded) == 0 {
		return false, nil
	}
	if st, err := os.Stat(path); err == nil {
		if st.IsDir() {
			return false, fmt.Errorf("OCR %s路径是目录而不是文件：%s", label, path)
		}
		if st.Size() == int64(len(embedded)) && ocrFileEqualsBytes(path, embedded) {
			return false, nil
		}
	} else if !os.IsNotExist(err) {
		return false, fmt.Errorf("OCR %s文件不可访问：%s（%v）", label, path, err)
	}
	if err := ocrReplaceEmbeddedFile(path, embedded, label); err != nil {
		return false, err
	}
	return true, nil
}

// ocrFileEqualsBytes 流式比较文件内容与内存字节，避免为校验再复制整个大文件。
func ocrFileEqualsBytes(path string, data []byte) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, 64*1024)
	offset := 0
	for offset < len(data) {
		n := len(data) - offset
		if n > len(buf) {
			n = len(buf)
		}
		if _, err := io.ReadFull(f, buf[:n]); err != nil {
			return false
		}
		if !bytes.Equal(buf[:n], data[offset:offset+n]) {
			return false
		}
		offset += n
	}
	var extra [1]byte
	if n, _ := f.Read(extra[:]); n != 0 {
		return false
	}
	return true
}

func ocrWriteEmbeddedFile(path string, data []byte, label string, replaceMismatch, force bool) error {
	ocrExtractModelMu.Lock()
	defer ocrExtractModelMu.Unlock()

	if len(data) == 0 {
		return fmt.Errorf("内嵌 OCR %s数据为空，无法释放", label)
	}
	if st, err := os.Stat(path); err == nil {
		if st.IsDir() {
			return fmt.Errorf("OCR %s路径是目录而不是文件：%s", label, path)
		}
		if !force && st.Size() > 0 {
			if !replaceMismatch {
				return nil
			}
			if st.Size() == int64(len(data)) && ocrFileEqualsBytes(path, data) {
				return nil
			}
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("OCR %s文件不可访问：%s（%v）", label, path, err)
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("创建 OCR 缓存目录失败：%s（%v）", dir, err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("释放内嵌 OCR %s失败：无法在 %s 创建临时文件（%v）", label, dir, err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("释放内嵌 OCR %s失败：写入 %s 出错（%v）", label, tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("释放内嵌 OCR %s失败：关闭 %s 出错（%v）", label, tmpName, err)
	}

	// 空占位文件或需要替换/修复的旧缓存文件先移除；Windows 的重命名无法覆盖已存在文件。
	if st, err := os.Stat(path); err == nil && !st.IsDir() {
		if force || st.Size() == 0 || replaceMismatch {
			if err := os.Remove(path); err != nil {
				return fmt.Errorf("释放内嵌 OCR %s失败：无法替换 %s（%v）", label, path, err)
			}
		}
	}
	if err := os.Rename(tmpName, path); err != nil {
		// 可能有另一个进程刚完成释放，复用有效文件即可。
		if st, statErr := os.Stat(path); statErr == nil && !st.IsDir() && st.Size() > 0 {
			if !replaceMismatch && !force {
				return nil
			}
			if st.Size() == int64(len(data)) && ocrFileEqualsBytes(path, data) {
				return nil
			}
		}
		return fmt.Errorf("释放内嵌 OCR %s失败：无法写入 %s（%v）。请检查目录写权限，或设置可写的 OCRConfig.ModelDir / LOCALAPPDATA", label, path, err)
	}
	if st, err := os.Stat(path); err != nil || st.IsDir() || st.Size() != int64(len(data)) {
		return fmt.Errorf("释放内嵌 OCR %s后校验大小失败：%s", label, path)
	}
	return nil
}
