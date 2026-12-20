//go:build windows

package app

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// TestOCRComponentsDownloadIntegration 真实下载 OCR 组件（约 46MB），验证官方源、
// 镜像、SHA-256、字典提取与解压链路；再打包成离线 zip，用「导入组件」安装到一个
// 全新的 LOCALAPPDATA 并完成首次初始化。默认跳过：
//
//	$env:MOUSECLICK_OCR_DOWNLOAD_TEST="1"; go test ./app -run TestOCRComponentsDownloadIntegration -v
func TestOCRComponentsDownloadIntegration(t *testing.T) {
	if os.Getenv("MOUSECLICK_OCR_DOWNLOAD_TEST") != "1" {
		t.Skip("set MOUSECLICK_OCR_DOWNLOAD_TEST=1 to download real OCR components")
	}
	root := ocrTestTempDir(t)
	t.Setenv("LOCALAPPDATA", root)
	t.Setenv("MOUSECLICK_OCR_DIR", filepath.Join(root, "mouseclick", "ocr"))

	modelDir := OCRDefaultDir()
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	det := filepath.Join(modelDir, ocrDetModelFileName)
	rec := filepath.Join(modelDir, ocrRecModelFileName)
	dict := filepath.Join(modelDir, ocrDictFileName)
	if err := ocrDownloadModelTar(ocrDetModelDownloadURL, det, ocrDetModelSHA256, "", nil); err != nil {
		t.Fatalf("det download: %v", err)
	}
	if err := ocrDownloadModelTar(ocrRecModelDownloadURL, rec, ocrRecModelSHA256, dict, nil); err != nil {
		t.Fatalf("rec download: %v", err)
	}
	for _, p := range []string{det, rec, dict} {
		if !ocrFileNonEmpty(p) {
			t.Fatalf("%s 下载后为空", p)
		}
	}
	dll, err := downloadOCRCPURuntime(nil)
	if err != nil {
		t.Fatalf("runtime download: %v", err)
	}
	providers := filepath.Join(OCRDefaultRuntimeDir(), "onnxruntime_providers_shared.dll")
	if !ocrFileNonEmpty(dll) || !ocrFileNonEmpty(providers) {
		t.Fatalf("runtime 文件缺失: dll=%v providers=%v", ocrFileNonEmpty(dll), ocrFileNonEmpty(providers))
	}
	t.Logf("已下载: det=%d rec=%d dict=%d ort=%d", fileSize(det), fileSize(rec), fileSize(dict), fileSize(dll))

	// 打包成离线组件 zip，导入到一个全新的 LOCALAPPDATA，验证手动导入与首次初始化。
	zipPath := filepath.Join(ocrTestTempDir(t), "ocr-components.zip")
	if err := createOCRComponentsZip(zipPath, map[string]string{
		filepath.Base(det):                 det,
		filepath.Base(rec):                 rec,
		filepath.Base(dict):                dict,
		filepath.Base(dll):                 dll,
		"onnxruntime_providers_shared.dll": providers,
	}); err != nil {
		t.Fatalf("create zip: %v", err)
	}
	root2 := ocrTestTempDir(t)
	t.Setenv("LOCALAPPDATA", root2)
	t.Setenv("MOUSECLICK_OCR_DIR", filepath.Join(root2, "mouseclick", "ocr"))
	if err := ocrImportComponentsZip(zipPath); err != nil {
		t.Fatalf("import zip: %v", err)
	}
	eng, err := NewOCREngine(OCRConfig{})
	if err != nil {
		t.Fatalf("NewOCREngine after import: %v", err)
	}
	eng.Close()
	if !ocrInitMarkerValid(ocrTestNormalizedConfig(t, OCRConfig{})) {
		t.Fatal("导入并初始化后完成标记应有效")
	}
	t.Logf("离线导入 + 首次初始化通过：%s", filepath.Join(root2, "mouseclick"))
}

func createOCRComponentsZip(zipPath string, files map[string]string) error {
	f, err := os.Create(zipPath)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	for name, src := range files {
		w, err := zw.Create(name)
		if err != nil {
			_ = zw.Close()
			_ = f.Close()
			return err
		}
		in, err := os.Open(src)
		if err != nil {
			_ = zw.Close()
			_ = f.Close()
			return err
		}
		_, err = io.Copy(w, in)
		_ = in.Close()
		if err != nil {
			_ = zw.Close()
			_ = f.Close()
			return err
		}
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func fileSize(path string) int64 {
	st, err := os.Stat(path)
	if err != nil {
		return -1
	}
	return st.Size()
}

// ocrTestTempDir 与 t.TempDir 类似，但忽略清理失败：测试进程加载 ONNX Runtime/VC++
// 后 Windows 会锁定 DLL，临时目录可能无法立即删除。
func ocrTestTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "mouseclick-ocr-test-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}
