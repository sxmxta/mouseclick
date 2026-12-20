package app

import (
	"archive/tar"
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// 默认构建不内嵌 OCR 模型与 ONNX Runtime：首次初始化时按需下载到默认缓存目录，
// 也支持从离线 zip 手动导入。GPU（DirectML）运行库仍按原有流程单独下载。
//
// 模型为 PaddleOCR 官方 PP-OCRv6 small（Apache-2.0），CPU 运行时来自 PyPI 的
// onnxruntime wheel；下载后按固定 SHA-256 校验，避免镜像内容被替换或中断。

const (
	ocrDetModelDownloadURL = "https://paddle-model-ecology.bj.bcebos.com/paddlex/official_inference_model/paddle3.0.0/PP-OCRv6_small_det_onnx_infer.tar"
	ocrRecModelDownloadURL = "https://paddle-model-ecology.bj.bcebos.com/paddlex/official_inference_model/paddle3.0.0/PP-OCRv6_small_rec_onnx_infer.tar"

	ocrCPURuntimeVersion       = "1.22.0"
	ocrCPUIndexPrimary         = "https://pypi.tuna.tsinghua.edu.cn/simple/onnxruntime/"
	ocrCPUIndexFallback        = "https://pypi.org/simple/onnxruntime/"
	ocrComponentMaxIndexBytes  = 32 << 20
	ocrComponentMaxDownloadLen = 120 << 20
)

var (
	ocrDetModelSHA256 = "d73e0058b7a8086bbd57f3d10b8bcd4ff95363f67e06e2762b5e814fe9c9410e"
	ocrRecModelSHA256 = "5435fd747c9e0efe15a96d0b378d5bd157e9492ed8fd80edf08f30d02fa24634"
	ocrDictSHA256     = "b5f2bfe2bdd9448429e3e82b51c789775d9b42f2403d082b00662eb77e401c5d"
)

type ocrInstallReport func(percent int, title, detail string)

// ocrLocalComponentsReady 默认目录下模型/字典/运行时是否已可用（内嵌构建也算就绪）。
func ocrLocalComponentsReady() bool {
	if ocrEmbeddedModelsAvailable() && len(ocrEmbeddedDictBytes) > 0 && ocrEmbeddedRuntimeAvailable() {
		return true
	}
	modelDir := OCRDefaultDir()
	models := ocrFileNonEmpty(filepath.Join(modelDir, ocrDetModelFileName)) &&
		ocrFileNonEmpty(filepath.Join(modelDir, ocrRecModelFileName)) &&
		(ocrFileNonEmpty(filepath.Join(modelDir, ocrDictFileName)) || len(ocrEmbeddedDictBytes) > 0)
	runtimeOK := ocrEmbeddedRuntimeAvailable() || ocrRuntimeLooksInstalled(modelDir)
	return models && runtimeOK
}

// ocrInstallMissingComponents 检查并补齐默认目录下的模型、字典与 CPU 运行时。
// 内嵌构建（-tags embedocr）或文件已存在时不联网；显式配置的路径缺失由调用方预检报错。
func ocrInstallMissingComponents(cfg *OCRConfig, detExplicit, recExplicit bool, report ocrInstallReport, canceled func() error) error {
	if cfg == nil {
		return fmt.Errorf("OCR 配置为空")
	}
	say := func(p int, title, detail string) {
		if report != nil {
			report(p, title, detail)
		}
	}
	check := func() error {
		if canceled != nil {
			return canceled()
		}
		return nil
	}
	if err := os.MkdirAll(cfg.ModelDir, 0o755); err != nil {
		return fmt.Errorf("创建 OCR 模型目录失败：%s（%v）", cfg.ModelDir, err)
	}

	if !detExplicit && !ocrFileNonEmpty(cfg.DetModel) && len(ocrEmbeddedDetBytes) == 0 {
		say(6, "正在下载检测模型…", "从 Paddle 官方源下载 PP-OCRv6 small det（约 10MB）…")
		if err := ocrDownloadModelTar(ocrDetModelDownloadURL, cfg.DetModel, ocrDetModelSHA256, "", func(p int) {
			say(6+p*16/100, "正在下载检测模型…", fmt.Sprintf("检测模型 %d%%", p))
		}); err != nil {
			return fmt.Errorf("OCR 检测模型下载失败：%v。请检查网络，或在 OCR 引擎设置里点「导入 OCR 组件…」选择离线 zip（可用 scripts/fetch-ocr.ps1 -WithModels 准备）", err)
		}
	}
	if err := check(); err != nil {
		return err
	}

	dictPath := filepath.Join(cfg.ModelDir, ocrDictFileName)
	needDict := cfg.DictPath == "" && !ocrFileNonEmpty(dictPath) && len(ocrEmbeddedDictBytes) == 0
	recMissing := !recExplicit && !ocrFileNonEmpty(cfg.RecModel) && len(ocrEmbeddedRecBytes) == 0
	if recExplicit && needDict {
		return fmt.Errorf("显式指定识别模型时，请同时提供匹配的字典（DictPath 或模型目录下的 %s）", ocrDictFileName)
	}
	if recMissing {
		say(24, "正在下载识别模型…", "从 Paddle 官方源下载 PP-OCRv6 small rec（约 21MB，含字典）…")
		dictOut := ""
		if needDict {
			dictOut = dictPath
		}
		if err := ocrDownloadModelTar(ocrRecModelDownloadURL, cfg.RecModel, ocrRecModelSHA256, dictOut, func(p int) {
			say(24+p*22/100, "正在下载识别模型…", fmt.Sprintf("识别模型 %d%%", p))
		}); err != nil {
			return fmt.Errorf("OCR 识别模型下载失败：%v。请检查网络，或在 OCR 引擎设置里点「导入 OCR 组件…」选择离线 zip", err)
		}
	} else if needDict {
		// 识别模型已存在但缺字典：临时下载 rec 模型包，只提取其中的 inference.yml 字典。
		say(24, "正在下载 OCR 字典…", "从识别模型包中提取 PP-OCRv6 字典…")
		tmp := filepath.Join(os.TempDir(), fmt.Sprintf("mouseclick-rec-dict-%d.onnx", time.Now().UnixNano()))
		defer os.Remove(tmp)
		if err := ocrDownloadModelTar(ocrRecModelDownloadURL, tmp, ocrRecModelSHA256, dictPath, func(p int) {
			say(24+p*18/100, "正在下载 OCR 字典…", "识别模型包下载中…")
		}); err != nil {
			return fmt.Errorf("OCR 字典下载失败：%v。请检查网络，或在 OCR 引擎设置里点「导入 OCR 组件…」选择离线 zip", err)
		}
	}
	if err := check(); err != nil {
		return err
	}
	if cfg.DictPath == "" && ocrFileNonEmpty(dictPath) {
		cfg.DictPath = dictPath
	}

	if ocrRuntimePreference(*cfg) == "" && !ocrEmbeddedRuntimeAvailable() && !ocrRuntimeLooksInstalled(cfg.ModelDir) {
		say(50, "正在下载 ONNX Runtime…", "从清华镜像下载 CPU 版 ONNX Runtime（约 15MB）…")
		if _, err := downloadOCRCPURuntime(func(p int, stage string) {
			say(50+p*12/100, "正在下载 ONNX Runtime…", stage)
		}); err != nil {
			return fmt.Errorf("OCR 运行库下载失败：%v。请检查网络，或在 OCR 引擎设置里点「导入 OCR 组件…」选择离线 zip", err)
		}
	}
	if err := check(); err != nil {
		return err
	}
	if ocrRuntimePreference(*cfg) == "" {
		rtDir := OCRDefaultRuntimeDir()
		if ocrFileNonEmpty(filepath.Join(rtDir, ocrRuntimeDLLFileName)) {
			if err := ocrInstallEmbeddedSupportDLLs(rtDir); err != nil {
				return err
			}
		}
	}
	return check()
}

// ocrRuntimeLooksInstalled 按 getORTRuntime 的搜索目录检查是否已有 CPU 运行时，避免重复下载。
func ocrRuntimeLooksInstalled(modelDir string) bool {
	dirs := make([]string, 0, 5)
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exe))
	}
	dirs = append(dirs, modelDir, OCRDefaultDir(), OCRDefaultRuntimeDir(), appDataDir())
	for _, d := range dirs {
		if ocrFileNonEmpty(filepath.Join(d, ocrRuntimeDLLFileName)) {
			return true
		}
	}
	return false
}

