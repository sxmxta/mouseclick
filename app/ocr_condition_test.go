package app

import (
	"encoding/json"
	"fmt"
	"image"
	"reflect"
	"strings"
	"testing"
)

// ---------- 配置与校验 ----------

func TestOCRConditionDefaults(t *testing.T) {
	cfg := defaultOCRConditionConfig()
	if cfg.Enabled {
		t.Fatalf("默认应关闭条件")
	}
	if cfg.CaptureDelayMs != ocrCondDefaultCaptureDelayMs || cfg.RetryDelayMs != ocrCondDefaultRetryDelayMs {
		t.Fatalf("默认延迟不对: %+v", cfg)
	}
	if len(cfg.Rules) != 0 {
		t.Fatalf("默认不应有规则")
	}
}

func TestOCRConditionDelayNormalization(t *testing.T) {
	cases := []struct {
		in, def, want int
	}{
		{0, 250, 250},
		{-5, 300, 300},
		{1, 250, ocrCondMinDelayMs},
		{49, 250, ocrCondMinDelayMs},
		{50, 250, 50},
		{251, 250, 251},
		{5000, 250, 5000},
		{5001, 250, ocrCondMaxDelayMs},
		{99999, 300, ocrCondMaxDelayMs},
	}
	for _, c := range cases {
		if got := normalizeOCRDelay(c.in, c.def); got != c.want {
			t.Errorf("normalizeOCRDelay(%d,%d)=%d, want %d", c.in, c.def, got, c.want)
		}
	}
}

func TestOCRConditionRuleNormalization(t *testing.T) {
	r := ocrConditionRule{Attribute: "  开天斩等级  ", Match: " EXACT ", Op: "GE", Value: " 127 "}.normalized()
	if r.Attribute != "开天斩等级" || r.Match != ocrCondMatchExact || r.Op != ocrCondOpGe || r.Value != "127" {
		t.Fatalf("规则归一化不正确: %+v", r)
	}
	r = ocrConditionRule{Attribute: "A", Value: "1"}.normalized()
	if r.Match != ocrCondMatchExact || r.Op != ocrCondOpGe {
		t.Fatalf("空匹配方式/操作符应回退默认: %+v", r)
	}
}

func TestOCRConditionConfigNormalization(t *testing.T) {
	cfg := ocrConditionConfig{
		Enabled:        true,
		RegionID:       " r1 ",
		CaptureDelayMs: 1,
		RetryDelayMs:   99999,
		Rules:          []ocrConditionRule{{Attribute: " A ", Value: " 1 "}},
	}.normalized()
	if cfg.RegionID != "r1" || cfg.CaptureDelayMs != ocrCondMinDelayMs || cfg.RetryDelayMs != ocrCondMaxDelayMs {
		t.Fatalf("Config 归一化不正确: %+v", cfg)
	}
	if len(cfg.Rules) != 1 || cfg.Rules[0].Attribute != "A" || cfg.Rules[0].Value != "1" || cfg.Rules[0].Match != ocrCondMatchExact || cfg.Rules[0].Op != ocrCondOpGe {
		t.Fatalf("规则未归一化: %+v", cfg.Rules)
	}
}

func TestOCRConditionOldConfigCompatibility(t *testing.T) {
	var cfg appConfig
	if err := json.Unmarshal([]byte(`{"rate":20,"mode":"single"}`), &cfg); err != nil {
		t.Fatalf("解析旧配置失败: %v", err)
	}
	cfg = cfg.normalized()
	if cfg.OCRCondition.Enabled {
		t.Fatalf("旧配置缺字段时条件必须关闭")
	}
	if cfg.OCRCondition.CaptureDelayMs != ocrCondDefaultCaptureDelayMs ||
		cfg.OCRCondition.RetryDelayMs != ocrCondDefaultRetryDelayMs {
		t.Fatalf("旧配置缺字段时延迟应回退默认: %+v", cfg.OCRCondition)
	}
	if len(cfg.OCRRegions) != 0 {
		t.Fatalf("旧配置缺字段时区域应为空")
	}

	// 完全零值也要洗成可用默认值
	zero := (ocrConditionConfig{}).normalized()
	if zero.CaptureDelayMs != ocrCondDefaultCaptureDelayMs || zero.RetryDelayMs != ocrCondDefaultRetryDelayMs {
		t.Fatalf("零值配置延迟回退默认失败: %+v", zero)
	}
}

func TestOCRConditionConfigJSONRoundTrip(t *testing.T) {
	in := appConfig{
		Rate: 20,
		OCRRegions: []ocrRegion{
			{ID: "r1", Name: "属性面板", X: -100, Y: 20, W: 400, H: 300},
			{ID: "r2", Name: "背包", X: 10, Y: 30, W: 200, H: 100},
		},
		OCRCondition: ocrConditionConfig{
			Enabled:        true,
			RegionID:       "r1",
			CaptureDelayMs: 250,
			RetryDelayMs:   300,
			Rules: []ocrConditionRule{
				{Attribute: "开天斩等级", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "127"},
				{Attribute: "魔法恢复", Match: ocrCondMatchContains, Op: ocrCondOpGe, Value: "19%"},
			},
		},
	}.normalized()
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	var out appConfig
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("反序列化失败: %v", err)
	}
	out = out.normalized()
	if !reflect.DeepEqual(in.OCRRegions, out.OCRRegions) {
		t.Fatalf("区域往返不一致:\n in=%+v\nout=%+v", in.OCRRegions, out.OCRRegions)
	}
	if !reflect.DeepEqual(in.OCRCondition, out.OCRCondition) {
		t.Fatalf("条件往返不一致:\n in=%+v\nout=%+v", in.OCRCondition, out.OCRCondition)
	}
}

