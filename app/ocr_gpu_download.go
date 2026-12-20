package app

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// GPU 运行库下载：从国内镜像（清华 PyPI）获取 DirectML 版 ONNX Runtime Python wheel，
// 只解出原生 DLL 到本地缓存目录，供 OCRConfig.RuntimePath 使用。
// 不修改系统目录，也不要求安装 Python。

const (
	ocrDirectMLVersion       = "1.22.0"
	ocrDirectMLIndexPrimary  = "https://pypi.tuna.tsinghua.edu.cn/simple/onnxruntime-directml/"
	ocrDirectMLIndexFallback = "https://pypi.org/simple/onnxruntime-directml/"
	ocrDirectMLMaxIndexBytes = 16 << 20
	ocrDirectMLMaxWheelBytes = 120 << 20
)

var ocrDirectMLHrefRe = regexp.MustCompile(`href="([^"]+)"`)

// OCRDirectMLRuntimeDir 返回 GPU（DirectML）运行时的本地缓存目录。
// 放在 CPU 运行时目录下面的 gpu 子目录：两者 onnxruntime.dll 同名，不能直接混在同一个文件夹。
func OCRDirectMLRuntimeDir() string {
	return filepath.Join(OCRDefaultRuntimeDir(), "gpu")
}

func ocrDownloadReport(progress func(int, string), pct int, stage string) {
	if progress != nil {
		progress(pct, stage)
	}
}

// downloadDirectMLRuntime 下载并解出 DirectML 版 onnxruntime.dll；返回其路径。
func downloadDirectMLRuntime(progress func(int, string)) (string, error) {
	targetDir := OCRDirectMLRuntimeDir()
	targetDLL := filepath.Join(targetDir, "onnxruntime.dll")
	directML := filepath.Join(targetDir, "DirectML.dll")
	providers := filepath.Join(targetDir, "onnxruntime_providers_shared.dll")
	if ocrFileNonEmpty(targetDLL) && ocrFileNonEmpty(directML) && ocrFileNonEmpty(providers) {
		// 已下载过：补齐 VC++ 运行库；如果本次还没加载运行时，再验证一次 DML 导出。
		if err := installOCRDirectMLSupportDLLs(targetDir); err == nil {
			if ocrRuntimeLoadedPath() != "" || checkOCRDirectMLRuntime(targetDLL) {
				ocrDownloadReport(progress, 100, "使用已下载的运行库")
				return targetDLL, nil
			}
		}
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return "", fmt.Errorf("创建 GPU 运行库目录失败：%v", err)
	}

	ocrDownloadReport(progress, 2, "正在连接镜像…")
	index, indexURL, err := fetchOCRDirectMLIndex()
	if err != nil {
		return "", err
	}
	ocrDownloadReport(progress, 6, "正在解析下载地址…")
	wheelURL, wheelSHA256, err := findOCRDirectMLWheel(index, indexURL)
	if err != nil {
		return "", err
	}

	tmp, err := os.CreateTemp("", "mouseclick-ort-dml-*.whl")
	if err != nil {
		return "", fmt.Errorf("创建临时文件失败：%v", err)
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpPath)

	ocrDownloadReport(progress, 8, "正在下载（清华镜像）…")
	if err := downloadOCRFile(wheelURL, tmpPath, wheelSHA256, func(pct int) {
		ocrDownloadReport(progress, 8+pct*64/100, "正在下载（清华镜像）…")
	}); err != nil {
		return "", err
	}

	ocrDownloadReport(progress, 76, "正在解压运行库…")
	if err := extractOCRDirectMLWheel(tmpPath, targetDir); err != nil {
		return "", err
	}
	if err := installOCRDirectMLSupportDLLs(targetDir); err != nil {
		return "", err
	}

	ocrDownloadReport(progress, 96, "正在校验 DirectML…")
	if ocrRuntimeLoadedPath() == "" && !checkOCRDirectMLRuntime(targetDLL) {
		return "", fmt.Errorf("下载的 onnxruntime.dll 不含 DirectML（或 DirectML.dll 无法加载）")
	}
	ocrDownloadReport(progress, 100, "下载完成")
	return targetDLL, nil
}

func fetchOCRDirectMLIndex() (index, indexURL string, err error) {
	var lastErr error
	for _, u := range []string{ocrDirectMLIndexPrimary, ocrDirectMLIndexFallback} {
		data, e := httpGetLimited(u, ocrDirectMLMaxIndexBytes, 60*time.Second)
		if e == nil {
			return string(data), u, nil
		}
		lastErr = e
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("没有可用的下载源")
	}
	return "", "", fmt.Errorf("获取 GPU 运行库下载地址失败：%v", lastErr)
}

func httpGetLimited(rawURL string, limit int64, timeout time.Duration) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "mouseclick")
	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) >= limit {
		return nil, fmt.Errorf("响应过大")
	}
	return data, nil
}

func ocrFileNonEmpty(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir() && st.Size() > 0
}