// ocrDownloadModelTar 下载 Paddle 模型 tar：解出 .onnx 并按 SHA-256 校验；
// dictOut 非空时再从包内的 inference.yml 提取 character_dict 写成字典文件。
func ocrDownloadModelTar(rawURL, outPath, expectedSHA256, dictOut string, progress func(int)) error {
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return fmt.Errorf("创建模型目录失败：%v", err)
	}
	tarPath := outPath + ".download"
	defer os.Remove(tarPath)
	if err := downloadOCRFileLimit(rawURL, tarPath, "", ocrComponentMaxDownloadLen, progress); err != nil {
		return err
	}
	f, err := os.Open(tarPath)
	if err != nil {
		return fmt.Errorf("打开下载包失败：%v", err)
	}
	defer f.Close()
	tr := tar.NewReader(f)
	onnxDone := false
	var ymlData []byte
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("读取模型包失败：%v", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		name := strings.ToLower(hdr.Name)
		if !onnxDone && strings.HasSuffix(name, ".onnx") {
			tmp := outPath + ".tmp"
			dst, err := os.Create(tmp)
			if err != nil {
				return fmt.Errorf("写入模型失败：%v", err)
			}
			hasher := sha256.New()
			if _, err := io.Copy(io.MultiWriter(dst, hasher), tr); err != nil {
				_ = dst.Close()
				_ = os.Remove(tmp)
				return fmt.Errorf("解压模型失败：%v", err)
			}
			if err := dst.Close(); err != nil {
				_ = os.Remove(tmp)
				return err
			}
			actual := hex.EncodeToString(hasher.Sum(nil))
			if expectedSHA256 != "" && !strings.EqualFold(actual, expectedSHA256) {
				_ = os.Remove(tmp)
				return fmt.Errorf("模型校验失败（SHA-256 不匹配），镜像内容可能已变化")
			}
			if err := os.Rename(tmp, outPath); err != nil {
				_ = os.Remove(tmp)
				return fmt.Errorf("保存模型失败：%v", err)
			}
			onnxDone = true
			continue
		}
		if dictOut != "" && ymlData == nil && filepath.Base(name) == "inference.yml" {
			data, err := io.ReadAll(io.LimitReader(tr, 4<<20))
			if err != nil {
				return fmt.Errorf("读取模型配置失败：%v", err)
			}
			ymlData = data
		}
	}
	if !onnxDone {
		return fmt.Errorf("下载包中没有找到 .onnx 模型")
	}
	if dictOut != "" {
		if ymlData == nil {
			return fmt.Errorf("模型包中没有 inference.yml，无法提取字典")
		}
		return ocrWriteRecDict(ymlData, dictOut)
	}
	return nil
}

