package app

import (
	"image"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestOCRPanelBench 用真实属性面板截图测量 OCR 耗时，帮助选择引擎档位（GPU/CPU）。
// 需要设置 MOUSECLICK_OCR_BENCH_PANEL 指向面板截图：
//
//	$env:MOUSECLICK_OCR_BENCH_PANEL="...\panel.png"; go test ./app -run TestOCRPanelBench -v
//
// 可选环境变量：
//   - MOUSECLICK_OCR_BENCH_TIER：speed / standard / accuracy / smalltext，默认 standard
//   - MOUSECLICK_OCR_BENCH_GPU：GPU 运行库目录（含 onnxruntime.dll 与 DirectML.dll）
//   - MOUSECLICK_OCR_BENCH_ROUNDS：计时轮数，默认 5
//
// ONNX Runtime 在进程内只能加载一份，CPU/GPU 对比需分两次运行。
func TestOCRPanelBench(t *testing.T) {
	path := strings.TrimSpace(os.Getenv("MOUSECLICK_OCR_BENCH_PANEL"))
	if path == "" {
		t.Skip("set MOUSECLICK_OCR_BENCH_PANEL to a panel screenshot")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("打开面板截图失败: %v", err)
	}
	img, _, err := image.Decode(f)
	f.Close()
	if err != nil {
		t.Fatalf("解码面板截图失败: %v", err)
	}

	settings := defaultOCREngineSettings()
	if tier := strings.TrimSpace(os.Getenv("MOUSECLICK_OCR_BENCH_TIER")); tier != "" {
		settings.Tier = tier
	}
	settings = settings.applyOCRTier()
	cfg := settings.toOCRConfig()
	engineLabel := "CPU"
	if gpu := strings.TrimSpace(os.Getenv("MOUSECLICK_OCR_BENCH_GPU")); gpu != "" {
		cfg.RuntimePath = gpu
		cfg.UseDirectML = true
		engineLabel = "DirectML"
	}
	rounds := 5
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv("MOUSECLICK_OCR_BENCH_ROUNDS"))); err == nil && n > 0 {
		rounds = n
	}

	e, err := NewOCREngine(cfg)
	if err != nil {
		t.Fatalf("NewOCREngine: %v", err)
	}
	defer e.Close()
	provider, note := OCRExecutionProviderInfo()
	t.Logf("引擎：%s provider=%s %s", engineLabel, provider, note)
	t.Logf("档位：%s maxSide=%d detThreshold=%.2f boxThresh=%.2f unclip=%.1f recWidth=%d threads=%d",
		settings.Tier, cfg.MaxSideLen, cfg.DetThreshold, cfg.DetBoxThresh, cfg.DetUnclipRatio, cfg.RecMaxWidth, cfg.Threads)

	if _, err := e.Recognize(img); err != nil {
		t.Fatalf("预热识别失败: %v", err)
	}
	lines, err := e.Recognize(img)
	if err != nil {
		t.Fatalf("识别失败: %v", err)
	}
	t.Logf("识别结果（%d 行）：\n%s", len(lines), strings.Join(ocrVisualLinesText(ocrBuildVisualLines(lines)), "\n"))

	start := time.Now()
	for i := 0; i < rounds; i++ {
		if _, err := e.Recognize(img); err != nil {
			t.Fatalf("第 %d 轮识别失败: %v", i+1, err)
		}
	}
	avg := time.Since(start) / time.Duration(rounds)

	rgba, err := ocrToRGBA(img)
	if err != nil {
		t.Fatalf("转 RGBA 失败: %v", err)
	}
	detStart := time.Now()
	boxes, err := e.detectRGBA(rgba)
	if err != nil {
		t.Fatalf("检测失败: %v", err)
	}
	detDur := time.Since(detStart)
	t.Logf("%s/%s：整图平均 %v（检测 %d 框 %v，图片 %dx%d）",
		engineLabel, settings.Tier, avg, len(boxes), detDur, img.Bounds().Dx(), img.Bounds().Dy())
}
