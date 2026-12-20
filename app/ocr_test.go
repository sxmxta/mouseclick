package app

import (
	"bytes"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestOCRDictEmbedded(t *testing.T) {
	if len(ocrEmbeddedDictBytes) == 0 {
		t.Skip("默认构建不内嵌字典；使用 go test -tags embedocr 覆盖")
	}
	d, err := ocrLoadEmbeddedDict()
	if err != nil {
		t.Fatalf("load embedded dict: %v", err)
	}
	if d.Len() != 18708 {
		t.Fatalf("dict len = %d, want 18708", d.Len())
	}
	if d.ClassCount() != 18710 {
		t.Fatalf("class count = %d, want 18710", d.ClassCount())
	}
	if d.SpaceClass() != 18709 {
		t.Fatalf("space class = %d, want 18709", d.SpaceClass())
	}
	if err := d.Validate(18710); err != nil {
		t.Fatalf("validate 18710: %v", err)
	}
	if err := d.Validate(6906); err == nil {
		t.Fatal("validate tiny class count should fail for embedded small dict")
	}
	if _, ok := d.At(0); ok {
		t.Fatal("blank class must not map to a character")
	}
	if ch, ok := d.At(1); !ok || ch != '!' {
		t.Fatalf("class 1 = %q/%v, want '!'", ch, ok)
	}
	if ch, ok := d.At(18709); !ok || ch != ' ' {
		t.Fatalf("space class = %q/%v, want space", ch, ok)
	}
	if _, ok := d.At(18710); ok {
		t.Fatal("out-of-range class must not map to a character")
	}
}

func TestOCRConfigDefaultsAndMissingModelError(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MOUSECLICK_OCR_DIR", dir)
	if got := OCRDefaultDir(); got != filepath.Clean(dir) {
		t.Fatalf("OCRDefaultDir() = %q, want %q", got, dir)
	}

	cfg, err := ocrNormalizeConfig(OCRConfig{ModelDir: dir})
	if err != nil {
		t.Fatalf("normalize defaults: %v", err)
	}
	if cfg.DetModel != filepath.Join(dir, "det.onnx") {
		t.Errorf("DetModel = %q", cfg.DetModel)
	}
	if cfg.RecModel != filepath.Join(dir, "rec.onnx") {
		t.Errorf("RecModel = %q", cfg.RecModel)
	}
	if cfg.DictPath != "" {
		t.Errorf("DictPath = %q, want embedded dict", cfg.DictPath)
	}
	if cfg.MaxSideLen != ocrDefaultMaxSideLen || cfg.DetThreshold != ocrDefaultDetThreshold ||
		cfg.DetBoxThresh != ocrDefaultDetBoxThresh || cfg.DetUnclipRatio != ocrDefaultDetUnclip ||
		cfg.DetMinBoxArea != ocrDefaultDetMinArea || cfg.DetMinBoxSide != ocrDefaultDetMinSide ||
		cfg.RecMaxWidth != ocrDefaultRecMaxWidth {
		t.Errorf("unexpected defaults: %+v", cfg)
	}

	// 模型目录里存在字典文件时优先使用外部字典。
	dictPath := filepath.Join(dir, "ppocrv6_dict.txt")
	if err := os.WriteFile(dictPath, []byte("a\nb\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err = ocrNormalizeConfig(OCRConfig{ModelDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DictPath != dictPath {
		t.Errorf("DictPath = %q, want %q", cfg.DictPath, dictPath)
	}

	// 负数可以关闭后处理过滤。
	cfg, err = ocrNormalizeConfig(OCRConfig{ModelDir: dir, DetBoxThresh: -1, DetMinBoxSide: -1})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DetBoxThresh != 0 || cfg.DetMinBoxSide != 0 {
		t.Errorf("negative filters not disabled: box=%v side=%v", cfg.DetBoxThresh, cfg.DetMinBoxSide)
	}

	emptyDir := t.TempDir()
	t.Setenv("MOUSECLICK_OCR_DIR", emptyDir)
	// 显式指定不存在的模型路径时必须报错，不能偷偷回退到内嵌模型。
	_, err = NewOCREngine(OCRConfig{DetModel: filepath.Join(emptyDir, "missing-det.onnx")})
	if err == nil {
		t.Fatal("NewOCREngine should fail for explicit missing model path")
	}
	if !strings.Contains(err.Error(), "-WithModels") || !strings.Contains(err.Error(), "默认 OCR 目录") {
		t.Errorf("explicit missing-model error should mention default dir and setup script, got: %v", err)
	}
}

func TestOCREmbeddedModelsExtraction(t *testing.T) {
	if !ocrEmbeddedModelsAvailable() {
		t.Skip("默认构建不内嵌模型；使用 go test -tags embedocr 覆盖")
	}
	if len(ocrEmbeddedDetBytes) < 1<<20 {
		t.Fatalf("embedded det model too small: %d bytes", len(ocrEmbeddedDetBytes))
	}
	if len(ocrEmbeddedRecBytes) < 1<<20 {
		t.Fatalf("embedded rec model too small: %d bytes", len(ocrEmbeddedRecBytes))
	}

	dir := t.TempDir()
	// 默认路径缺失时释放内嵌模型（包括自动创建目录）。
	detPath := filepath.Join(dir, "cache", "det.onnx")
	if err := ocrEnsureModelFile(detPath, false, ocrEmbeddedDetBytes, "检测模型"); err != nil {
		t.Fatalf("extract embedded det: %v", err)
	}
	got, err := os.ReadFile(detPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, ocrEmbeddedDetBytes) {
		t.Fatalf("extracted det bytes mismatch: got %d, want %d", len(got), len(ocrEmbeddedDetBytes))
	}

	// 已有非空文件视为外部模型/缓存，不覆盖。
	custom := []byte("custom-external-model")
	if err := os.WriteFile(detPath, custom, 0644); err != nil {
		t.Fatal(err)
	}
	if err := ocrEnsureModelFile(detPath, false, ocrEmbeddedDetBytes, "检测模型"); err != nil {
		t.Fatal(err)
	}
	got, err = os.ReadFile(detPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, custom) {
		t.Fatalf("existing external model was overwritten: %q", got)
	}

	// 空占位文件会被内嵌模型替换。
	zeroPath := filepath.Join(dir, "zero.onnx")
	if err := os.WriteFile(zeroPath, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if err := ocrEnsureModelFile(zeroPath, false, ocrEmbeddedRecBytes, "识别模型"); err != nil {
		t.Fatalf("replace empty placeholder: %v", err)
	}
	if st, err := os.Stat(zeroPath); err != nil || st.Size() != int64(len(ocrEmbeddedRecBytes)) {
		t.Fatalf("zero placeholder size = %v, err=%v", st, err)
	}

	// 显式路径缺失：报错且不创建文件。
	explicitPath := filepath.Join(dir, "explicit", "missing.onnx")
	err = ocrEnsureModelFile(explicitPath, true, ocrEmbeddedDetBytes, "检测模型")
	if err == nil {
		t.Fatal("explicit missing path should fail")
	}
	if !strings.Contains(err.Error(), "-WithModels") {
		t.Errorf("unexpected error: %v", err)
	}
	if _, statErr := os.Stat(explicitPath); !os.IsNotExist(statErr) {
		t.Errorf("explicit missing path should not be created, stat err=%v", statErr)
	}

	// 路径是目录时报错。
	dirPath := filepath.Join(dir, "model-dir")
	if err := os.MkdirAll(dirPath, 0755); err != nil {
		t.Fatal(err)
	}
	if err := ocrEnsureModelFile(dirPath, false, ocrEmbeddedDetBytes, "检测模型"); err == nil {
		t.Fatal("directory path should fail")
	}

	// 修复损坏的默认模型缓存：内容不一致时强制替换；一致时视为无需修复；显式路径不覆盖。
	repairPath := filepath.Join(dir, "repair", "det.onnx")
	if err := os.MkdirAll(filepath.Dir(repairPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(repairPath, []byte("corrupted-model-cache"), 0644); err != nil {
		t.Fatal(err)
	}
	repaired, err := ocrRepairDefaultModelFile(repairPath, false, ocrEmbeddedDetBytes, "检测模型")
	if err != nil || !repaired {
		t.Fatalf("repair corrupted cache: repaired=%v err=%v", repaired, err)
	}
	if !ocrFileEqualsBytes(repairPath, ocrEmbeddedDetBytes) {
		t.Fatal("repaired cache content mismatch")
	}
	if repaired, err := ocrRepairDefaultModelFile(repairPath, false, ocrEmbeddedDetBytes, "检测模型"); err != nil || repaired {
		t.Fatalf("repair intact cache should be no-op: repaired=%v err=%v", repaired, err)
	}
	if err := os.WriteFile(repairPath, []byte("explicit-custom-model"), 0644); err != nil {
		t.Fatal(err)
	}
	if repaired, err := ocrRepairDefaultModelFile(repairPath, true, ocrEmbeddedDetBytes, "检测模型"); err != nil || repaired {
		t.Fatalf("explicit model must not be repaired: repaired=%v err=%v", repaired, err)
	}
	if got, err := os.ReadFile(repairPath); err != nil || string(got) != "explicit-custom-model" {
		t.Fatalf("explicit custom model was overwritten: %q err=%v", got, err)
	}
}

func TestOCREmbeddedRuntimeExtraction(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("LOCALAPPDATA redirection and embedded runtime DLLs are Windows-specific")
	}
	if !ocrEmbeddedRuntimeAvailable() {
		t.Skip("默认构建不内嵌 ONNX Runtime；使用 go test -tags embedocr 覆盖")
	}
	if len(ocrEmbeddedORTBytes) < 1<<20 {
		t.Fatalf("embedded onnxruntime.dll too small: %d bytes", len(ocrEmbeddedORTBytes))
	}

	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	rtDir := OCRDefaultRuntimeDir()
	if rel, err := filepath.Rel(local, rtDir); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		t.Fatalf("runtime dir %q is not under LOCALAPPDATA %q", rtDir, local)
	}

	path, err := ocrExtractEmbeddedRuntime()
	if err != nil {
		t.Fatalf("extract embedded runtime: %v", err)
	}
	if path != filepath.Join(rtDir, "onnxruntime.dll") {
		t.Fatalf("runtime path = %q, want %q", path, filepath.Join(rtDir, "onnxruntime.dll"))
	}
	for _, f := range ocrEmbeddedRuntimeFiles {
		if len(f.Data) == 0 {
			t.Fatalf("embedded runtime file %s is empty", f.Name)
		}
		got, err := os.ReadFile(filepath.Join(rtDir, f.Name))
		if err != nil {
			t.Fatalf("read extracted %s: %v", f.Name, err)
		}
		if !bytes.Equal(got, f.Data) {
			t.Fatalf("extracted %s bytes mismatch: got %d, want %d", f.Name, len(got), len(f.Data))
		}
	}

	// 再次调用应复用已有文件。
	if _, err := ocrExtractEmbeddedRuntime(); err != nil {
		t.Fatalf("second extract: %v", err)
	}

	// 大小不匹配的残缺缓存会被内嵌文件替换。
	providers := filepath.Join(rtDir, "onnxruntime_providers_shared.dll")
	if err := os.WriteFile(providers, []byte("broken"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ocrExtractEmbeddedRuntime(); err != nil {
		t.Fatalf("repair runtime cache: %v", err)
	}
	got, err := os.ReadFile(providers)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, ocrEmbeddedORTProvidersBytes) {
		t.Fatalf("providers dll was not repaired: got %d bytes", len(got))
	}

	// 大小相同但内容损坏的运行时文件也会被修复（例如字节被改写）。
	sameSizeCorrupt := append([]byte(nil), ocrEmbeddedORTProvidersBytes...)
	sameSizeCorrupt[len(sameSizeCorrupt)/2] ^= 0xFF
	if err := os.WriteFile(providers, sameSizeCorrupt, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ocrExtractEmbeddedRuntime(); err != nil {
		t.Fatalf("repair same-size runtime cache: %v", err)
	}
	got, err = os.ReadFile(providers)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, ocrEmbeddedORTProvidersBytes) {
		t.Fatal("same-size corrupted providers dll was not repaired")
	}
}

func TestOCRDecodeCTCProbabilitiesAndBlankReset(t *testing.T) {
	dict := ocrNewDict([]rune{'a', 'b'})
	// 4 classes: 0 blank, 1 a, 2 b, 3 space.
	rows := [][]float32{
		{0.10, 0.90, 0.00, 0.00}, // a
		{0.10, 0.80, 0.10, 0.00}, // repeated a (collapsed)
		{0.90, 0.05, 0.05, 0.00}, // blank resets repeat memory
		{0.10, 0.90, 0.00, 0.00}, // a again (kept)
		{0.00, 0.00, 0.90, 0.10}, // b
		{0.00, 0.05, 0.00, 0.95}, // space
	}
	logits := make([]float32, 0, len(rows)*4)
	for _, r := range rows {
		logits = append(logits, r...)
	}
	text, score, err := ocrDecodeCTC(logits, len(rows), 4, dict)
	if err != nil {
		t.Fatal(err)
	}
	if text != "aab " {
		t.Fatalf("text = %q, want %q", text, "aab ")
	}
	wantScore := float32((0.90 + 0.90 + 0.90 + 0.95) / 4.0)
	if math.Abs(float64(score-wantScore)) > 1e-5 {
		t.Fatalf("score = %v, want %v", score, wantScore)
	}
}

func TestOCRDecodeCTCLogitsAndValidation(t *testing.T) {
	dict := ocrNewDict([]rune{'a', 'b'})
	rows := [][]float32{
		{0, 2, 0, 0},
		{0, 0, 2, 0},
	}
	logits := append(append([]float32{}, rows[0]...), rows[1]...)
	text, score, err := ocrDecodeCTC(logits, 2, 4, dict)
	if err != nil {
		t.Fatal(err)
	}
	if text != "ab" {
		t.Fatalf("text = %q, want ab", text)
	}
	wantP := float32(math.Exp(2) / (math.Exp(2) + 3*math.Exp(0)))
	if math.Abs(float64(score-wantP)) > 1e-5 {
		t.Fatalf("score = %v, want ~%v", score, wantP)
	}
	if _, _, err := ocrDecodeCTC(make([]float32, 15), 3, 5, dict); err == nil {
		t.Fatal("Decode should reject mismatched dict class count")
	}
}

func TestOCRPrepareDetInputChannelsAndSizes(t *testing.T) {
	// 1x1 像素验证 BGR 通道顺序与 ImageNet 归一化。
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.SetRGBA(0, 0, color.RGBA{R: 255, G: 128, B: 0, A: 255})
	data, rw, rh, err := ocrPrepareDetInput(img, 960)
	if err != nil {
		t.Fatal(err)
	}
	if rw != 32 || rh != 32 {
		t.Fatalf("resized = %dx%d, want 32x32", rw, rh)
	}
	plane := rw * rh
	if len(data) != 3*plane {
		t.Fatalf("len(data) = %d, want %d", len(data), 3*plane)
	}
	scale := float32(1.0 / 255.0)
	wantB := (float32(0)*scale - ocrDetMean[0]) / ocrDetStd[0]
	wantG := (float32(128)*scale - ocrDetMean[1]) / ocrDetStd[1]
	wantR := (float32(255)*scale - ocrDetMean[2]) / ocrDetStd[2]
	if math.Abs(float64(data[0]-wantB)) > 1e-5 {
		t.Errorf("channel 0 (B) = %v, want %v", data[0], wantB)
	}
	if math.Abs(float64(data[plane]-wantG)) > 1e-5 {
		t.Errorf("channel 1 (G) = %v, want %v", data[plane], wantG)
	}
	if math.Abs(float64(data[2*plane]-wantR)) > 1e-5 {
		t.Errorf("channel 2 (R) = %v, want %v", data[2*plane], wantR)
	}

	// 长边缩到 960，宽高各自取整到 32 的倍数。
	big := image.NewRGBA(image.Rect(0, 0, 970, 1417))
	data, rw, rh, err = ocrPrepareDetInput(big, 960)
	if err != nil {
		t.Fatal(err)
	}
	if rw != 672 || rh != 960 {
		t.Errorf("970x1417 -> %dx%d, want 672x960", rw, rh)
	}
	if len(data) != 3*rw*rh {
		t.Errorf("big data len = %d, want %d", len(data), 3*rw*rh)
	}

	small := image.NewRGBA(image.Rect(0, 0, 100, 50))
	_, rw, rh, err = ocrPrepareDetInput(small, 960)
	if err != nil {
		t.Fatal(err)
	}
	if rw != 96 || rh != 64 {
		t.Errorf("100x50 -> %dx%d, want 96x64", rw, rh)
	}
}

func TestOCRPrepareRecInput(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 100, 25))
	for y := 0; y < 25; y++ {
		for x := 0; x < 100; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 255, G: 0, B: 0, A: 255})
		}
	}
	data, width, err := ocrPrepareRecInput(img, 3200)
	if err != nil {
		t.Fatal(err)
	}
	if width != 192 {
		t.Fatalf("width = %d, want 192", width)
	}
	plane := ocrRecHeight * width
	if len(data) != 3*plane {
		t.Fatalf("len(data) = %d, want %d", len(data), 3*plane)
	}
	// 纯红：B=0(-1), G=0(-1), R=255(+1)。
	if math.Abs(float64(data[0]+1)) > 1e-5 {
		t.Errorf("B channel = %v, want -1", data[0])
	}
	if math.Abs(float64(data[plane]+1)) > 1e-5 {
		t.Errorf("G channel = %v, want -1", data[plane])
	}
	if math.Abs(float64(data[2*plane]-1)) > 1e-5 {
		t.Errorf("R channel = %v, want +1", data[2*plane])
	}

	_, width, err = ocrPrepareRecInput(img, 64)
	if err != nil {
		t.Fatal(err)
	}
	if width != 64 {
		t.Fatalf("clamped width = %d, want 64", width)
	}

	tall := image.NewRGBA(image.Rect(0, 0, 10, 100))
	_, width, err = ocrPrepareRecInput(tall, 3200)
	if err != nil {
		t.Fatal(err)
	}
	if width != 5 {
		t.Fatalf("tall width = %d, want 5", width)
	}
}