// ocrWriteRecDict 从识别模型包的 inference.yml 提取 character_dict 并写成字典文件。
// 字典内容用固定 SHA-256 校验，确保模型与字典版本严格匹配。
func ocrWriteRecDict(ymlData []byte, outPath string) error {
	entries, err := ocrParseCharacterDict(ymlData)
	if err != nil {
		return err
	}
	var b strings.Builder
	for _, e := range entries {
		b.WriteString(e)
		b.WriteByte('\n')
	}
	data := []byte(b.String())
	sum := sha256.Sum256(data)
	actual := hex.EncodeToString(sum[:])
	if !strings.EqualFold(actual, ocrDictSHA256) {
		return fmt.Errorf("从模型包提取的字典校验失败（SHA-256 不匹配，可能不是 PP-OCRv6 small rec 模型）")
	}
	tmp := outPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("写入字典失败：%v", err)
	}
	if err := os.Rename(tmp, outPath); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("保存字典失败：%v", err)
	}
	return nil
}

func ocrParseCharacterDict(ymlData []byte) ([]string, error) {
	lines := strings.Split(strings.ReplaceAll(string(ymlData), "\r\n", "\n"), "\n")
	inDict := false
	var entries []string
	for _, line := range lines {
		// 只去掉行首缩进：字典里可能有“空格/全角空格”这种本身就是空白字符的条目。
		left := strings.TrimLeft(line, " \t")
		if !inDict {
			if strings.HasPrefix(left, "character_dict:") {
				inDict = true
			}
			continue
		}
		if left == "" {
			continue
		}
		if !strings.HasPrefix(left, "- ") {
			break
		}
		entries = append(entries, ocrParseYAMLScalar(left[2:]))
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("模型配置中没有 character_dict")
	}
	return entries, nil
}