func TestOCRRegionNormalizationAndIDs(t *testing.T) {
	in := []ocrRegion{
		{ID: "", Name: " A "},
		{ID: "r1", Name: "B"},
		{ID: "r1", Name: "C"},
	}
	out := normalizeOCRRegions(in)
	if len(out) != 3 {
		t.Fatalf("区域数量不对: %d", len(out))
	}
	seen := map[string]bool{}
	for i, r := range out {
		if strings.TrimSpace(r.Name) != r.Name || r.Name == "" {
			t.Fatalf("第 %d 个区域名称未清洗: %q", i, r.Name)
		}
		if r.ID == "" || seen[r.ID] {
			t.Fatalf("第 %d 个区域 ID 重复或为空: %q", i, r.ID)
		}
		seen[r.ID] = true
	}
	if out[0].ID == "r1" {
		t.Fatalf("空 ID 不应被分配成已占用的 r1")
	}

	many := make([]ocrRegion, ocrCondMaxRegions+5)
	for i := range many {
		many[i] = ocrRegion{ID: fmt.Sprintf("x%d", i), Name: fmt.Sprintf("n%d", i), W: 10, H: 10}
	}
	if got := len(normalizeOCRRegions(many)); got != ocrCondMaxRegions {
		t.Fatalf("区域数量上限不生效: %d", got)
	}
	if normalizeOCRRegions(nil) != nil {
		t.Fatalf("空区域应返回 nil")
	}
}

func TestOCRRegionBoundsValidation(t *testing.T) {
	bounds := ocrScreenBounds{Left: -1920, Top: 0, Right: 1920, Bottom: 1080}
	regions := []ocrRegion{
		{ID: "r1", Name: "负坐标", X: -1600, Y: 100, W: 300, H: 200},
	}
	cfg := ocrConditionConfig{
		RegionID: "r1",
		Rules:    []ocrConditionRule{{Attribute: "A", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "1"}},
	}
	if r, err := cfg.validateForRun(regions, bounds, true); err != nil || r.ID != "r1" {
		t.Fatalf("负坐标区域应通过: %+v err=%v", r, err)
	}

	if _, err := cfg.validateForRun(regions, ocrScreenBounds{}, true); err == nil {
		t.Fatalf("空 bounds 应拦截")
	}

	out := []ocrRegion{{ID: "r2", Name: "越界", X: 1900, Y: 100, W: 300, H: 200}}
	cfg.RegionID = "r2"
	if _, err := cfg.validateForRun(out, bounds, true); err == nil || !strings.Contains(err.Error(), "不在当前屏幕范围内") {
		t.Fatalf("越界区域应拦截: %v", err)
	}
	if _, err := cfg.validateForRun(out, bounds, false); err != nil {
		t.Fatalf("不检查屏幕范围时应允许保存草稿: %v", err)
	}

	tiny := []ocrRegion{{ID: "r3", Name: "小", W: 3, H: 10}}
	cfg.RegionID = "r3"
	if _, err := cfg.validateForRun(tiny, bounds, false); err == nil || !strings.Contains(err.Error(), "尺寸太小") {
		t.Fatalf("过小区域应拦截: %v", err)
	}

	cfg.RegionID = "missing"
	if _, err := cfg.validateForRun(regions, bounds, false); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("不存在区域应拦截: %v", err)
	}

	cfg.RegionID = "r1"
	cfg.Rules = nil
	if _, err := cfg.validateForRun(regions, bounds, false); err == nil || !strings.Contains(err.Error(), "规则") {
		t.Fatalf("空规则应拦截: %v", err)
	}
}

func TestOCRConditionRuleValidation(t *testing.T) {
	valid := []ocrConditionRule{
		{Attribute: "A", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "127"},
		{Attribute: "A", Match: ocrCondMatchContains, Op: ocrCondOpNe, Value: "-3.5"},
		{Attribute: "A", Match: ocrCondMatchExact, Op: ocrCondOpGt, Value: "+8"},
		{Attribute: "A", Match: ocrCondMatchExact, Op: ocrCondOpLe, Value: "19%"},
		{Attribute: "A", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "１２７"},
	}
	for i, r := range valid {
		if err := r.normalized().validate(); err != nil {
			t.Fatalf("第 %d 条合法规则被拒绝: %v (%+v)", i, err, r)
		}
	}

	invalid := []ocrConditionRule{
		{Attribute: "", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "1"},
		{Attribute: strings.Repeat("字", ocrCondMaxAttributeRunes+1), Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "1"},
		{Attribute: "A", Match: "fuzzy", Op: ocrCondOpEq, Value: "1"},
		{Attribute: "A", Match: ocrCondMatchExact, Op: "~", Value: "1"},
		{Attribute: "A", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: ""},
		{Attribute: "A", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "abc"},
		{Attribute: "A", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "1.2.3"},
		{Attribute: "A", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "1%2"},
		{Attribute: "A", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "."},
		{Attribute: "A", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "+"},
	}
	for i, r := range invalid {
		if err := r.normalized().validate(); err == nil {
			t.Fatalf("第 %d 条非法规则未被拒绝: %+v", i, r)
		}
	}

	cfg := ocrConditionConfig{
		Rules: make([]ocrConditionRule, ocrCondMaxRules+1),
	}
	if err := cfg.validateRules(); err == nil {
		t.Fatalf("超量规则应被拒绝")
	}
}

