package app

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// ---------- OCR 条件规则评估：数值比较、重复规则实例分配与诊断 ----------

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

// ocrGenericPairs 从视觉行里提取“属性 = 数值”供测试识别核对，不参与规则。
// 每条视觉行只取第一个数值 token，并去掉属性后面的分隔符/一两个 OCR 噪声字母。
func ocrGenericPairs(lines []ocrVisualLine) []string {
	var out []string
	seen := map[string]bool{}
	for _, line := range lines {
		if len(line.Tokens) == 0 {
			continue
		}
		tok := line.Tokens[0]
		runes := []rune(line.Text)
		if tok.Start <= 0 || tok.Start > len(runes) {
			continue
		}
		prefix := runes[:tok.Start]
		end := len(prefix)
		for end > 0 {
			r := prefix[end-1]
			switch {
			case unicode.IsSpace(r), ocrValueSeparator(r), r == '十':
				end--
			case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z':
				end-- // 属性后的一两个 OCR 噪声字母
			default:
				goto trimmed
			}
		}
	trimmed:
		attr := strings.TrimSpace(string(prefix[:end]))
		if attr == "" {
			continue
		}
		item := attr + " = " + ocrNumberDisplay(tok.Number)
		if !seen[item] {
			seen[item] = true
			out = append(out, item)
		}
	}
	return out
}

// ocrAlternateDecimalNumber 处理 OCR 把小数点插错/插多的百分比：
// 例如 18.7% 实际是 187%、1.9% 实际是 19%。只在期望值是整数时启用；
// 把数字中的小数点全部去掉，得到一个备选值。
func ocrAlternateDecimalNumber(actual, expected ocrNumber) (ocrNumber, bool) {
	if math.Abs(expected.Value-math.Trunc(expected.Value)) > ocrCondNumberEps {
		return actual, false // 期望值本身带小数：保留正常小数语义
	}
	raw := compactOCRText(actual.Raw)
	if raw == "" {
		return actual, false
	}
	var digits strings.Builder
	dots := 0
	sign := 1.0
	for _, r := range raw {
		switch {
		case r >= '0' && r <= '9':
			digits.WriteRune(r)
		case r == '+':
			// 正号忽略
		case r == '-':
			sign = -1
		case r == '.' || r == ',' || r == '。':
			dots++
		case r == '%':
			// 百分号单独处理
		default:
			if d, ok := ocrConfusionDigit(r); ok {
				digits.WriteRune(d)
				continue
			}
			return actual, false
		}
	}
	if dots == 0 || digits.Len() == 0 {
		return actual, false
	}
	v, err := strconv.ParseFloat(digits.String(), 64)
	if err != nil {
		return actual, false
	}
	return ocrNumber{Value: v * sign, Percent: actual.Percent, Raw: actual.Raw, Repaired: true}, true
}

// ocrEffectiveNumber 返回通过容错比较实际生效的数值；corrected=true 表示用了
// “去掉小数点”的 OCR 修正值。≠ 不做修正，避免把 19.0% 错当成 190% 而判为不等。
func ocrEffectiveNumber(actual, expected ocrNumber, op string) (ocrNumber, bool) {
	if ocrCompareNumber(actual, expected, op) {
		return actual, false
	}
	if op == ocrCondOpNe {
		return actual, false
	}
	if alt, ok := ocrAlternateDecimalNumber(actual, expected); ok && ocrCompareNumber(alt, expected, op) {
		return alt, true
	}
	return actual, false
}

func ocrCompareNumberTolerant(actual, expected ocrNumber, op string) bool {
	if ocrCompareNumber(actual, expected, op) {
		return true
	}
	_, corrected := ocrEffectiveNumber(actual, expected, op)
	return corrected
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
		return fmt.Sprintf("缺少%s：满足 %s 的实例已被其它规则占用", head, cond)
	default:
		return fmt.Sprintf("缺少%s：没有可用实例满足 %s", head, cond)
	}
}

// ocrCandidateCost 衡量“识别值离期望值有多远”，匹配时优先选更接近的实例：
// ≥/> 取比期望值大得最少的值，≤/< 取小得最少的值，= 取绝对差，≠ 不区分。
func ocrCandidateCost(actual, expected ocrNumber, op string) float64 {
	if effective, corrected := ocrEffectiveNumber(actual, expected, op); corrected {
		actual = effective
	}
	a, b := actual.Value, expected.Value
	switch op {
	case ocrCondOpGt, ocrCondOpGe:
		if a > b {
			return a - b
		}
		return 0
	case ocrCondOpLt, ocrCondOpLe:
		if b > a {
			return b - a
		}
		return 0
	case ocrCondOpEq:
		return math.Abs(a - b)
	default:
		return 0
	}
}

func ocrCandidateLess(a, b ocrConditionCandidate) bool {
	if a.Line != b.Line {
		return a.Line < b.Line
	}
	if a.ValueLine != b.ValueLine {
		return a.ValueLine < b.ValueLine
	}
	if a.ValueStart != b.ValueStart {
		return a.ValueStart < b.ValueStart
	}
	return a.Instance < b.Instance
}

