package app

import (
	"fmt"
	"math"
	"strings"
)

// ---------- OCR 条件规则评估：数值比较、重复规则实例消耗与诊断 ----------

const ocrCondNumberEps = 1e-9

// ocrConditionEval 是一张图对所有规则的评估结果。
type ocrConditionEval struct {
	Matched    bool
	Passed     int
	Total      int
	Failures   []string // 未满足原因（按规则顺序）
	Matches    []string // 命中详情（供日志 / 测试识别显示）
	Candidates []string // 解析到的属性/数值摘要（供测试识别显示）
	Lines      []string // 重建后的视觉行文本（便于界面直接展示）
}

// ocrCompareNumber 按操作符比较识别值与期望值；% 作为格式信息不参与比较，等值带 1e-9 容差。
func ocrCompareNumber(actual, expected ocrNumber, op string) bool {
	a, b := actual.Value, expected.Value
	diff := math.Abs(a - b)
	switch op {
	case ocrCondOpEq:
		return diff <= ocrCondNumberEps
	case ocrCondOpNe:
		return diff > ocrCondNumberEps
	case ocrCondOpGt:
		return a > b+ocrCondNumberEps
	case ocrCondOpGe:
		return a > b || diff <= ocrCondNumberEps
	case ocrCondOpLt:
		return a < b-ocrCondNumberEps
	case ocrCondOpLe:
		return a < b || diff <= ocrCondNumberEps
	}
	return false
}

func ocrRuleAttrKey(rule ocrConditionRule) string {
	return compactOCRText(rule.Attribute)
}

func ocrRuleFailSummary(rule ocrConditionRule, occurrence int, candidates []ocrConditionCandidate, matchedCands int, blocked bool) string {
	rule = rule.normalized()
	attr := strings.TrimSpace(rule.Attribute)
	if attr == "" {
		attr = "（空属性）"
	}
	head := fmt.Sprintf("第%d个“%s”实例", occurrence, attr)
	cond := fmt.Sprintf("%s %s", ocrOpLabel(rule.Op), strings.TrimSpace(rule.Value))
	switch {
	case len(candidates) == 0:
		return fmt.Sprintf("缺少%s：未找到属性和数值（要求 %s）", head, cond)
	case matchedCands == 0:
		seen := make([]string, 0, 2)
		for i, c := range candidates {
			if i >= 2 {
				break
			}
			seen = append(seen, ocrNumberDisplay(c.Number))
		}
		return fmt.Sprintf("缺少%s：找到的数值 %s 不满足 %s", head, strings.Join(seen, "、"), cond)
	case blocked:
		return fmt.Sprintf("缺少%s：满足 %s 的实例已被前面的规则占用", head, cond)
	default:
		return fmt.Sprintf("缺少%s：没有可用实例满足 %s", head, cond)
	}
}

// ocrEvaluateVisualLines 在已重建的视觉行上评估全部规则：
// 按规则顺序，每条规则消耗一个尚未被占用的实例；全部命中才满足（AND）。
func ocrEvaluateVisualLines(lines []ocrVisualLine, rules []ocrConditionRule) ocrConditionEval {
	eval := ocrConditionEval{
		Total: len(rules),
		Lines: ocrVisualLinesText(lines),
	}
	if len(rules) == 0 {
		eval.Failures = append(eval.Failures, "未配置 OCR 条件规则")
		return eval
	}

	used := map[string]bool{}
	attrUse := map[string]int{}
	seenCand := map[string]bool{}

	for ri, rawRule := range rules {
		rule := rawRule.normalized()
		key := ocrRuleAttrKey(rule)
		if key == "" {
			key = "\x00empty"
		}
		attrUse[key]++
		occurrence := attrUse[key]

		expected, err := parseOCRNumber(rule.Value)
		if err != nil {
			eval.Failures = append(eval.Failures, fmt.Sprintf("第%d条规则期望数值无效：%s", ri+1, strings.TrimSpace(rule.Value)))
			continue
		}

		cands := ocrFindAttributeCandidates(rule, lines)
		for _, c := range cands {
			ck := c.Instance + "\x00" + key
			if seenCand[ck] {
				continue
			}
			seenCand[ck] = true
			desc := fmt.Sprintf("第%d行 %s = %s", c.Line+1, strings.TrimSpace(rule.Attribute), ocrNumberDisplay(c.Number))
			if c.CrossLine {
				desc += fmt.Sprintf("（数值在第%d行）", c.ValueLine+1)
			}
			eval.Candidates = append(eval.Candidates, desc)
		}

		matchedCands := 0
		var chosen *ocrConditionCandidate
		for i := range cands {
			c := &cands[i]
			if !ocrCompareNumber(c.Number, expected, rule.Op) {
				continue
			}
			matchedCands++
			if chosen == nil && !used[c.Instance] {
				chosen = c
			}
		}
		if chosen == nil {
			blocked := false
			if matchedCands > 0 {
				for i := range cands {
					c := &cands[i]
					if ocrCompareNumber(c.Number, expected, rule.Op) && used[c.Instance] {
						blocked = true
						break
					}
				}
			}
			eval.Failures = append(eval.Failures, ocrRuleFailSummary(rule, occurrence, cands, matchedCands, blocked))
			continue
		}
		used[chosen.Instance] = true
		eval.Passed++
		match := fmt.Sprintf("%s → %s（第%d行）", rule.text(), ocrNumberDisplay(chosen.Number), chosen.Line+1)
		if chosen.CrossLine {
			match = fmt.Sprintf("%s → %s（第%d行属性 / 第%d行数值）", rule.text(), ocrNumberDisplay(chosen.Number), chosen.Line+1, chosen.ValueLine+1)
		}
		eval.Matches = append(eval.Matches, match)
	}

	eval.Matched = eval.Passed == eval.Total && eval.Total > 0
	return eval
}

// ocrEvaluateCondition 从原始 OCR 行重建视觉行并评估规则。
func ocrEvaluateCondition(raw []OCRLine, rules []ocrConditionRule) ocrConditionEval {
	return ocrEvaluateVisualLines(ocrBuildVisualLines(raw), rules)
}

// ocrFirstFailure 返回首个失败原因，供界面摘要使用。
func (e ocrConditionEval) firstFailure() string {
	if len(e.Failures) > 0 {
		return e.Failures[0]
	}
	return ""
}