func ocrParseYAMLScalar(s string) string {
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		if u, err := strconv.Unquote(s); err == nil {
			return u
		}
		return s[1 : len(s)-1]
	}
	return s
}

// downloadOCRCPURuntime 下载 PyPI 的 onnxruntime CPU wheel，解出 onnxruntime.dll
// 与 providers_shared 到默认运行时目录，并补上内嵌的 VC++ 运行库。
func downloadOCRCPURuntime(progress func(int, string)) (string, error) {
	targetDir := OCRDefaultRuntimeDir()
	dllPath := filepath.Join(targetDir, ocrRuntimeDLLFileName)
	if ocrFileNonEmpty(dllPath) {
		if err := ocrInstallEmbeddedSupportDLLs(targetDir); err != nil {
			return "", err
		}
		return dllPath, nil
	}
	index, indexURL, err := ocrFetchSimpleIndex(ocrCPUIndexPrimary, ocrCPUIndexFallback, "ONNX Runtime")
	if err != nil {
		return "", err
	}
	wheelURL, wheelSHA, err := findOCRCPURuntimeWheel(index, indexURL)
	if err != nil {
		return "", err
	}
	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("mouseclick-ort-cpu-%d.whl", time.Now().UnixNano()))
	defer os.Remove(tmp)
	if err := downloadOCRFileLimit(wheelURL, tmp, wheelSHA, ocrComponentMaxDownloadLen, func(p int) {
		if progress != nil {
			progress(5+p*80/100, "正在下载 CPU 运行库…")
		}
	}); err != nil {
		return "", err
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return "", fmt.Errorf("创建运行时目录失败：%v", err)
	}
	if err := extractOCRCPURuntimeWheel(tmp, targetDir); err != nil {
		return "", err
	}
	if err := ocrInstallEmbeddedSupportDLLs(targetDir); err != nil {
		return "", err
	}
	if !ocrFileNonEmpty(dllPath) {
		return "", fmt.Errorf("解压后没有找到 onnxruntime.dll")
	}
	if progress != nil {
		progress(100, "CPU 运行库已就绪")
	}
	return dllPath, nil
}

func ocrFetchSimpleIndex(primary, fallback, label string) (index, indexURL string, err error) {
	var lastErr error
	for _, u := range []string{primary, fallback} {
		data, e := httpGetLimited(u, ocrComponentMaxIndexBytes, 60*time.Second)
		if e == nil {
			return string(data), u, nil
		}
		lastErr = e
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("没有可用的下载源")
	}
	return "", "", fmt.Errorf("获取%s下载地址失败：%v", label, lastErr)
}

func findOCRCPURuntimeWheel(index, indexURL string) (string, string, error) {
	matches := ocrDirectMLHrefRe.FindAllStringSubmatch(index, -1)
	base, err := url.Parse(indexURL)
	if err != nil {
		return "", "", err
	}
	for _, m := range matches {
		href := strings.TrimSpace(m[1])
		lower := strings.ToLower(href)
		if !strings.Contains(lower, "onnxruntime-"+ocrCPURuntimeVersion+"-") ||
			!strings.Contains(lower, "win_amd64.whl") ||
			strings.Contains(lower, "directml") {
			continue
		}
		sha := ""
		if i := strings.Index(href, "#sha256="); i >= 0 {
			sha = href[i+len("#sha256="):]
			if j := strings.IndexAny(sha, "&#"); j >= 0 {
				sha = sha[:j]
			}
			sha = strings.TrimSpace(sha)
		}
		href = strings.SplitN(href, "#", 2)[0]
		u, err := url.Parse(href)
		if err != nil {
			continue
		}
		return base.ResolveReference(u).String(), sha, nil
	}
	return "", "", fmt.Errorf("镜像中没有找到 onnxruntime %s 的 Windows CPU wheel", ocrCPURuntimeVersion)
}