// ocrEvaluateVisualLines 在已重建的视觉行上评估全部规则。
// 规则和识别结果都没有固定顺序：按“满足条件的实例”做二分图最大匹配，
// 同一条规则优先占用数值最接近期望值的实例；只有所有规则都能分到不同实例才算满足。
func ocrEvaluateVisualLines(lines []ocrVisualLine, rules []ocrConditionRule) ocrConditionEval {
	eval := ocrConditionEval{
		Total: len(rules),
		Lines: ocrVisualLinesText(lines),
	}
	if len(rules) == 0 {
		eval.Failures = append(eval.Failures, "未配置 OCR 条件规则")
		return eval
	}

	type ruleEval struct {
		rule       ocrConditionRule
		expected   ocrNumber
		candidates []ocrConditionCandidate
		valid      []int // 满足比较的 candidates 下标，按“离期望值最近”排序
		occurrence int
		invalid    bool
	}

	infos := make([]ruleEval, len(rules))
	attrUse := map[string]int{}
	seenCand := map[string]bool{}
	instanceIndex := map[string]int{}
	var instances []ocrConditionCandidate

	for ri, rawRule := range rules {
		rule := rawRule.normalized()
		key := ocrRuleAttrKey(rule)
		if key == "" {
			key = "\x00empty"
		}
		attrUse[key]++
		info := ruleEval{rule: rule, occurrence: attrUse[key]}
		expected, err := parseOCRNumber(rule.Value)
		if err != nil {
			info.invalid = true
			infos[ri] = info
			continue
		}
		info.expected = expected
		cands := ocrFindAttributeCandidates(rule, lines)
		info.candidates = cands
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
		for ci := range cands {
			if ocrCompareNumberTolerant(cands[ci].Number, expected, rule.Op) {
				info.valid = append(info.valid, ci)
			}
		}
		sort.SliceStable(info.valid, func(i, j int) bool {
			a, b := cands[info.valid[i]], cands[info.valid[j]]
			ca := ocrCandidateCost(a.Number, expected, rule.Op)
			cb := ocrCandidateCost(b.Number, expected, rule.Op)
			if ca != cb {
				return ca < cb
			}
			return ocrCandidateLess(a, b)
		})
		for _, ci := range info.valid {
			c := cands[ci]
			if _, ok := instanceIndex[c.Instance]; !ok {
				instanceIndex[c.Instance] = len(instances)
				instances = append(instances, c)
			}
		}
		infos[ri] = info
	}

	// Kuhn 增广路：给每条规则分配一个不同的实例；规则顺序不影响“是否存在完整分配”。
	owner := make([]int, len(instances))
	for i := range owner {
		owner[i] = -1
	}
	var try func(ri int, visited []bool) bool
	try = func(ri int, visited []bool) bool {
		for _, ci := range infos[ri].valid {
			gi := instanceIndex[infos[ri].candidates[ci].Instance]
			if visited[gi] {
				continue
			}
			visited[gi] = true
			if owner[gi] < 0 || try(owner[gi], visited) {
				owner[gi] = ri
				return true
			}
		}
		return false
	}
	for ri := range infos {
		if infos[ri].invalid {
			continue
		}
		try(ri, make([]bool, len(instances)))
	}
	ruleMatch := make([]int, len(infos))
	for i := range ruleMatch {
		ruleMatch[i] = -1
	}
	for gi, ri := range owner {
		if ri >= 0 {
			ruleMatch[ri] = gi
		}
	}

	for ri := range infos {
		info := &infos[ri]
		if info.invalid {
			eval.Failures = append(eval.Failures, fmt.Sprintf("第%d条规则期望数值无效：%s", ri+1, strings.TrimSpace(info.rule.Value)))
			continue
		}
		if ruleMatch[ri] >= 0 {
			chosen := instances[ruleMatch[ri]]
			eval.Passed++
			display := chosen.Number
			corrected := false
			if eff, ok := ocrEffectiveNumber(chosen.Number, info.expected, info.rule.Op); ok {
				display, corrected = eff, true
			}
			valueText := ocrNumberDisplay(display)
			if corrected {
				valueText += "（OCR修正）"
			}
			match := fmt.Sprintf("%s → %s（第%d行）", info.rule.text(), valueText, chosen.Line+1)
			if chosen.CrossLine {
				match = fmt.Sprintf("%s → %s（第%d行属性 / 第%d行数值）", info.rule.text(), valueText, chosen.Line+1, chosen.ValueLine+1)
			}
			eval.Matches = append(eval.Matches, match)
			continue
		}
		blocked := false
		for _, ci := range info.valid {
			gi := instanceIndex[info.candidates[ci].Instance]
			if owner[gi] >= 0 {
				blocked = true
				break
			}
		}
		eval.Failures = append(eval.Failures, ocrRuleFailSummary(info.rule, info.occurrence, info.candidates, len(info.valid), blocked))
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