// ---------- 文本归一化 / 数值解析 ----------

func TestOCRTextNormalizationAndNumberParse(t *testing.T) {
	got := normalizeOCRText("Ａ：－１２．５％　＋３")
	if got != "A:-12.5% +3" {
		t.Fatalf("normalizeOCRText=%q", got)
	}
	if compactOCRText(" 开 天 斩 ") != "开天斩" {
		t.Fatalf("compactOCRText 未去空白")
	}

	valid := map[string]float64{
		"127":  127,
		" +8 ": 8,
		"-3.5": -3.5,
		"19%":  19,
		"＋７８":  78,
		"０．５％": 0.5,
		"-0":   0,
	}
	for in, want := range valid {
		n, err := parseOCRNumber(in)
		if err != nil || n.Value != want {
			t.Fatalf("parseOCRNumber(%q)=%+v,%v want %v", in, n, err, want)
		}
	}
	invalid := []string{"", "abc", "1.2.3", "1%2", "%", "+", "-"}
	for _, in := range invalid {
		if _, err := parseOCRNumber(in); err == nil {
			t.Fatalf("parseOCRNumber(%q) 应失败", in)
		}
	}
	if n, _ := parseOCRNumber("19%"); !n.Percent {
		t.Fatalf("百分号标记丢失")
	}
}

func TestOCRCompareNumber(t *testing.T) {
	num := func(v float64, pct bool) ocrNumber { return ocrNumber{Value: v, Percent: pct} }
	cases := []struct {
		a, b ocrNumber
		op   string
		want bool
	}{
		{num(127, false), num(127, false), ocrCondOpEq, true},
		{num(127.0000000001, false), num(127, false), ocrCondOpEq, true},
		{num(127.0001, false), num(127, false), ocrCondOpEq, false},
		{num(19, true), num(19, false), ocrCondOpEq, true},
		{num(19, false), num(19, true), ocrCondOpEq, true},
		{num(127, false), num(127, false), ocrCondOpNe, false},
		{num(128, false), num(127, false), ocrCondOpNe, true},
		{num(128, false), num(127, false), ocrCondOpGt, true},
		{num(127, false), num(127, false), ocrCondOpGt, false},
		{num(127.0000000001, false), num(127, false), ocrCondOpGt, false},
		{num(127, false), num(127, false), ocrCondOpGe, true},
		{num(127.0000000001, false), num(127, false), ocrCondOpGe, true},
		{num(126, false), num(127, false), ocrCondOpLt, true},
		{num(127, false), num(127, false), ocrCondOpLt, false},
		{num(127, false), num(127, false), ocrCondOpLe, true},
		{num(127.0000000001, false), num(127, false), ocrCondOpLe, true},
		{num(128, false), num(127, false), ocrCondOpLe, false},
		{num(127, false), num(127, false), "bad", false},
	}
	for i, c := range cases {
		if got := ocrCompareNumber(c.a, c.b, c.op); got != c.want {
			t.Fatalf("第 %d 条比较错误: %v %s %v = %v want %v", i, c.a.Value, c.op, c.b.Value, got, c.want)
		}
	}
}

// ---------- 解析与匹配 ----------

func ocrTestLine(text string, x, y, w, h int) OCRLine {
	return OCRLine{Text: text, Score: 0.9, Box: image.Rect(x, y, x+w, y+h)}
}

func ocrTestRules(rules ...ocrConditionRule) []ocrConditionRule {
	out := make([]ocrConditionRule, len(rules))
	for i, r := range rules {
		out[i] = r.normalized()
	}
	return out
}

func TestOCRParseSingleBox(t *testing.T) {
	lines := []OCRLine{ocrTestLine("开天斩等级：127", 10, 20, 130, 24)}
	eval := ocrEvaluateCondition(lines, ocrTestRules(
		ocrConditionRule{Attribute: "开天斩等级", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "127"},
	))
	if !eval.Matched {
		t.Fatalf("单框应命中: failures=%v candidates=%v", eval.Failures, eval.Candidates)
	}
	if len(eval.Matches) != 1 || !strings.Contains(eval.Matches[0], "127") {
		t.Fatalf("命中详情不对: %v", eval.Matches)
	}
}

func TestOCRParseSplitBoxSameRow(t *testing.T) {
	raw := []OCRLine{
		ocrTestLine("灵魂火符等级：", 10, 20, 120, 24),
		ocrTestLine("78", 140, 22, 30, 20),
	}
	lines := ocrBuildVisualLines(raw)
	if len(lines) != 1 {
		t.Fatalf("同排拆框应合并为一行: %+v", ocrVisualLinesText(lines))
	}
	if lines[0].Text != "灵魂火符等级:78" {
		t.Fatalf("行拼接结果=%q", lines[0].Text)
	}
	eval := ocrEvaluateVisualLines(lines, ocrTestRules(
		ocrConditionRule{Attribute: "灵魂火符等级", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "78"},
	))
	if !eval.Matched {
		t.Fatalf("拆框应命中: %v", eval.Failures)
	}
}

func TestOCRParseValueNextLine(t *testing.T) {
	raw := []OCRLine{
		ocrTestLine("开天斩等级", 10, 20, 100, 24),
		ocrTestLine("127", 12, 52, 40, 24),
	}
	eval := ocrEvaluateCondition(raw, ocrTestRules(
		ocrConditionRule{Attribute: "开天斩等级", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "127"},
	))
	if !eval.Matched {
		t.Fatalf("下一行数值补偿应命中: %v", eval.Failures)
	}
	if len(eval.Candidates) != 1 || !strings.Contains(eval.Candidates[0], "数值在第2行") {
		t.Fatalf("候选应标记跨行: %v", eval.Candidates)
	}
}

