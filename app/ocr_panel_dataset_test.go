package app

import (
	"encoding/json"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestOCRPanelDataset 用 scripts/gen-ocr-panel-testdata.ps1 生成的面板数据集
// 验证“属性名：+数值”的整条识别/规则匹配链路。需要先设置数据目录：
//
//	$env:MOUSECLICK_OCR_PANEL_DATA="testdata\ocr_panel"
//	go test ./app -run TestOCRPanelDataset -v -count=1
//
// 可选环境变量：
//   - MOUSECLICK_OCR_PANEL_LIMIT：只跑前 N 张
//   - MOUSECLICK_OCR_PANEL_GPU：GPU 运行库目录（含 onnxruntime.dll 与 DirectML.dll）
//
// 每张图的期望行通过“属性名 + 等值比较”的规则评估，Passed/Total 即该图的
// 属性行识别准确率；失败图片最多打印 40 张，便于定位解析问题。
func TestOCRPanelDataset(t *testing.T) {
	dir := strings.TrimSpace(os.Getenv("MOUSECLICK_OCR_PANEL_DATA"))
	if dir == "" {
		t.Skip("set MOUSECLICK_OCR_PANEL_DATA to the generated panel dataset directory")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatalf("读取 manifest.json 失败: %v", err)
	}
	var cases []ocrPanelDatasetCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatalf("解析 manifest.json 失败: %v", err)
	}
	if len(cases) == 0 {
		t.Fatal("数据集为空")
	}
	limit := len(cases)
	if s := strings.TrimSpace(os.Getenv("MOUSECLICK_OCR_PANEL_LIMIT")); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 && n < limit {
			limit = n
		}
	}

	settings := defaultOCREngineSettings()
	settings = settings.applyOCRTier()
	cfg := settings.toOCRConfig()
	if gpu := strings.TrimSpace(os.Getenv("MOUSECLICK_OCR_PANEL_GPU")); gpu != "" {
		cfg.RuntimePath = gpu
		cfg.UseDirectML = true
	}
	e, err := NewOCREngine(cfg)
	if err != nil {
		t.Fatalf("NewOCREngine: %v", err)
	}
	defer e.Close()

	total, passed, failedImages := 0, 0, 0
	const maxReport = 40
	for i := 0; i < limit; i++ {
		c := cases[i]
		path := filepath.Join(dir, c.Image)
		f, err := os.Open(path)
		if err != nil {
			t.Fatalf("打开 %s 失败: %v", c.Image, err)
		}
		img, _, decErr := image.Decode(f)
		f.Close()
		if decErr != nil {
			t.Fatalf("解码 %s 失败: %v", c.Image, decErr)
		}
		lines, err := e.Recognize(img)
		if err != nil {
			t.Fatalf("识别 %s 失败: %v", c.Image, err)
		}
		rules := make([]ocrConditionRule, 0, len(c.Lines))
		for _, ln := range c.Lines {
			rules = append(rules, ocrConditionRule{
				Attribute: ln.Attr,
				Match:     ocrCondMatchExact,
				Op:        ocrCondOpEq,
				Value:     ln.Value,
			})
		}
		visual := ocrBuildVisualLines(lines)
		visual = ocrSupplementVisualLines(img, visual, rules, e.RecognizeLine)
		eval := ocrEvaluateVisualLines(visual, rules)
		total += eval.Total
		passed += eval.Passed
		if eval.Passed != eval.Total {
			failedImages++
			if failedImages <= maxReport {
				t.Logf("%s：命中 %d/%d\n期望：%s\n失败：%s\nOCR 行：\n%s",
					c.Image, eval.Passed, eval.Total,
					ocrPanelExpectedText(c.Lines),
					strings.Join(eval.Failures, "；"),
					strings.Join(eval.Lines, "\n"))
			}
		}
	}

	acc := 0.0
	if total > 0 {
		acc = float64(passed) * 100 / float64(total)
	}
	t.Logf("面板数据集：%d/%d = %.2f%%（失败图片 %d/%d，档位 %s，GPU=%v）",
		passed, total, acc, failedImages, limit, settings.Tier, cfg.UseDirectML)
	if total > 0 && acc < 98.5 {
		t.Fatalf("属性行识别准确率 %.2f%% 低于 98.5%%", acc)
	}
}

type ocrPanelDatasetLine struct {
	Attr  string `json:"attr"`
	Value string `json:"value"`
}

type ocrPanelDatasetCase struct {
	Image string                `json:"image"`
	Width int                   `json:"width"`
	Lines []ocrPanelDatasetLine `json:"lines"`
}

func ocrPanelExpectedText(lines []ocrPanelDatasetLine) string {
	items := make([]string, 0, len(lines))
	for _, ln := range lines {
		items = append(items, fmt.Sprintf("%s = %s", ln.Attr, ln.Value))
	}
	return strings.Join(items, "；")
}