func TestOCRDetPostprocessHelpers(t *testing.T) {
	// CCL：3 个独立连通域，标签必须紧凑无空洞。
	const cw, ch = 20, 6
	bin := make([]uint8, cw*ch)
	for _, p := range [][2]int{{1, 1}, {5, 1}, {10, 3}} {
		bin[p[1]*cw+p[0]] = 1
	}
	labels, n := ocrCCL(bin, cw, ch)
	if n != 3 {
		t.Fatalf("components = %d, want 3", n)
	}
	seen := make(map[int32]int)
	for _, l := range labels {
		if l > 0 {
			seen[l]++
		}
	}
	for l := int32(1); l <= int32(n); l++ {
		if seen[l] == 0 {
			t.Errorf("label %d has no pixels", l)
		}
	}

	// 阈值 + 最小面积。
	const w, h = 40, 12
	prob := make([]float32, w*h)
	for y := 4; y < 8; y++ {
		for x := 10; x < 16; x++ {
			prob[y*w+x] = 0.9
		}
	}
	for y := 1; y < 3; y++ {
		for x := 30; x < 32; x++ {
			prob[y*w+x] = 0.2
		}
	}
	boxes := ocrExtractBoxes(prob, h, w, 0.3, 10)
	if len(boxes) != 1 || boxes[0] != (ocrBox{10, 4, 16, 8}) {
		t.Fatalf("boxes = %+v, want [{10 4 16 8}]", boxes)
	}
	if got := ocrExtractBoxes(prob, h, w, 0.3, 25); len(got) != 0 {
		t.Fatalf("minArea box filter returned %d boxes, want 0", len(got))
	}

	// 同行合并。
	merged := ocrMergeLineBoxes([]ocrBox{
		{MinX: 10, MinY: 10, MaxX: 40, MaxY: 30},
		{MinX: 45, MinY: 11, MaxX: 80, MaxY: 31},
	})
	if len(merged) != 1 || merged[0] != (ocrBox{10, 10, 80, 31}) {
		t.Fatalf("merged = %+v", merged)
	}
	// 不同列（水平间隙过大）不合并。
	separate := ocrMergeLineBoxes([]ocrBox{
		{MinX: 10, MinY: 10, MaxX: 40, MaxY: 30},
		{MinX: 100, MinY: 11, MaxX: 140, MaxY: 31},
	})
	if len(separate) != 2 {
		t.Fatalf("far boxes merged: %+v", separate)
	}

	// 框内平均概率 + 最小边过滤。
	const fw, fh = 20, 10
	fprob := make([]float32, fw*fh)
	for y := 1; y < 4; y++ {
		for x := 1; x < 6; x++ {
			fprob[y*fw+x] = 0.9
		}
		for x := 10; x < 15; x++ {
			fprob[y*fw+x] = 0.2
		}
	}
	fboxes := []ocrBox{
		{MinX: 1, MinY: 1, MaxX: 6, MaxY: 4},
		{MinX: 10, MinY: 1, MaxX: 15, MaxY: 4},
		{MinX: 18, MinY: 8, MaxX: 19, MaxY: 9},
	}
	got := ocrFilterBoxes(fprob, fw, fboxes, 3, 0.6)
	if len(got) != 1 || got[0].MinX != 1 {
		t.Fatalf("filtered = %+v, want high-confidence box", got)
	}
	if n := len(ocrFilterBoxes(fprob, fw, fboxes, 0, 0)); n != 3 {
		t.Fatalf("disabled filters returned %d, want 3", n)
	}

	// Unclip 与坐标映射/裁剪。
	un := ocrUnclipBox(ocrBox{MinX: 10, MinY: 10, MaxX: 40, MaxY: 30}, 1.4)
	if un != (ocrBox{MinX: 2, MinY: 2, MaxX: 48, MaxY: 38}) {
		t.Errorf("unclip = %+v", un)
	}
	unSmall := ocrUnclipBox(ocrBox{MinX: 0, MinY: 0, MaxX: 1, MaxY: 1}, 1.4)
	if unSmall != (ocrBox{MinX: -1, MinY: -1, MaxX: 2, MaxY: 2}) {
		t.Errorf("small unclip = %+v, want at least 1 pixel", unSmall)
	}
	scaled := []ocrBox{{MinX: 84, MinY: 214, MaxX: 301, MaxY: 226}}
	ocrScaleBoxesToOriginal(scaled, 970.0/657.0, 1417.0/960.0, 970, 1417)
	if scaled[0] != (ocrBox{MinX: 124, MinY: 316, MaxX: 444, MaxY: 334}) {
		t.Errorf("scaled = %+v", scaled[0])
	}
	clamped := []ocrBox{{MinX: -20, MinY: -5, MaxX: 1200, MaxY: 1500}}
	ocrScaleBoxesToOriginal(clamped, 1, 1, 970, 1417)
	if clamped[0] != (ocrBox{MinX: 0, MinY: 0, MaxX: 970, MaxY: 1417}) {
		t.Errorf("clamped = %+v", clamped[0])
	}

	// 阅读顺序。
	ordered := []ocrBox{
		{MinX: 100, MinY: 102, MaxX: 150, MaxY: 122},
		{MinX: 10, MinY: 100, MaxX: 50, MaxY: 120},
		{MinX: 10, MinY: 50, MaxX: 50, MaxY: 70},
	}
	ocrSortBoxes(ordered)
	if ordered[0].MinY != 50 || ordered[1].MinX != 10 || ordered[2].MinX != 100 {
		t.Fatalf("reading order wrong: %+v", ordered)
	}

	// 裁剪坐标按半开区间。
	src := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			src.SetRGBA(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 0, A: 255})
		}
	}
	crop := ocrCropRGBA(src, ocrBox{MinX: 1, MinY: 1, MaxX: 3, MaxY: 3})
	if crop == nil || crop.Rect.Dx() != 2 || crop.Rect.Dy() != 2 {
		t.Fatalf("crop = %v", crop)
	}
	if r, g, _, _ := crop.At(0, 0).RGBA(); r>>8 != 1 || g>>8 != 1 {
		t.Errorf("crop(0,0) = (%d,%d), want (1,1)", r>>8, g>>8)
	}
	if ocrCropRGBA(src, ocrBox{MinX: 5, MinY: 5, MaxX: 6, MaxY: 6}) != nil {
		t.Error("out-of-bounds crop should be nil")
	}
}