func TestOCRParseFullwidthAndSpaces(t *testing.T) {
	raw := []OCRLine{ocrTestLine("开 天 斩 等 级 ： １２７", 10, 20, 220, 24)}
	eval := ocrEvaluateCondition(raw, ocrTestRules(
		ocrConditionRule{Attribute: "开天斩等级", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "127"},
	))
	if !eval.Matched {
		t.Fatalf("全角/空格应命中: %v", eval.Failures)
	}

	raw = []OCRLine{ocrTestLine("魔法恢复：＋１９％", 10, 20, 160, 24)}
	eval = ocrEvaluateCondition(raw, ocrTestRules(
		ocrConditionRule{Attribute: "魔法恢复", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "19%"},
	))
	if !eval.Matched {
		t.Fatalf("全角正号/百分号应命中: %v", eval.Failures)
	}
}

func TestOCRParseExactVsContains(t *testing.T) {
	raw := []OCRLine{ocrTestLine("攻击速度 35", 10, 20, 120, 24)}
	exact := ocrEvaluateCondition(raw, ocrTestRules(
		ocrConditionRule{Attribute: "攻击", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "35"},
	))
	if exact.Matched {
		t.Fatalf("exact 不应把「攻击速度」当成「攻击」")
	}
	contains := ocrEvaluateCondition(raw, ocrTestRules(
		ocrConditionRule{Attribute: "攻击", Match: ocrCondMatchContains, Op: ocrCondOpEq, Value: "35"},
	))
	if !contains.Matched {
		t.Fatalf("contains 应匹配「攻击速度」: %v", contains.Failures)
	}

	// exact 要求属性名在行首或前面只有分隔符
	raw = []OCRLine{ocrTestLine("等级 开天斩等级 127", 10, 20, 200, 24)}
	exact = ocrEvaluateCondition(raw, ocrTestRules(
		ocrConditionRule{Attribute: "开天斩等级", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "127"},
	))
	if exact.Matched {
		t.Fatalf("exact 不应匹配行中间有其它文字的属性")
	}
}

func TestOCRParseNearestRightNumber(t *testing.T) {
	raw := []OCRLine{ocrTestLine("攻击 12 速度 35", 10, 20, 160, 24)}
	eval := ocrEvaluateCondition(raw, ocrTestRules(
		ocrConditionRule{Attribute: "攻击", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "12"},
		ocrConditionRule{Attribute: "速度", Match: ocrCondMatchContains, Op: ocrCondOpEq, Value: "35"},
	))
	if !eval.Matched {
		t.Fatalf("应取属性右侧最近的数字: %v", eval.Failures)
	}

	// 属性前面的数字不算它的值
	raw = []OCRLine{ocrTestLine("100 攻击 35", 10, 20, 160, 24)}
	eval = ocrEvaluateCondition(raw, ocrTestRules(
		ocrConditionRule{Attribute: "攻击", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "35"},
	))
	if eval.Matched {
		t.Fatalf("exact 前缀有数字时不应命中")
	}
	// 属性名允许出现在行中间时，取右侧数字而不是左侧
	eval = ocrEvaluateCondition(raw, ocrTestRules(
		ocrConditionRule{Attribute: "攻击", Match: ocrCondMatchContains, Op: ocrCondOpEq, Value: "35"},
	))
	if !eval.Matched {
		t.Fatalf("contains 应取右侧最近的 35: %v", eval.Failures)
	}
}

func TestOCRParseMultiAttributesSeparateRows(t *testing.T) {
	raw := []OCRLine{
		ocrTestLine("开天斩等级：127", 10, 20, 160, 24),
		ocrTestLine("灵魂火符等级：78", 10, 52, 160, 24),
	}
	eval := ocrEvaluateCondition(raw, ocrTestRules(
		ocrConditionRule{Attribute: "开天斩等级", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "127"},
		ocrConditionRule{Attribute: "灵魂火符等级", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "78"},
	))
	if !eval.Matched {
		t.Fatalf("多行属性应各自命中: %v", eval.Failures)
	}
}

func TestOCRParseMultiAttributesOneLineContains(t *testing.T) {
	raw := []OCRLine{ocrTestLine("开天斩等级：127 灵魂火符等级：78", 10, 20, 300, 24)}
	eval := ocrEvaluateCondition(raw, ocrTestRules(
		ocrConditionRule{Attribute: "开天斩等级", Match: ocrCondMatchContains, Op: ocrCondOpGe, Value: "127"},
		ocrConditionRule{Attribute: "灵魂火符等级", Match: ocrCondMatchContains, Op: ocrCondOpEq, Value: "78"},
	))
	if !eval.Matched {
		t.Fatalf("一行多属性应各自取出右侧数值: %v", eval.Failures)
	}
}