func findOCRDirectMLWheel(index, indexURL string) (string, string, error) {
	matches := ocrDirectMLHrefRe.FindAllStringSubmatch(index, -1)
	base, err := url.Parse(indexURL)
	if err != nil {
		return "", "", err
	}
	for _, m := range matches {
		href := strings.TrimSpace(m[1])
		lower := strings.ToLower(href)
		if !strings.Contains(lower, "onnxruntime_directml-"+ocrDirectMLVersion+"-") ||
			!strings.Contains(lower, "win_amd64.whl") {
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
	return "", "", fmt.Errorf("镜像中没有找到 onnxruntime-directml %s 的 Windows wheel", ocrDirectMLVersion)
}

func downloadOCRFile(rawURL, outPath, expectedSHA256 string, progress func(int)) error {
	return downloadOCRFileLimit(rawURL, outPath, expectedSHA256, ocrDirectMLMaxWheelBytes, progress)
}

func downloadOCRFileLimit(rawURL, outPath, expectedSHA256 string, maxBytes int64, progress func(int)) error {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "mouseclick")
	client := &http.Client{Timeout: 15 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("下载失败：%v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载失败：HTTP %d", resp.StatusCode)
	}
	f, err := os.Create(outPath)
	if err != nil {
		return fmt.Errorf("写入临时文件失败：%v", err)
	}
	hasher := sha256.New()
	writer := io.MultiWriter(f, hasher)

	total := resp.ContentLength
	var written int64
	buf := make([]byte, 128*1024)
	lastPct := -1
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if written+int64(n) > maxBytes {
				_ = f.Close()
				return fmt.Errorf("下载文件过大")
			}
			if _, err := writer.Write(buf[:n]); err != nil {
				_ = f.Close()
				return fmt.Errorf("写入临时文件失败：%v", err)
			}
			written += int64(n)
			if progress != nil && total > 0 {
				pct := int(written * 100 / total)
				if pct != lastPct {
					lastPct = pct
					progress(pct)
				}
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			_ = f.Close()
			return fmt.Errorf("下载中断：%v", readErr)
		}
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("写入临时文件失败：%v", err)
	}
	if written == 0 {
		return fmt.Errorf("下载的文件为空")
	}
	if expectedSHA256 != "" {
		actual := hex.EncodeToString(hasher.Sum(nil))
		if !strings.EqualFold(actual, expectedSHA256) {
			return fmt.Errorf("下载文件校验失败（SHA-256 不匹配）")
		}
	}
	return nil
}

func extractOCRDirectMLWheel(wheelPath, targetDir string) error {
	zr, err := zip.OpenReader(wheelPath)
	if err != nil {
		return fmt.Errorf("打开下载包失败：%v", err)
	}
	defer zr.Close()

	wanted := map[string]bool{
		"onnxruntime.dll":                  true,
		"onnxruntime_providers_dml.dll":    true,
		"onnxruntime_providers_shared.dll": true,
		"DirectML.dll":                     true,
	}
	foundDLL, foundDirectML := false, false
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
		if base == "DirectML.dll" {
			foundDirectML = true
		}
	}
	if !foundDLL {
		return fmt.Errorf("下载包中没有 onnxruntime.dll")
	}
	if !foundDirectML {
		return fmt.Errorf("下载包中没有 DirectML.dll")
	}
	return nil
}

func extractOCRZipFile(f *zip.File, targetPath string) error {
	src, err := f.Open()
	if err != nil {
		return fmt.Errorf("读取下载包中的 %s 失败：%v", f.Name, err)
	}
	defer src.Close()
	tmp := targetPath + ".tmp"
	dst, err := os.Create(tmp)
	if err != nil {
		return fmt.Errorf("写入 %s 失败：%v", filepath.Base(targetPath), err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("解压 %s 失败：%v", filepath.Base(targetPath), err)
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, targetPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// installOCRDirectMLSupportDLLs 把内嵌的 VC++ 运行库补到 GPU 运行库目录；
// DirectML 版 ONNX Runtime 需要它们，但 Python wheel 本身通常不带。
func installOCRDirectMLSupportDLLs(targetDir string) error {
	dlls := map[string][]byte{
		"msvcp140.dll":       ocrEmbeddedMSVCP140Bytes,
		"msvcp140_1.dll":     ocrEmbeddedMSVCP1401Bytes,
		"vcruntime140.dll":   ocrEmbeddedVCRUNTIME140Bytes,
		"vcruntime140_1.dll": ocrEmbeddedVCRUNTIME1401Bytes,
	}
	for name, data := range dlls {
		if len(data) == 0 {
			continue
		}
		path := filepath.Join(targetDir, name)
		if st, err := os.Stat(path); err == nil && !st.IsDir() && st.Size() == int64(len(data)) {
			continue
		}
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, data, 0o644); err != nil {
			return fmt.Errorf("写入 %s 失败：%v", name, err)
		}
		if err := os.Rename(tmp, path); err != nil {
			_ = os.Remove(tmp)
			return fmt.Errorf("安装 %s 失败：%v", name, err)
		}
	}
	return nil
}