// TestOCRIntegrationGolden 本地真实模型集成测试：设置 MOUSECLICK_OCR_TESTDATA 指向包含
// test3.png 与 menu.png 的目录，并通过 MOUSECLICK_OCR_DIR 或默认目录提供本地模型与 DLL 后运行：
//
//	MOUSECLICK_OCR_TESTDATA=... MOUSECLICK_OCR_DIR=... go test ./app -run TestOCRIntegrationGolden -v
func TestOCRIntegrationGolden(t *testing.T) {
	testdataDir := os.Getenv("MOUSECLICK_OCR_TESTDATA")
	if testdataDir == "" {
		t.Skip("set MOUSECLICK_OCR_TESTDATA to a directory containing test3.png and menu.png")
	}
	test3Path := filepath.Join(testdataDir, "test3.png")
	menuPath := filepath.Join(testdataDir, "menu.png")
	for _, p := range []string{test3Path, menuPath} {
		if _, err := os.Stat(p); err != nil {
			t.Skipf("integration fixture missing: %v", err)
		}
	}

	e, err := NewOCREngine(OCRConfig{})
	if err != nil {
		t.Fatalf("NewOCREngine: %v", err)
	}
	defer e.Close()

	// 单行识别。
	f, err := os.Open(test3Path)
	if err != nil {
		t.Fatal(err)
	}
	lineImg, _, err := image.Decode(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	line, err := e.RecognizeLine(lineImg)
	if err != nil {
		t.Fatalf("RecognizeLine: %v", err)
	}
	const lineGolden = "codex 还在跑，但诊断结果已经出来了——管线是通的："
	if line.Text != lineGolden {
		t.Fatalf("line mismatch:\n got  %q\n want %q", line.Text, lineGolden)
	}
	if line.Score <= 0.5 {
		t.Errorf("line score = %v, want > 0.5", line.Score)
	}

	// 整图检测 + 识别。
	f, err = os.Open(menuPath)
	if err != nil {
		t.Fatal(err)
	}
	menuImg, _, err := image.Decode(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	lines, err := e.Recognize(menuImg)
	if err != nil {
		t.Fatalf("Recognize: %v", err)
	}
	if len(lines) < 30 {
		t.Fatalf("detected %d lines, want at least 30", len(lines))
	}
	joined := make([]string, 0, len(lines))
	b := menuImg.Bounds()
	for i, ln := range lines {
		if ln.Text == "" {
			t.Errorf("line %d (%v): empty text", i, ln.Box)
		}
		if ln.Score < 0.5 {
			t.Errorf("line %d %q: score %.3f below 0.5", i, ln.Text, ln.Score)
		}
		if !ln.Box.In(b) {
			t.Errorf("line %d box %v outside image bounds %v", i, ln.Box, b)
		}
		joined = append(joined, ln.Text)
	}
	all := strings.Join(joined, "\n")
	for _, want := range []string{"剁椒鱼头", "川香水煮鱼", "歌乐山辣子鸡", "富贵毛血旺", "香椿拌黄花鱼", "58元", "48元"} {
		if !strings.Contains(all, want) {
			t.Errorf("recognized text does not contain %q", want)
		}
	}

	// 默认引擎懒加载接口（默认目录/环境变量需同样指向本地模型）。
	defLine, err := OCRRecognizeLine(lineImg)
	if err != nil {
		t.Fatalf("OCRRecognizeLine: %v", err)
	}
	if defLine.Text != lineGolden {
		t.Errorf("default engine line = %q, want %q", defLine.Text, lineGolden)
	}
	if err := CloseDefaultOCREngine(); err != nil {
		t.Errorf("CloseDefaultOCREngine: %v", err)
	}
}