func TestOCRParseDuplicateRulesConsumeDistinctInstances(t *testing.T) {
	raw := []OCRLine{
		ocrTestLine("XXXA 200", 10, 20, 100, 24),
		ocrTestLine("XXXA 210", 10, 52, 100, 24),
		ocrTestLine("XXXA 220", 10, 84, 100, 24),
	}
	rules := ocrTestRules(
		ocrConditionRule{Attribute: "XXXA", Match: ocrCondMatchContains, Op: ocrCondOpGe, Value: "200"},
		ocrConditionRule{Attribute: "XXXA", Match: ocrCondMatchContains, Op: ocrCondOpGe, Value: "200"},
		ocrConditionRule{Attribute: "XXXA", Match: ocrCondMatchContains, Op: ocrCondOpGe, Value: "200"},
	)
	eval := ocrEvaluateCondition(raw, rules)
	if !eval.Matched {
		t.Fatalf("三个实例应全部命中: %v", eval.Failures)
	}

	eval = ocrEvaluateCondition(raw[:2], rules)
	if eval.Matched || eval.Passed != 2 {
		t.Fatalf("只有两个实例时第三条应失败: passed=%d failures=%v", eval.Passed, eval.Failures)
	}
	if !strings.Contains(strings.Join(eval.Failures, "；"), "已被其它规则占用") {
		t.Fatalf("失败原因应说明实例被占用: %v", eval.Failures)
	}
}

func TestOCRParseRuleAllocationPrefersClosestValue(t *testing.T) {
	// 用户实测数据：两条攻击规则（≥2、≥20）和两个实例（2%、22%）。
	// 不能因为规则顺序把 22% 先给 ≥2，导致 ≥20 只剩 2% 而误判未满足。
	raw := []OCRLine{
		ocrTestLine("魔防：84%", 1, 2, 100, 18),
		ocrTestLine("攻击：+ 22%", 1, 23, 100, 16),
		ocrTestLine("道术：+ 187%", 1, 41, 100, 19),
		ocrTestLine("攻击：+ 2%", 1, 62, 100, 19),
		ocrTestLine("冰咆哮等级：+ 158", 1, 83, 130, 17),
		ocrTestLine("道术：+ 210%", 1, 102, 130, 17),
	}
	rules := ocrTestRules(
		ocrConditionRule{Attribute: "道术", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "100%"},
		ocrConditionRule{Attribute: "道术", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "200%"},
		ocrConditionRule{Attribute: "攻击", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "2%"},
		ocrConditionRule{Attribute: "魔防", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "80%"},
		ocrConditionRule{Attribute: "攻击", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "20%"},
	)
	eval := ocrEvaluateCondition(raw, rules)
	if !eval.Matched || eval.Passed != len(rules) {
		t.Fatalf("应按最接近的值分配实例并全部命中: passed=%d failures=%v matches=%v", eval.Passed, eval.Failures, eval.Matches)
	}
	joined := strings.Join(eval.Matches, "；")
	if !strings.Contains(joined, "攻击 ≥ 2% → 2%") || !strings.Contains(joined, "攻击 ≥ 20% → 22%") {
		t.Fatalf("攻击规则应分配到 2%% 和 22%%: %v", eval.Matches)
	}

	// 规则顺序不应影响结果：倒序后仍应全部命中，且仍然是 2% 给 ≥2、22% 给 ≥20。
	rev := make([]ocrConditionRule, len(rules))
	for i := range rules {
		rev[i] = rules[len(rules)-1-i]
	}
	eval = ocrEvaluateCondition(raw, rev)
	if !eval.Matched {
		t.Fatalf("规则倒序后也应命中: %v", eval.Failures)
	}
	joined = strings.Join(eval.Matches, "；")
	if !strings.Contains(joined, "攻击 ≥ 2% → 2%") || !strings.Contains(joined, "攻击 ≥ 20% → 22%") {
		t.Fatalf("倒序后攻击规则分配不对: %v", eval.Matches)
	}
}

func TestOCRParseRuleAllocationNoFalsePositive(t *testing.T) {
	// 只有一个 22% 实例时，≥2 和 ≥20 不能同时满足（即使 22% 同时满足两条规则）。
	raw := []OCRLine{ocrTestLine("攻击：+ 22%", 1, 20, 100, 18)}
	rules := ocrTestRules(
		ocrConditionRule{Attribute: "攻击", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "2%"},
		ocrConditionRule{Attribute: "攻击", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "20%"},
	)
	eval := ocrEvaluateCondition(raw, rules)
	if eval.Matched || eval.Passed != 1 {
		t.Fatalf("单实例不能同时满足两条攻击规则: passed=%d failures=%v", eval.Passed, eval.Failures)
	}
	if !strings.Contains(strings.Join(eval.Failures, "；"), "已被其它规则占用") {
		t.Fatalf("失败原因应说明实例被占用: %v", eval.Failures)
	}
}

func TestOCRParseTwoOccurrencesSameLineAreDistinct(t *testing.T) {
	raw := []OCRLine{ocrTestLine("XXXA 200 XXXA 210", 10, 20, 240, 24)}
	rules := ocrTestRules(
		ocrConditionRule{Attribute: "XXXA", Match: ocrCondMatchContains, Op: ocrCondOpGe, Value: "200"},
		ocrConditionRule{Attribute: "XXXA", Match: ocrCondMatchContains, Op: ocrCondOpGe, Value: "200"},
	)
	eval := ocrEvaluateCondition(raw, rules)
	if !eval.Matched {
		t.Fatalf("同一行两个属性出现应算两个实例: %v", eval.Failures)
	}
}

