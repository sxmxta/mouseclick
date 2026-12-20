package app

import (
	"fmt"
	"image"
	"strings"
	"testing"
)

// ---------- 实拍数据集暴露出的健壮性处理 ----------

func TestOCRAttributeCanonicalConfusion(t *testing.T) {
	if got, want := compactOCRText("廣防"), compactOCRText("魔防"); got != want {
		t.Fatalf("廣/魔 未统一: %q vs %q", got, want)
	}
	raw := []OCRLine{ocrTestLine("廣防：+ 38%", 1, 2, 160, 20)}
	eval := ocrEvaluateCondition(raw, ocrTestRules(
		ocrConditionRule{Attribute: "魔防", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "38%"},
	))
	if !eval.Matched {
		t.Fatalf("“魔防”规则应命中 OCR 误读的“廣防”: %+v", eval)
	}
}

func TestOCRMergeSplitPercentTokens(t *testing.T) {
	raw := []OCRLine{ocrTestLine("吸血:1 7%", 1, 2, 160, 20)}
	lines := ocrBuildVisualLines(raw)
	if len(lines) != 1 {
		t.Fatalf("视觉行数量 = %d", len(lines))
	}
	if len(lines[0].Tokens) != 1 {
		t.Fatalf("“1 7%%”应合并成一个 token: %+v", lines[0].Tokens)
	}
	tok := lines[0].Tokens[0]
	if tok.Number.Value != 17 || !tok.Number.Percent {
		t.Fatalf("合并结果 = %+v，期望 17%%", tok.Number)
	}
	eval := ocrEvaluateCondition(raw, ocrTestRules(
		ocrConditionRule{Attribute: "吸血", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "17%"},
	))
	if !eval.Matched {
		t.Fatalf("拆分百分数应能匹配 17%%: %+v", eval)
	}

	// 没有百分号的相邻数字是独立 token，不能误拼。
	text := []rune("攻击 12 34")
	toks := ocrScanNumericTokens(text)
	toks = ocrMergeSplitNumericTokens(text, toks)
	if len(toks) != 2 {
		t.Fatalf("普通相邻数字不应合并: %+v", toks)
	}
}

func TestOCRMergeSplitIntegerTokens(t *testing.T) {
	// 整数被空格拆开：经验值 61 728 → 61728。
	raw := []OCRLine{ocrTestLine("经验值:+ 61 728", 1, 2, 160, 20)}
	lines := ocrBuildVisualLines(raw)
	if len(lines) != 1 || len(lines[0].Tokens) != 1 {
		t.Fatalf("“61 728”应合并成一个 token: %+v", lines)
	}
	if got := lines[0].Tokens[0].Number.Value; got != 61728 {
		t.Fatalf("合并结果 = %v，期望 61728", got)
	}
	eval := ocrEvaluateCondition(raw, ocrTestRules(
		ocrConditionRule{Attribute: "经验值", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "61728"},
	))
	if !eval.Matched {
		t.Fatalf("拆分整数应能匹配 61728: %+v", eval)
	}

	// 小数点后又夹空格：2. 57 → 257。
	if pairs := ocrGenericPairs(ocrBuildVisualLines([]OCRLine{ocrTestLine("敏捷:+ 2. 57", 1, 2, 160, 20)})); len(pairs) != 1 || !strings.Contains(pairs[0], "257") {
		t.Fatalf("“2. 57”应按 257 处理: %v", pairs)
	}

	// 非数值上下文的独立数字不能误拼。
	text := []rune("第 2 3 号")
	toks := ocrScanNumericTokens(text)
	toks = ocrMergeSplitNumericTokens(text, toks)
	if len(toks) != 2 {
		t.Fatalf("非数值上下文的数字不应合并: %+v", toks)
	}
}

func TestOCRSupplementMissingValue(t *testing.T) {
	raw := []OCRLine{
		ocrTestLine("幸运：", 10, 10, 40, 18),
		ocrTestLine("魔法值：", 10, 32, 70, 18),
	}
	rules := ocrTestRules(
		ocrConditionRule{Attribute: "幸运", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "53"},
	)
	img := image.NewGray(image.Rect(0, 0, 200, 60))
	calls := 0
	recognize := func(image.Image) (OCRLine, error) {
		calls++
		return OCRLine{Text: "幸运：+ 53", Score: 0.9}, nil
	}
	lines := ocrSupplementVisualLines(img, ocrBuildVisualLines(raw), rules, recognize)
	if calls != 1 {
		t.Fatalf("只应补扫包含规则属性的行: calls=%d", calls)
	}
	if !strings.Contains(lines[0].Text, "53") {
		t.Fatalf("补扫出的数值应追加到视觉行文本: %q", lines[0].Text)
	}
	eval := ocrEvaluateVisualLines(lines, rules)
	if !eval.Matched {
		t.Fatalf("补扫出的数值应参与规则匹配: %+v", eval)
	}
}

func TestOCRSupplementSkipsCompleteLines(t *testing.T) {
	raw := []OCRLine{ocrTestLine("幸运：+ 53", 10, 10, 90, 18)}
	rules := ocrTestRules(
		ocrConditionRule{Attribute: "幸运", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "53"},
	)
	img := image.NewGray(image.Rect(0, 0, 200, 60))
	calls := 0
	recognize := func(image.Image) (OCRLine, error) {
		calls++
		return OCRLine{Text: "幸运：+ 53", Score: 0.9}, nil
	}
	lines := ocrSupplementVisualLines(img, ocrBuildVisualLines(raw), rules, recognize)
	if calls != 0 {
		t.Fatalf("已有数值的行不应补扫: calls=%d", calls)
	}
	if eval := ocrEvaluateVisualLines(lines, rules); !eval.Matched {
		t.Fatalf("原数值应正常匹配: %+v", eval)
	}
}

func TestOCRSupplementToleratesRecognizeError(t *testing.T) {
	raw := []OCRLine{ocrTestLine("幸运：", 10, 10, 40, 18)}
	rules := ocrTestRules(
		ocrConditionRule{Attribute: "幸运", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "53"},
	)
	img := image.NewGray(image.Rect(0, 0, 200, 60))
	recognize := func(image.Image) (OCRLine, error) {
		return OCRLine{}, fmt.Errorf("识别失败")
	}
	lines := ocrSupplementVisualLines(img, ocrBuildVisualLines(raw), rules, recognize)
	if len(lines) != 1 || len(lines[0].Tokens) != 0 {
		t.Fatalf("补扫失败不应改变视觉行: %+v", lines)
	}
	if eval := ocrEvaluateVisualLines(lines, rules); eval.Matched {
		t.Fatal("补扫失败时不应命中规则")
	}
}