func extractOCRCPURuntimeWheel(wheelPath, targetDir string) error {
	zr, err := zip.OpenReader(wheelPath)
	if err != nil {
		return fmt.Errorf("打开下载包失败：%v", err)
	}
	defer zr.Close()
	wanted := map[string]bool{
		"onnxruntime.dll":                  true,
		"onnxruntime_providers_shared.dll": true,
	}
	foundDLL, foundProviders := false, false
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		base := filepath.Base(f.Name)
		if !wanted[base] || !strings.EqualFold(filepath.Ext(base), ".dll") {
			continue
		}
		if err := extractOCRZipFile(f, filepath.Join(targetDir, base)); err != nil {
			return err
		}
		if base == "onnxruntime.dll" {
			foundDLL = true
		}
		if base == "onnxruntime_providers_shared.dll" {
			foundProviders = true
		}
	}
	if !foundDLL {
		return fmt.Errorf("下载包中没有 onnxruntime.dll")
	}
	if !foundProviders {
		return fmt.Errorf("下载包中没有 onnxruntime_providers_shared.dll")
	}
	return nil
}

// ocrImportComponentsZip 从离线 zip 导入 OCR 组件到默认模型/运行时目录。
// zip 内可以带目录层级，按文件名查找：det.onnx、rec.onnx、ppocrv6_dict.txt、
// onnxruntime.dll、onnxruntime_providers_shared.dll。模型/字典会校验 SHA-256。
func ocrImportComponentsZip(zipPath string) error {
	if loaded := ocrRuntimeLoadedPath(); loaded != "" {
		return fmt.Errorf("ONNX Runtime 已加载（%s），请重启程序后再导入 OCR 组件", loaded)
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("打开 zip 失败：%v", err)
	}
	defer zr.Close()

	modelDir := OCRDefaultDir()
	rtDir := OCRDefaultRuntimeDir()
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(rtDir, 0o755); err != nil {
		return err
	}
	targets := map[string]string{
		ocrDetModelFileName:                filepath.Join(modelDir, ocrDetModelFileName),
		ocrRecModelFileName:                filepath.Join(modelDir, ocrRecModelFileName),
		ocrDictFileName:                    filepath.Join(modelDir, ocrDictFileName),
		ocrRuntimeDLLFileName:              filepath.Join(rtDir, ocrRuntimeDLLFileName),
		"onnxruntime_providers_shared.dll": filepath.Join(rtDir, "onnxruntime_providers_shared.dll"),
	}
	found := map[string]bool{}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		base := filepath.Base(f.Name)
		target, ok := targets[base]
		if !ok {
			continue
		}
		if err := extractOCRZipFile(f, target); err != nil {
			return err
		}
		found[base] = true
	}
	missing := make([]string, 0, 5)
	for _, name := range []string{ocrDetModelFileName, ocrRecModelFileName, ocrDictFileName, ocrRuntimeDLLFileName, "onnxruntime_providers_shared.dll"} {
		if !found[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("zip 中缺少：%s", strings.Join(missing, "、"))
	}
	for name, want := range map[string]string{
		ocrDetModelFileName: ocrDetModelSHA256,
		ocrRecModelFileName: ocrRecModelSHA256,
		ocrDictFileName:     ocrDictSHA256,
	} {
		actual, err := ocrFileSHA256(targets[name])
		if err != nil {
			return err
		}
		if !strings.EqualFold(actual, want) {
			_ = os.Remove(targets[name])
			return fmt.Errorf("%s 校验失败（不是 PP-OCRv6 small 组件或文件已损坏）", name)
		}
	}
	if !ocrFileNonEmpty(targets[ocrRuntimeDLLFileName]) {
		return fmt.Errorf("onnxruntime.dll 为空")
	}
	if err := ocrInstallEmbeddedSupportDLLs(rtDir); err != nil {
		return err
	}
	_ = os.Remove(ocrInitMarkerPath())
	return nil
}

func ocrFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("读取 %s 失败：%v", filepath.Base(path), err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("读取 %s 失败：%v", filepath.Base(path), err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