func TestOCRParseSignSeparatedByPunctuation(t *testing.T) {
	// 游戏画面/OCR 可能把正号和数值用逗号等分隔符隔开（如「生命值：+,87%」），
	// 孤立的正号应视为分隔符而不是夹在属性与数值之间的其它文字。
	raw := []OCRLine{
		ocrTestLine("生命值：+,87%", 3, 2, 106, 20),
		ocrTestLine("魔法恢复：+ 191%", 4, 23, 121, 19),
		ocrTestLine("准确： + 126", 4, 42, 91, 20),
	}
	eval := ocrEvaluateCondition(raw, ocrTestRules(
		ocrConditionRule{Attribute: "生命值", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "60%"},
		ocrConditionRule{Attribute: "魔法恢复", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "100%"},
		ocrConditionRule{Attribute: "准确", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "126"},
	))
	if !eval.Matched {
		t.Fatalf("带分隔符的正号应能关联到右侧数值: %v candidates=%v", eval.Failures, eval.Candidates)
	}
	if len(eval.Candidates) != 3 {
		t.Fatalf("应解析出 3 个候选: %v", eval.Candidates)
	}
}

func TestOCRParseNoiseAndConfusions(t *testing.T) {
	// OCR 把正号识别成 d+ / 十、把数字识别成 l22 等噪声：
	// 一两个孤立字母允许作为属性与数值之间的噪声，混淆字母在数值 token 内修复。
	cases := []struct {
		line string
		attr string
		want string
	}{
		{"魔法值：d+9%", "魔法值", "9%"},
		{"物防：l22%", "物防", "122%"},
		{"魔法：131%", "魔法", "131%"},
		{"生命值：十87%", "生命值", "87%"},
	}
	for _, c := range cases {
		eval := ocrEvaluateCondition([]OCRLine{ocrTestLine(c.line, 1, 2, 200, 20)}, ocrTestRules(
			ocrConditionRule{Attribute: c.attr, Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: c.want},
		))
		if !eval.Matched {
			t.Fatalf("%q 应识别并命中 %s=%s: %v", c.line, c.attr, c.want, eval.Failures)
		}
	}

	// 三个连续字母不是“孤立噪音”，exact 仍应拒绝。
	eval := ocrEvaluateCondition([]OCRLine{ocrTestLine("攻击 abc 35", 1, 2, 160, 20)}, ocrTestRules(
		ocrConditionRule{Attribute: "攻击", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "35"},
	))
	if eval.Matched {
		t.Fatalf("连续三个字母不应被当成属性与数值之间的噪声")
	}

	// 汉字夹在属性与数值之间仍必须拒绝，避免「攻击」匹配「攻击速度」。
	eval = ocrEvaluateCondition([]OCRLine{ocrTestLine("攻击速度 35", 1, 2, 160, 20)}, ocrTestRules(
		ocrConditionRule{Attribute: "攻击", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "35"},
	))
	if eval.Matched {
		t.Fatalf("exact 不应越过汉字匹配")
	}
}

func TestOCRParseLoneTenDoesNotBreakAttribute(t *testing.T) {
	// “十”作为属性名的一部分不能被当成正号。
	eval := ocrEvaluateCondition([]OCRLine{ocrTestLine("十步一杀 5", 1, 2, 160, 20)}, ocrTestRules(
		ocrConditionRule{Attribute: "十步一杀", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "5"},
	))
	if !eval.Matched {
		t.Fatalf("属性名里的十不应被替换: %v", eval.Failures)
	}
}

func TestOCRParsePercentDecimalNoise(t *testing.T) {
	// 游戏属性数值不会出现小数点：OCR 插入的小数点直接忽略，数字拼接。
	eval := ocrEvaluateCondition([]OCRLine{ocrTestLine("魔法恢复：18.7%", 1, 2, 160, 20)}, ocrTestRules(
		ocrConditionRule{Attribute: "魔法恢复", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "187%"},
	))
	if !eval.Matched {
		t.Fatalf("18.7%% 应按 187%% 命中: %v", eval.Failures)
	}
	if len(eval.Matches) == 0 || !strings.Contains(eval.Matches[0], "187%") {
		t.Fatalf("命中详情应显示拼接后的 187%%: %v", eval.Matches)
	}

	eval = ocrEvaluateCondition([]OCRLine{ocrTestLine("生命值：1.9%", 1, 2, 160, 20)}, ocrTestRules(
		ocrConditionRule{Attribute: "生命值", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "19%"},
	))
	if !eval.Matched {
		t.Fatalf("1.9%% 应按 19%% 命中: %v", eval.Failures)
	}

	// 实拍案例：生命值 1.48% 实际是 148%。
	eval = ocrEvaluateCondition([]OCRLine{ocrTestLine("生命值:+ 1.48%", 1, 2, 160, 20)}, ocrTestRules(
		ocrConditionRule{Attribute: "生命值", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "148%"},
	))
	if !eval.Matched {
		t.Fatalf("1.48%% 应按 148%% 命中: %v", eval.Failures)
	}
	pairs := ocrGenericPairs(ocrBuildVisualLines([]OCRLine{ocrTestLine("生命值:+ 1.48%", 1, 2, 160, 20)}))
	if len(pairs) != 1 || !strings.Contains(pairs[0], "148%") {
		t.Fatalf("画面属性/数值应显示 148%%: %v", pairs)
	}

	// 19.0% 按 190% 处理，与 19% 不等。
	eval = ocrEvaluateCondition([]OCRLine{ocrTestLine("魔防：19.0%", 1, 2, 160, 20)}, ocrTestRules(
		ocrConditionRule{Attribute: "魔防", Match: ocrCondMatchExact, Op: ocrCondOpNe, Value: "19%"},
	))
	if !eval.Matched {
		t.Fatalf("19.0%% 应按 190%% 处理（与 19%% 不等）")
	}

	// 拼接后仍不满足就不能命中。
	eval = ocrEvaluateCondition([]OCRLine{ocrTestLine("攻击：18.7%", 1, 2, 160, 20)}, ocrTestRules(
		ocrConditionRule{Attribute: "攻击", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "200%"},
	))
	if eval.Matched {
		t.Fatalf("18.7%% 拼接为 187%% 后仍不满足 200%%")
	}

	// 非百分比的数字也有类似插点问题。
	eval = ocrEvaluateCondition([]OCRLine{ocrTestLine("裂神符等级：3.8", 1, 2, 160, 20)}, ocrTestRules(
		ocrConditionRule{Attribute: "裂神符等级", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "38"},
	))
	if !eval.Matched {
		t.Fatalf("3.8 应按 38 命中: %v", eval.Failures)
	}
}

func TestOCRParseUserLianhuaImage(t *testing.T) {
	// 用户实测截图：魔法值行有 d+ 噪声，其它行是正常属性/数值。
	raw := []OCRLine{
		{Text: "魔法值：", Score: 0.9, Box: image.Rect(1, 1, 53, 21)},
		{Text: "d+", Score: 0.9, Box: image.Rect(51, 3, 78, 17)},
		{Text: "9%", Score: 0.9, Box: image.Rect(78, 4, 98, 19)},
		{Text: "裂神符等级：", Score: 0.9, Box: image.Rect(0, 21, 76, 40)},
		{Text: "+ 38", Score: 0.9, Box: image.Rect(75, 22, 121, 39)},
		{Text: "鞭尸几率：", Score: 0.9, Box: image.Rect(0, 40, 64, 61)},
		{Text: "2%", Score: 0.9, Box: image.Rect(89, 43, 109, 59)},
		{Text: "物防：", Score: 0.9, Box: image.Rect(1, 62, 37, 80)},
		{Text: "122%", Score: 0.9, Box: image.Rect(66, 62, 98, 80)},
		{Text: "魔法：", Score: 0.9, Box: image.Rect(0, 81, 38, 102)},
		{Text: "131%", Score: 0.9, Box: image.Rect(66, 83, 99, 100)},
	}
	rules := ocrTestRules(
		ocrConditionRule{Attribute: "魔法值", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "9%"},
		ocrConditionRule{Attribute: "裂神符等级", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "38"},
		ocrConditionRule{Attribute: "鞭尸几率", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "2%"},
		ocrConditionRule{Attribute: "物防", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "122%"},
		ocrConditionRule{Attribute: "魔法", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "131%"},
	)
	eval := ocrEvaluateCondition(raw, rules)
	if !eval.Matched || eval.Passed != len(rules) {
		t.Fatalf("用户截图应 5/5 命中: passed=%d failures=%v matches=%v", eval.Passed, eval.Failures, eval.Matches)
	}
}

func TestOCRParseSymbolNoiseTolerance(t *testing.T) {
	// OCR 常在属性名与数值之间混入图标/随机符号；精确匹配允许这类非文字、非数字干扰，
	// 但仍不允许夹带其它文字或数字（见 TestOCRParseExactVsContains）。
	raw := []OCRLine{
		ocrTestLine("★ 生命值：✦+，87%", 3, 2, 180, 20),
		ocrTestLine("魔法恢复：◆ + 191%", 4, 23, 160, 19),
		ocrTestLine("准确：※ + 126", 4, 42, 120, 20),
	}
	eval := ocrEvaluateCondition(raw, ocrTestRules(
		ocrConditionRule{Attribute: "生命值", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "60%"},
		ocrConditionRule{Attribute: "魔法恢复", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "100%"},
		ocrConditionRule{Attribute: "准确", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "126"},
	))
	if !eval.Matched {
		t.Fatalf("符号干扰应被忽略: %v candidates=%v", eval.Failures, eval.Candidates)
	}
}

func TestOCRParseOverlappingBoxesDedup(t *testing.T) {
	raw := []OCRLine{
		{Text: "开天斩等级：127", Score: 0.95, Box: image.Rect(10, 20, 170, 44)},
		{Text: "开天斩等级：127", Score: 0.90, Box: image.Rect(11, 21, 169, 43)},
	}
	lines := ocrBuildVisualLines(raw)
	if len(lines) != 1 {
		t.Fatalf("重叠框应去重: %+v", ocrVisualLinesText(lines))
	}
}

func TestOCRParseMissingAndInvalidCandidates(t *testing.T) {
	raw := []OCRLine{ocrTestLine("攻击 35", 10, 20, 100, 24)}

	eval := ocrEvaluateCondition(raw, ocrTestRules(
		ocrConditionRule{Attribute: "防御", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "1"},
	))
	if eval.Matched || !strings.Contains(eval.Failures[0], "未找到属性和数值") {
		t.Fatalf("缺属性应未满足: %v", eval.Failures)
	}

	eval = ocrEvaluateCondition(raw, ocrTestRules(
		ocrConditionRule{Attribute: "攻击", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "50"},
	))
	if eval.Matched || !strings.Contains(eval.Failures[0], "不满足") {
		t.Fatalf("数值不满足应未满足: %v", eval.Failures)
	}

	rules := []ocrConditionRule{{Attribute: "攻击", Match: ocrCondMatchExact, Op: ocrCondOpGe, Value: "bad"}}
	eval = ocrEvaluateCondition(raw, rules)
	if eval.Matched || !strings.Contains(strings.Join(eval.Failures, " "), "期望数值无效") {
		t.Fatalf("非法期望值应判失败: %v", eval.Failures)
	}
}

func TestOCRParseEmptyLines(t *testing.T) {
	eval := ocrEvaluateCondition(nil, ocrTestRules(
		ocrConditionRule{Attribute: "A", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "1"},
	))
	if eval.Matched || len(eval.Failures) != 1 || !strings.Contains(eval.Failures[0], "未找到") {
		t.Fatalf("空 OCR 结果应未满足: %+v", eval)
	}
	eval = ocrEvaluateCondition(nil, nil)
	if eval.Matched || !strings.Contains(eval.Failures[0], "未配置") {
		t.Fatalf("空规则应提示未配置: %+v", eval)
	}
}

func TestOCRParseNumericBoxJoinAndSplit(t *testing.T) {
	// 紧邻数字框直接拼接：避免 12 + 7 被拆成两个数
	raw := []OCRLine{
		ocrTestLine("开天斩等级", 10, 20, 100, 24),
		ocrTestLine("12", 104, 20, 24, 24),
		ocrTestLine("7", 130, 20, 14, 24),
	}
	lines := ocrBuildVisualLines(raw)
	if len(lines) != 1 {
		t.Fatalf("应在同一视觉行: %+v", ocrVisualLinesText(lines))
	}
	if !strings.Contains(lines[0].Text, "127") {
		t.Fatalf("紧邻数字框应拼接成 127: %q", lines[0].Text)
	}

	// 数字框隔得远，不能粘成一个数
	raw = []OCRLine{
		ocrTestLine("A", 10, 20, 20, 24),
		ocrTestLine("12", 40, 20, 24, 24),
		ocrTestLine("7", 120, 20, 14, 24),
	}
	lines = ocrBuildVisualLines(raw)
	if len(lines) != 1 {
		t.Fatalf("应在同一视觉行: %+v", ocrVisualLinesText(lines))
	}
	if strings.Contains(lines[0].Text, "127") {
		t.Fatalf("相隔较远的数字不应拼接: %q", lines[0].Text)
	}
	eval := ocrEvaluateVisualLines(lines, ocrTestRules(
		ocrConditionRule{Attribute: "A", Match: ocrCondMatchExact, Op: ocrCondOpEq, Value: "12"},
	))
	if !eval.Matched {
		t.Fatalf("应取右邻的 12: %v", eval.Failures)
	}
}

// ---------- 指纹与缓存 ----------

func ocrTestShot(regionID string, w, h int32, fill func(x, y int) byte) *verifyShot {
	shot := &verifyShot{w: w, h: h, pix: make([]byte, 0, int(w*h))}
	for y := 0; y < int(h); y++ {
		for x := 0; x < int(w); x++ {
			shot.pix = append(shot.pix, fill(x, y))
		}
	}
	return shot
}

func TestOCRConditionFingerprint(t *testing.T) {
	a := ocrTestShot("r1", 8, 6, func(x, y int) byte { return byte((x*17 + y*31) % 251) })
	b := ocrTestShot("r1", 8, 6, func(x, y int) byte { return byte((x*17 + y*31) % 251) })
	c := ocrTestShot("r2", 8, 6, func(x, y int) byte { return byte((x*17 + y*31) % 251) })
	d := ocrTestShot("r1", 8, 6, func(x, y int) byte { return byte((x*17 + y*31 + 1) % 251) })

	ka, kb, kc, kd := ocrConditionFingerprint("r1", a), ocrConditionFingerprint("r1", b), ocrConditionFingerprint("r2", c), ocrConditionFingerprint("r1", d)
	if ka == "" || ka != kb {
		t.Fatalf("相同内容指纹应一致: %q %q", ka, kb)
	}
	if ka == kc {
		t.Fatalf("不同区域 ID 指纹应不同")
	}
	if ka == kd {
		t.Fatalf("内容变化后指纹应不同")
	}
	if ocrConditionFingerprint("r1", nil) != "" {
		t.Fatalf("nil 图指纹应为空")
	}
}

func TestOCRConditionCacheLRU(t *testing.T) {
	c := newOCRConditionCache()
	if c.len() != 0 || c.effectiveLimit() != ocrCondCacheSize {
		t.Fatalf("初始缓存状态不对")
	}
	for i := 0; i < ocrCondCacheSize+2; i++ {
		c.put(fmt.Sprintf("k%d", i), ocrConditionCached{})
	}
	if c.len() != ocrCondCacheSize {
		t.Fatalf("容量应限制为 %d: %d", ocrCondCacheSize, c.len())
	}
	keys := c.keys()
	if keys[0] != "k9" || keys[len(keys)-1] != "k2" {
		t.Fatalf("LRU 淘汰顺序不对: %v", keys)
	}
	if _, ok := c.get("k0"); ok {
		t.Fatalf("最旧项应已淘汰")
	}
	if _, ok := c.get("k2"); !ok {
		t.Fatalf("k2 应仍在缓存")
	}
	keys = c.keys()
	if keys[0] != "k2" {
		t.Fatalf("命中后应移到头部: %v", keys)
	}
	c.put("k3", ocrConditionCached{})
	keys = c.keys()
	if keys[0] != "k3" || len(keys) != ocrCondCacheSize {
		t.Fatalf("重复 put 应更新并移到头部: %v", keys)
	}
	c.clear()
	if c.len() != 0 {
		t.Fatalf("clear 后缓存应为空")
	}
}

func TestOCRConditionCacheNilSafety(t *testing.T) {
	var c *ocrConditionCache
	if c.len() != 0 {
		t.Fatalf("nil 缓存 len 应为 0")
	}
	if _, ok := c.get("x"); ok {
		t.Fatalf("nil 缓存不应命中")
	}
	c.put("x", ocrConditionCached{})
	c.clear()
}
